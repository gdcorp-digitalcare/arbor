package runtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// rateErr stands in for the gateway's exhaustion when the endpoint rate
// limited with a Retry-After the gateway could not wait out in the turn
// (domain.ModelLimiter, CodeLimitRate).
type rateErr struct{ after time.Duration }

func (rateErr) Error() string   { return "chat: rate_limited (HTTP 429)" }
func (rateErr) Retryable() bool { return true }
func (e rateErr) Unavailable() (time.Duration, bool, bool) {
	return e.after, false, true
}
func (e rateErr) ModelLimit() (domain.ModelLimit, bool) {
	return domain.ModelLimit{Code: domain.CodeLimitRate, ProviderCode: "limit.rate", Message: "Too many requests.", RetryAfter: e.after}, true
}

// A rate limit is a wait, not a failure: the turn parks with a wake after
// exactly the endpoint's wait (floored at RetryBackoffBase), the batch kept
// for it, no lifetime.retry_wakes spent (the attempt does not move) and the
// code limit.rate; a wait shorter than the floor is floored.
func TestARateLimitIsAWaitNotAFailure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after time.Duration
		want  time.Duration
	}{
		{"a minute", time.Minute, time.Minute},
		{"three minutes", 3 * time.Minute, 3 * time.Minute},
		{"a short wait, floored", 5 * time.Second, domain.RetryBackoffBase},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(c *Config) { c.LeaseTTL = time.Hour })
			mods := exposed()
			mods[domain.ModuleLifetime] = raw(`{"max":"24h","onCrash":"retry","maxRetries":3,"retry_wakes":1}`)
			f := h.createForest(mods)
			h.bootDirect(f)
			h.start()
			h.beh.set(func(b *fakeBehavior) { b.fail = rateErr{tc.after} })
			seq := h.post(f, "hi", h.clock.Now())
			recv(t, h.beh.started, "Receive")
			recv(t, h.beh.steps, "step")
			assert.Equal(t, exitParked, recv(t, h.turnEnds, "a wait").Outcome)
			at := h.clock.Now()
			assert.Empty(t, h.turnCrashedRows(f.session.ID))
			assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status, "between attempts")

			wake, p := h.retryWake(f.root.ID)
			assert.Equal(t, tc.want, wake.DeliverAt.Sub(at), "exactly the endpoint's wait")
			assert.Equal(t, 0, p.Attempt, "no retry wake spent")
			assert.Equal(t, 1, p.Rate, "the first rate-limit wake")
			assert.Equal(t, "rate_limited", p.Reason)
			assert.Contains(t, seqsOf(h.inbox(f.root.ID)), seq, "the message waits for the wake")
			park, ok := domain.LastParks(h.parkEvents(f.session.ID))[f.root.ID]
			require.True(t, ok, "the park event")
			assert.False(t, park.Final(), "the park's record says a wake is staged: the actor is between attempts")
			assert.True(t, wake.DeliverAt.Equal(park.RetryAt), "the record's retry_at is the wake's due time: %v, %v", park.RetryAt, wake.DeliverAt)
			ev := h.errorEvent(f)
			assert.Equal(t, domain.CodeLimitRate, ev["code"])
			assert.Equal(t, domain.RateLimitedMessage, ev["message"])

			// with retry_wakes 1, a second spent wake would park: these do not
			h.fireRetryWake(f)
			recv(t, h.beh.steps, "step")
			assert.Equal(t, exitParked, recv(t, h.turnEnds, "a wait again").Outcome)
			_, p = h.retryWake(f.root.ID)
			assert.Equal(t, 0, p.Attempt)
			assert.Equal(t, 2, p.Rate, "consecutive")
		})
	}
}

// An endpoint that rate limits for ever cannot hold an actor for ever:
// past domain.RateLimitWakes consecutive rate-limit wakes the actor parks
// as paused, code limit.rate, with plain words; the next message brings it
// back.
func TestARateLimitThatNeverLiftsPausesTheActor(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.LeaseTTL = 24 * time.Hour })
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"240h","onCrash":"retry","maxRetries":3}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = rateErr{time.Minute} })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "the first wait").Outcome)
	for i := 1; i <= domain.RateLimitWakes; i++ {
		_, p := h.retryWake(f.root.ID)
		require.Equal(t, i, p.Rate)
		h.fireRetryWake(f)
		recv(t, h.beh.steps, "step")
		assert.Equal(t, exitParked, recv(t, h.turnEnds, "parked").Outcome)
	}
	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentParked, a.Status, "paused past the bound")
	for _, m := range h.inbox(f.root.ID) {
		_, wake := domain.IsRetryWake(m)
		assert.False(t, wake, "no wake left")
	}
	p, ok := h.parkRecord(f.root.ID)
	require.True(t, ok)
	assert.Equal(t, "rate_limited", p.Reason)
	assert.Equal(t, domain.CodeLimitRate, p.Code)
	assert.Equal(t, domain.RateLimitedPausedMessage, p.Message)
	assert.True(t, p.Resumable(), "the next message brings it back")
	assert.Zero(t, a.FailedTurns)
	// one call per wake and the first: 1 + RateLimitWakes turns ran
}
