package runtime

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// budgetErr stands in for the gateway's exhaustion when every candidate
// tried refused for budget (domain.ModelLimiter, CodeLimitBudget): not
// retryable, and a limit at the edge.
type budgetErr struct{}

func (budgetErr) Error() string {
	return `model gateway: no candidate served the call: chat/m: failed (chat: budget (HTTP 402): {"error":{"code":"limit.budget"}})`
}
func (budgetErr) Retryable() bool { return false }
func (budgetErr) Unavailable() (time.Duration, bool, bool) {
	return 0, true, true
}
func (budgetErr) ModelLimit() (domain.ModelLimit, bool) {
	return domain.ModelLimit{Code: domain.CodeLimitBudget, ProviderCode: "limit.budget", Message: "The app's monthly budget is spent.",
		Details:  []domain.Detail{{Field: "limit", Value: "app_budget"}, {Field: "resets_at", Value: "2026-12-01T00:00:00Z"}},
		ResetsAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}, true
}

// A spent budget is the whole story: the turn parks the actor for good with
// no retry wake (nothing calls the endpoint again until something changes),
// not a crash, lifetime.max_retries untouched, the batch consumed, and the
// park says limit.budget. The next message unparks it (domain.Park.Resumable).
func TestASpentBudgetParksWithNoRetryWake(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.LeaseTTL = time.Hour })
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":3}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = budgetErr{} })
	seq := h.post(f, "We push open the door.", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "parked").Outcome)
	assert.Empty(t, h.turnCrashedRows(f.session.ID), "no crash marker")
	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentParked, a.Status, "parked, not between attempts")
	assert.Equal(t, 0, a.FailedTurns)
	for _, m := range h.inbox(f.root.ID) {
		_, wake := domain.IsRetryWake(m)
		assert.False(t, wake, "no retry wake: nothing calls the endpoint again on its own")
		assert.NotEqual(t, seq, m.Seq, "the message the budget refused is consumed, not retried")
	}
	p, ok := h.parkRecord(f.root.ID)
	require.True(t, ok)
	assert.Equal(t, "budget_spent", p.Reason)
	assert.Equal(t, domain.CodeLimitBudget, p.Code)
	assert.True(t, p.Final())
	assert.False(t, p.RetryExhausted, "no retry was spent")
	assert.True(t, p.Resumable(), "the next message brings it back")

	// the person is told what it was, in plain words with the provider's
	// own after them; the provider's details are kept as details
	want := "This app's model budget is spent: The app's monthly budget is spent. An operator can raise it, or it resets at 2026-12-01T00:00:00Z."
	assert.Equal(t, want, p.Message)
	assert.Equal(t, []domain.Detail{{Field: "limit", Value: "app_budget"}, {Field: "resets_at", Value: "2026-12-01T00:00:00Z"}}, p.Details)
	ev := h.errorEvent(f)
	assert.Equal(t, domain.CodeLimitBudget, ev["code"], "the outbox event the participant reads")
	assert.Equal(t, want, ev["message"])
	assert.Equal(t, []any{map[string]any{"field": "limit", "message": "", "value": "app_budget"}, map[string]any{"field": "resets_at", "message": "", "value": "2026-12-01T00:00:00Z"}}, ev["details"])
}

// An operator's unpark tells the node (Deps.Unparked) which app's actor came
// back, so the composition can release the model's budget holds for it; a
// message's unpark does not, so new messages inside a hold call nothing.
//
// The order is forced by construction. A park ends the turn with the
// resident still registered and holding the lease, and it then hibernates
// at once without reading its wake channel (host: idleFor is zero for a
// parked agent), so an unpark inserted between the park's turn end and the
// hibernation would be lost to both the notice (taken by the resident on
// its way out) and the Kick (ClaimDue skips the held lease), and only the
// poll tick, which the fake timers never fire, would claim it. So each
// unpark is inserted only once the parked resident has given its lease
// back (hibernates), and the failure is set before the first message that
// meets it and never changed.
func TestAnOperatorsUnparkTellsTheNode(t *testing.T) {
	var mu sync.Mutex
	var told []string
	h := newHarnessDeps(t, nil, func(d *Deps) {
		d.Unparked = func(_ context.Context, app string) {
			mu.Lock()
			defer mu.Unlock()
			told = append(told, app)
		}
	})
	toldNow := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), told...)
	}
	f := h.createForest(parked())
	h.bootDirect(f)
	h.beh.set(func(b *fakeBehavior) { b.fail = budgetErr{} }) // every turn that runs the behavior meets the budget
	h.start()
	park := func(text string) {
		t.Helper()
		h.post(f, text, h.clock.Now())
		recv(t, h.beh.started, "Receive")
		recv(t, h.beh.steps, "step")
		assert.Equal(t, exitParked, recv(t, h.turnEnds, "parked").Outcome)
		require.Equal(t, domain.AgentParked, h.agent(f.root.ID).Status)
		assert.Equal(t, f.root.ID, recv(t, h.hibernates, "the parked resident gives its lease back"))
	}
	unpark := func(by string) {
		t.Helper()
		_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{ID: id("unpark-" + by), SessionID: f.session.ID, ToAgent: f.root.ID,
			Kind: domain.KindUnpark, Payload: raw(`{"by":"` + by + `","reason":"budget_spent"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()}, h.clock.Now())
		require.NoError(t, err)
		// Two claimers, the unpark's notice and this Kick, and either may claim
		// first: whichever does, the other finds the actor leased or resident
		// and claims nothing (claimMu), and the unpark turn (no behavior call: the unpark is the whole batch) ends final. Both orders were forced
		// once (the Kick alone with DropWorkNotices, the notice alone with no
		// Kick): the same result.
		h.node.Kick()
		assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the unpark's turn").Outcome)
		require.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status, "unparked")
	}

	park("hi")
	unpark(domain.UnparkByMessage)
	assert.Empty(t, toldNow(), "a message's unpark does not tell the node")
	park("again") // the parked agent took the unpark alone; park it again for the next
	unpark(domain.UnparkByOperator)
	assert.Equal(t, []string{"care"}, toldNow(), "the operator's unpark tells the node, with the actor's app")
}
