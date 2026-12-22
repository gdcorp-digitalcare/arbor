package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A behavior's shown key is kept under the platform's key of the actor's
// state and written at the top level of its projection, an agent's built
// from the state and an actor's laid over its own; a participant's read of
// the projection keeps it. A key is namespaced.
func TestShownKeysAreProjected(t *testing.T) {
	state := domain.UpdateAgentState(json.RawMessage(`{"n":1}`), func(s *domain.AgentState) {
		s.Shown = map[string]json.RawMessage{"ext.task": json.RawMessage(`{"state":"working"}`)}
	})
	assert.False(t, domain.AgentStateOf(state).IsZero())
	p := domain.ProjectAgent(state)
	got, ok := domain.ShownValue(p, "ext.task")
	require.True(t, ok, string(p))
	assert.JSONEq(t, `{"state":"working"}`, string(got))
	assert.Empty(t, domain.AgentProjectionOf(p).Summary, "the projection's own fields are as before")

	actor := domain.WithShown(json.RawMessage(`{"mine":true}`), map[string]json.RawMessage{"ext.task": json.RawMessage(`1`)})
	assert.JSONEq(t, `{"mine":true,"ext.task":1}`, string(actor))
	assert.JSONEq(t, `{"mine":true}`, string(domain.WithShown(actor, map[string]json.RawMessage{"ext.task": nil})), "nil removes it")
	assert.Equal(t, map[string]json.RawMessage{"ext.task": json.RawMessage(`1`)}, domain.ShownOf(actor))

	// a participant's read keeps it, held calls filtered or not
	held := domain.WithHeld(state, &domain.HoldState{Calls: []domain.HeldCall{{CallID: "c1", Tool: "ask", Arguments: json.RawMessage(`{"q":1}`), To: &domain.CallAddressee{Operators: true}}}})
	ses := domain.Session{Participants: []domain.Participant{{ID: "p1", Role: "customer", Subject: "c"}}}
	read := as(ses, domain.Identity{Subject: "c", Audience: "customer"}).ReadFilter(nil).Agent(domain.Agent{ID: "a", State: held, Projection: domain.ProjectAgent(held)})
	got, ok = domain.ShownValue(read.Projection, "ext.task")
	require.True(t, ok, string(read.Projection))
	assert.JSONEq(t, `{"state":"working"}`, string(got))
	assert.Nil(t, domain.AgentProjectionOf(read.Projection).Held[0].Arguments, "the call's arguments are still filtered")

	require.NoError(t, domain.CheckShownKey("arbor.a2a.task", json.RawMessage(`{}`)))
	for _, bad := range []string{"task", "Ext.task", "status", "a.", ".a"} {
		assert.True(t, domain.HasCode(domain.CheckShownKey(bad, nil), "req.invalid"), bad)
	}
}
