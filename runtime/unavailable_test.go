package runtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// unavailableErr stands in for the model package's rate-limit and quota
// errors (model.Error.Unavailable): the provider is holding calls off.
type unavailableErr struct {
	wait  time.Duration
	quota bool
}

func (e unavailableErr) Error() string {
	if e.quota {
		return "chat: quota (HTTP 429): you have used up your daily free allocation"
	}
	return "chat: rate_limited (HTTP 429)"
}
func (e unavailableErr) Retryable() bool { return true }
func (e unavailableErr) Unavailable() (time.Duration, bool, bool) {
	return e.wait, e.quota, true
}

// A rate limit or spent quota no candidate could get past (tasks 25) does
// not crash the turn three times in a second and park: the turn ends at once
// with a retry wake (no crash marker, no lifetime.max_retries spent), the
// wake far enough out (the provider's own wait, or BudgetRetryBackoff for a
// quota), and the participants get a plain "error" outbox event saying the
// model is unavailable and when it will be tried again.
func TestAnUnavailableModelEndsTheTurnWithARetryWake(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  unavailableErr
		want time.Duration
	}{
		{"quota", unavailableErr{quota: true}, domain.BudgetRetryBackoff},
		{"rate limit with a long Retry-After", unavailableErr{wait: 3 * time.Minute}, 3 * time.Minute},
		{"rate limit naming no time", unavailableErr{}, domain.RetryBackoffBase},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(c *Config) { c.LeaseTTL = time.Hour })
			mods := exposed()
			mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":3}`)
			f := h.createForest(mods)
			h.bootDirect(f)
			h.start()
			h.beh.set(func(b *fakeBehavior) { b.fail = tc.err })
			seq := h.post(f, "We push open the door.", h.clock.Now())

			recv(t, h.beh.started, "Receive")
			recv(t, h.beh.steps, "step")
			assert.Equal(t, exitParked, recv(t, h.turnEnds, "ended with a retry wake, not a crash").Outcome)
			at := h.clock.Now()
			assert.Empty(t, h.turnCrashedRows(f.session.ID), "no crash marker: lifetime.max_retries is not spent")
			assert.Equal(t, 0, h.agent(f.root.ID).FailedTurns)
			assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status, "between attempts, not parked")

			wake, p := h.retryWake(f.root.ID)
			assert.Equal(t, tc.want, wake.DeliverAt.Sub(at), "the wake is due far enough out")
			assert.Equal(t, 1, p.Attempt)
			assert.Equal(t, "model_unavailable", p.Reason)
			due, err := h.coord.PeekDue(t.Context(), f.root.ID, h.clock.Now())
			require.NoError(t, err)
			assert.Contains(t, seqsOf(due), seq, "the message waits for the retried turn")

			ev := h.errorEvent(f)
			assert.Equal(t, "model_unavailable", ev["reason"])
			assert.Equal(t, domain.ModelUnavailableMessage, ev["message"], "a plain signal participants can be shown")
			assert.NotEmpty(t, ev["retry_at"])
		})
	}
}
