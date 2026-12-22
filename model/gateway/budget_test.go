package gateway_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/breaker"
	"github.com/loaapp/arbor/model/gateway"
)

func spent() *model.Error {
	return model.FromStatus("p", 402, nil, `{"error": {"code": "limit.budget", "message": "The app's monthly budget is spent.", "details": [{"field": "limit", "value": "app_budget"}, {"field": "resets_at", "value": "2026-12-01T00:00:00Z"}]}}`)
}

func askFor(app string) model.Request {
	r := ask()
	r.Credentials = domain.SecretContext{App: app}
	return r
}

// A spent budget skips the candidate at once (no retry, nothing against
// the breaker) and holds its endpoint for BudgetHold for the calling app:
// inside the hold the candidate is passed over without being asked, with
// the budget refusal as its reason; another app on the same endpoint is
// still asked; after the hold it is asked again.
func TestASpentBudgetHoldsTheEndpointForTheApp(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: spent()}, {err: spent()}}
	p := policy()
	r := h.run(context.Background(), p, askFor("shop"))
	require.NoError(t, r.err)
	assert.Equal(t, 1, r.resp.Served.Rank)
	assert.Equal(t, 1, h.a.calls())
	assert.Empty(t, h.timers.short(), "no retries in seconds")
	require.Len(t, r.resp.Fallbacks, 1)
	assert.Equal(t, model.ClassBudget, r.resp.Fallbacks[0].Class)
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)), "nothing counted or throttled in the breaker: the hold is the app's")

	r = h.run(context.Background(), p, askFor("shop"))
	require.NoError(t, r.err)
	assert.Equal(t, 1, h.a.calls(), "held: passed over without being asked")
	require.Len(t, r.resp.Fallbacks, 1)
	assert.Equal(t, gateway.ReasonThrottled, r.resp.Fallbacks[0].Reason)
	assert.Equal(t, model.ClassBudget, r.resp.Fallbacks[0].Class, "the hold's reason is the budget refusal")

	r = h.run(context.Background(), p, askFor("clinic"))
	require.NoError(t, r.err)
	assert.Equal(t, 2, h.a.calls(), "another app's budget is its own")

	h.timers.advance(gateway.BudgetHold)
	r = h.run(context.Background(), p, askFor("shop"))
	require.NoError(t, r.err)
	assert.Equal(t, 3, h.a.calls(), "asked again once the hold is over")
	assert.Equal(t, 0, r.resp.Served.Rank)
}

// A Retry-After on a budget refusal is honoured up to BudgetHold, never
// beyond, and resets_at (which may be weeks away) is never waited on.
func TestABudgetHoldIsShortWhateverTheRefusalSays(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after time.Duration
		hold  time.Duration
	}{
		{"resets_at alone", 0, gateway.BudgetHold},
		{"a short Retry-After", 30 * time.Second, 30 * time.Second},
		{"a long Retry-After", 3 * time.Hour, gateway.BudgetHold},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			e := spent()
			e.RetryAfter = tc.after
			h.a.plan = []step{{err: e}}
			p := policy()
			h.run(context.Background(), p, askFor("shop"))
			require.Equal(t, 1, h.a.calls())
			h.timers.advance(tc.hold - time.Nanosecond)
			h.run(context.Background(), p, askFor("shop"))
			assert.Equal(t, 1, h.a.calls(), "still held")
			h.timers.advance(time.Nanosecond)
			h.run(context.Background(), p, askFor("shop"))
			assert.Equal(t, 2, h.a.calls(), "released at %s", tc.hold)
		})
	}
}

// When every candidate tried refused for budget the call's failure is the
// limit (domain.ModelLimitOf: limit.budget with the provider's words), so
// the runtime parks without a retry wake; inside the hold no endpoint is
// called and the failure is the same. A mix (one candidate's budget spent,
// another down) is no limit: today's retry wakes.
func TestEveryCandidateOutOfBudgetIsALimit(t *testing.T) {
	h := newHarness(t)
	for _, pr := range []*provider{h.a, h.b, h.c} {
		pr.plan = []step{{err: spent()}}
	}
	r := h.run(context.Background(), policy(), askFor("shop"))
	require.Error(t, r.err)
	assert.Equal(t, model.ClassBudget, model.ClassOf(r.err))
	l, ok := domain.ModelLimitOf(r.err)
	require.True(t, ok)
	assert.Equal(t, domain.CodeLimitBudget, l.Code)
	assert.Equal(t, "limit.budget", l.ProviderCode)
	assert.Equal(t, "The app's monthly budget is spent.", l.Message)
	assert.True(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Equal(l.ResetsAt))
	assert.Equal(t, []domain.Detail{{Field: "limit", Value: "app_budget"}, {Field: "resets_at", Value: "2026-12-01T00:00:00Z"}}, l.Details)
	assert.Equal(t, 3, h.a.calls()+h.b.calls()+h.c.calls(), "one call per candidate")

	for range 10 {
		r = h.run(context.Background(), policy(), askFor("shop"))
		l, ok = domain.ModelLimitOf(r.err)
		require.True(t, ok, "held, the failure is still the budget: %v", r.err)
		assert.Equal(t, domain.CodeLimitBudget, l.Code)
	}
	assert.Equal(t, 3, h.a.calls()+h.b.calls()+h.c.calls(), "no call inside the hold")

	h = newHarness(t)
	h.a.plan = []step{{err: spent()}}
	h.b.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	h.c.plan = []step{{err: spent()}}
	r = h.run(context.Background(), policy(), askFor("shop"))
	require.Error(t, r.err)
	_, ok = domain.ModelLimitOf(r.err)
	assert.False(t, ok, "a mix is not the budget's whole story")
}

// An operator's unpark releases the app's holds (ReleaseBudget): the next
// call asks the endpoint at once.
func TestReleaseBudgetClearsTheAppsHolds(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: spent()}}
	p := policy()
	h.run(context.Background(), p, askFor("shop"))
	h.run(context.Background(), p, askFor("shop"))
	require.Equal(t, 1, h.a.calls())
	h.gw.ReleaseBudget("clinic")
	h.run(context.Background(), p, askFor("shop"))
	assert.Equal(t, 1, h.a.calls(), "another app's release is not this one's")
	h.gw.ReleaseBudget("shop")
	r := h.run(context.Background(), p, askFor("shop"))
	assert.Equal(t, 2, h.a.calls())
	assert.Equal(t, 0, r.resp.Served.Rank)
}
