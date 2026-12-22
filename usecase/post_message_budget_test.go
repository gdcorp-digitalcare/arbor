package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// spend commits a final step on agentID that cost micros: the store rolls
// it into the agent's and the session's spend.
func (e *env) spend(t *testing.T, agentID string, micros int64) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, agentID, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), Meter: domain.Meter{domain.CounterCostMicros: micros}, Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, agentID, c.Agent.Epoch))
}

// budgetSession creates a care session under settings carrying budget and
// boots its entry root.
func (e *env) budgetSession(t *testing.T, budget domain.BudgetConfig) (sessionID, root string) {
	t.Helper()
	e.publishManifest(t, manifestV2JSON)
	s := careSettings()
	s.Budget = &budget
	e.putCare(t, s)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-42", "vip": true, "attempts": 2}`)})
	require.NoError(t, err)
	e.bootAgent(t, res.Roots["one"])
	return res.Session.ID, res.Roots["one"]
}

// The session pins the settings' budget policy (§10): the loop and the
// door read the session's, never the live settings. The policy is the
// session's caps on cost_micros (docs/2026-10-04-design-kernel.md §7).
func TestCreateSession_PinsTheBudgetPolicy(t *testing.T) {
	e := newEnv(t)
	sid, _ := e.budgetSession(t, domain.BudgetConfig{SessionMicros: 1000, OveragePct: 20, OnExhausted: domain.OnExhaustedRefuse})
	ses, err := e.coord.GetSession(context.Background(), sid)
	require.NoError(t, err)
	assert.EqualValues(t, 1000, domain.BudgetOf(ses).Pool())
	assert.Equal(t, domain.BudgetConfig{SessionMicros: 1000, OveragePct: 20, OnExhausted: domain.OnExhaustedRefuse}.Caps(1000), ses.Caps,
		"conserve and wrap_up notify, the pool refuses, the breach notifies")
	assert.Equal(t, domain.BudgetConfig{SessionMicros: 1000, OveragePct: 20, OnExhausted: domain.OnExhaustedRefuse}, domain.BudgetOf(ses))
}

// onExhausted: refuse (§10.2): a new user message to a session whose budget
// is spent is turned away at the door, and no turn starts.
func TestPostMessage_RefusedWhenTheBudgetIsExhausted(t *testing.T) {
	e := newEnv(t)
	sid, one := e.budgetSession(t, domain.BudgetConfig{SessionMicros: 1000, OnExhausted: domain.OnExhaustedRefuse})
	post := func() error {
		_, err := call(as(customer), e.post.Coord, sid, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Payload: json.RawMessage(`{"text":"hi"}`)})
		return err
	}
	require.NoError(t, post(), "within budget: accepted")
	e.spend(t, one, 1000)

	err := post()
	require.Error(t, err)
	assert.Equal(t, domain.CodeBudgetExhausted, domain.CodeOf(err))
	assert.True(t, domain.HasCode(err, "conflict"), "409 at the edge")
	assert.False(t, domain.IsRetryable(err))
	assert.Len(t, e.dueFor(t, one), 1, "only the message accepted before")
}

// onExhausted: finish (the default) still takes the message: the turn
// finishes on the overage allowance.
func TestPostMessage_FinishTakesMessagesWhenExhausted(t *testing.T) {
	e := newEnv(t)
	sid, one := e.budgetSession(t, domain.BudgetConfig{SessionMicros: 1000})
	e.spend(t, one, 5000)
	_, err := call(as(customer), e.post.Coord, sid, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Payload: json.RawMessage(`{"text":"hi"}`)})
	assert.NoError(t, err)
}
