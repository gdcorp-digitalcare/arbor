package arbor_test

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/gateway"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// budgetBody is the refusal of an endpoint that meters tenants when the
// app's monthly budget is spent.
const budgetBody = `{"error": {"code": "limit.budget", "message": "The app's monthly budget is spent.", "details": [{"field": "limit", "value": "app_budget"}, {"field": "resets_at", "value": "2026-12-01T00:00:00Z"}], "requestId": "req-1"}}`

// parksOf counts agent's park events in r.
func parksOf(r usecase.ReadLedgerResult, agent string) int {
	n := 0
	for _, e := range r.Entries {
		if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventPark && e.FromAgent == agent {
			n++
		}
	}
	return n
}

// budgetNode is a node whose every model call answers 402 limit.budget
// while spent is set, and "back again" otherwise; the seed's one chat root,
// a customer's session open on it.
func budgetNode(t *testing.T, spent *atomic.Bool) (*arbortest.Node, string, string, arbortest.Caller) {
	t.Helper()
	refusal := model.FromStatus("scripted", 402, nil, budgetBody)
	n := arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply {
		if spent.Load() {
			return scripted.Reply{Err: refusal}
		}
		return scripted.Text("back again")
	}))
	app := n.PublishDir("examples/seed/03-labels")
	n.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	return n, ses.Session.ID, app, cust
}

// End to end through the real loop and gateway: against an endpoint that
// answers 402 limit.budget to everything, one message costs exactly one
// call per candidate (the seed has one), is not retried, and parks the
// actor with no retry wake; ten more messages inside the hold add no call;
// a message after the hold adds one.
func TestASpentBudgetCostsOneCallAndNoRetries(t *testing.T) {
	var spent atomic.Bool
	spent.Store(true)
	n, sid, _, cust := budgetNode(t, &spent)
	front := n.Say(sid, "front", "when do you open?", cust)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return parksOf(r, front) == 1 })
	assert.Equal(t, 1, len(n.Model.Requests()), "one call per candidate: %s", arbortest.Dump(r))
	_, retrying := r.Retries[front]
	assert.False(t, retrying, "no retry wake")
	p, ok := r.Parks[front]
	require.True(t, ok, arbortest.Dump(r))
	assert.Equal(t, domain.CodeLimitBudget, p.Code)
	for _, e := range r.Entries {
		assert.NotEqual(t, domain.LedgerEventTurnCrashed, e.Kind, "no crash loop: %s", arbortest.Dump(r))
	}

	// time passes, nothing new arrives: nothing calls the endpoint
	n.Clock.Advance(2 * gateway.BudgetHold)
	n.Kick()
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return parksOf(r, front) == 1 })
	assert.Equal(t, 1, len(n.Model.Requests()), "no message, no call")

	// ten messages inside one hold: each unparks the actor and parks it
	// again, and none reaches the endpoint
	held := parksOf(r, front)
	first := len(n.Model.Requests())
	n.Say(sid, "front", "hello?", cust) // after the hold: asks once more and starts a new hold
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return parksOf(r, front) == held+1 })
	assert.Equal(t, first+1, len(n.Model.Requests()), "a message after the hold adds one call")
	for i := range 10 {
		n.Say(sid, "front", "anyone there?", cust)
		r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return parksOf(r, front) == held+2+i })
	}
	assert.Equal(t, first+1, len(n.Model.Requests()), "ten messages inside the hold add none: %s", arbortest.Dump(r))
}

// A topped-up tenant is not kept waiting: an operator's unpark releases the
// app's hold on the node, so the next turn asks the endpoint at once and
// the message is answered.
func TestAnOperatorsUnparkReleasesTheBudgetHold(t *testing.T) {
	var spent atomic.Bool
	spent.Store(true)
	n, sid, _, cust := budgetNode(t, &spent)
	front := n.Say(sid, "front", "when do you open?", cust)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return parksOf(r, front) == 1 })
	require.Equal(t, 1, len(n.Model.Requests()))

	spent.Store(false) // the owner raised the budget
	n.Clock.Advance(time.Minute)
	_, err := arbortest.UnparkAs(n.Ctx, n.App, sid, usecase.UnparkAgentCmd{AgentID: front})
	require.NoError(t, err)
	n.Kick()
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return r.Parks[front].Reason == "" })
	n.Say(sid, "front", "are you back?", cust)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	assert.Equal(t, []string{"back again"}, arbortest.Replies(r, front), "inside the five minutes, yet asked: the unpark released the hold")
	assert.Equal(t, 2, len(n.Model.Requests()))
}

// End to end: against an endpoint that answers 429 limit.rate with
// retry-after 60 for ever, one message costs one call, then one call per
// rate-limit wake a minute apart, domain.RateLimitWakes of them, and the
// actor is then paused (limit.rate) with no wake left: 1 + RateLimitWakes
// calls, none of lifetime.retry_wakes spent. The next message brings it
// back.
func TestARateLimitForEverIsBounded(t *testing.T) {
	h := http.Header{}
	h.Set("Retry-After", "60")
	refusal := model.FromStatus("scripted", 429, h, `{"error": {"code": "limit.rate", "message": "Too many requests."}}`)
	n := arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Reply{Err: refusal} }))
	app := n.PublishDir("examples/seed/03-labels")
	n.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	sid := n.OpenAs(cust, app, nil).Session.ID
	front := n.Say(sid, "front", "when do you open?", cust)
	for i := 1; i <= domain.RateLimitWakes; i++ {
		r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return parksOf(r, front) == i })
		retry, ok := r.Retries[front]
		require.True(t, ok, "a wake is pending: %s", arbortest.Dump(r))
		assert.Equal(t, i, retry.Rate)
		assert.Equal(t, i, len(n.Model.Requests()), "one call per wake")
		n.Clock.Advance(time.Minute)
		n.Kick()
	}
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return parksOf(r, front) == domain.RateLimitWakes+1 })
	assert.Equal(t, 1+domain.RateLimitWakes, len(n.Model.Requests()))
	p, ok := r.Parks[front]
	require.True(t, ok, "paused: %s", arbortest.Dump(r))
	assert.Equal(t, domain.CodeLimitRate, p.Code)
	assert.Equal(t, domain.RateLimitedPausedMessage, p.Message)
	_, retrying := r.Retries[front]
	assert.False(t, retrying, "no wake left")

	// the next message brings it back: inside the endpoint's last wait it
	// asks nothing and waits again, a new run of rate-limit wakes
	n.Say(sid, "front", "hello?", cust)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return parksOf(r, front) == domain.RateLimitWakes+2 })
	assert.Equal(t, 1+domain.RateLimitWakes, len(n.Model.Requests()), "throttled: nothing asked")
	retry, ok := r.Retries[front]
	require.True(t, ok, arbortest.Dump(r))
	assert.Equal(t, 1, retry.Rate, "a new run")
	n.Clock.Advance(time.Minute)
	n.Kick()
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return parksOf(r, front) == domain.RateLimitWakes+3 })
	assert.Equal(t, 2+domain.RateLimitWakes, len(n.Model.Requests()), "and asks once when its wake is due")
}
