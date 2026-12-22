package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

const budgetSaid = "This app's model budget is spent: The app's monthly budget is spent. An operator can raise it, or it resets at 2026-12-01T00:00:00Z."

var budgetDetails = []domain.Detail{{Field: "limit", Value: "app_budget"}, {Field: "resets_at", Value: "2026-12-01T00:00:00Z"}}

// A park for a spent budget is told the same way wherever a park is told:
// needs me and the actor read failed (the model, not the bundle, and the
// next message brings it back) with the code limit.budget, the plain
// message and the provider's details; no retry, since none was staged.
func TestSessionOverview_TellsASpentBudget(t *testing.T) {
	f := newViewFixture()
	f.get.Stuck.Parks["archivist-1"] = domain.Park{Reason: "budget_spent", Error: "scripted: budget (HTTP 402)", Step: 1, At: f.now.Add(-7 * time.Minute),
		Code: domain.CodeLimitBudget, Message: budgetSaid, Details: budgetDetails}
	v, err := f.views().Overview(context.Background(), domain.SessionCaller(employee, f.session))
	require.NoError(t, err)
	require.Len(t, v.NeedsMe, 2)
	n := v.NeedsMe[1]
	assert.Equal(t, "failed", n.Kind)
	assert.Equal(t, "budget_spent", n.Reason)
	assert.Equal(t, domain.CodeLimitBudget, n.Code)
	assert.Equal(t, budgetSaid, n.Message)
	assert.Equal(t, budgetDetails, n.Details)
	assert.Zero(t, n.RetryAttempt)

	a := v.Actors[2]
	assert.Equal(t, "failed", a.Needs)
	assert.Nil(t, a.Retry, "no retry was staged or spent")
	require.NotNil(t, a.Park)
	assert.Equal(t, &usecase.ActorPark{Reason: "budget_spent", Code: domain.CodeLimitBudget, Message: budgetSaid, Details: budgetDetails}, a.Park)
}

// The chat tells a park's error event the way the person read it: a
// failure in the root's conversation, its text the plain words, its detail
// the code (limit.budget for a spent budget, the park's reason otherwise).
func TestSessionChat_TellsAParksErrorEvent(t *testing.T) {
	f := newJournalFixture()
	f.rows = append(f.rows, domain.LedgerEntry{Pos: 16, Entry: "outbox", Kind: "error", FromAgent: "front-1", At: f.rows[len(f.rows)-1].At.Add(time.Minute),
		Payload: []byte(`{"code":"limit.budget","reason":"budget_spent","error":"scripted: budget (HTTP 402)","step":3,"message":"` + budgetSaid + `"}`)})
	views := f.views()
	views.Get = func(context.Context, domain.Caller) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: f.session, Agents: f.agents, Head: 16, Roots: map[string]string{"front": "front-1"}}, nil
	}
	v, err := views.Chat(context.Background(), domain.SessionCaller(employee, f.session), usecase.ChatViewQuery{})
	require.NoError(t, err)
	require.Len(t, v.Conversations, 1)
	items := v.Conversations[0].Items
	last := items[len(items)-1]
	assert.Equal(t, "failed", last.What)
	assert.Equal(t, "error", last.Kind)
	assert.Equal(t, budgetSaid, last.Text)
	assert.Equal(t, &usecase.ChatDetail{Code: domain.CodeLimitBudget, Reason: budgetSaid}, last.Detail)
}

// A rate-limit wake pending reads as a retry counted against
// domain.RateLimitWakes, not lifetime.retry_wakes, with the code
// limit.rate.
func TestSessionOverview_TellsARateLimitWait(t *testing.T) {
	f := newViewFixture()
	delete(f.get.Stuck.Parks, "archivist-1")
	f.get.Agents[1].Status = domain.AgentRunning
	due := f.now.Add(time.Minute)
	f.get.Stuck.Retries = map[string]domain.PendingRetry{"archivist-1": {Attempt: 0, Rate: 3, Reason: "rate_limited", DueAt: due}}
	v, err := f.views().Overview(context.Background(), domain.SessionCaller(employee, f.session))
	require.NoError(t, err)
	assert.Equal(t, &usecase.ActorRetry{Attempt: 3, Of: domain.RateLimitWakes, Reason: "rate_limited", Code: domain.CodeLimitRate, DueAt: &due}, v.Actors[2].Retry)
}
