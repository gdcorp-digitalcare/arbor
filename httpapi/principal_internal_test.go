package httpapi

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The session read carries each actor's principal, and the ledger view a
// step's acted_for (docs/2026-11-10-design-connections.md §1).
func TestTheReadsCarryThePrincipalAndActedFor(t *testing.T) {
	j := toAgentJSON(domain.Agent{ID: "a", Principal: domain.ParticipantPrincipal("p1")}, usecase.Stuck{}, time.Unix(0, 0), false)
	b, err := json.Marshal(j)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(b, &got))
	assert.Equal(t, map[string]any{"kind": "participant", "participant": "p1"}, got["principal"])

	b, _ = json.Marshal(toAgentJSON(domain.Agent{ID: "b"}, usecase.Stuck{}, time.Unix(0, 0), false))
	got = nil
	require.NoError(t, json.Unmarshal(b, &got))
	assert.Equal(t, map[string]any{"kind": "app"}, got["principal"], "the zero value is the app's, spelled out")

	st := toStepJSON(domain.TurnStep{AgentID: "a", Entries: json.RawMessage(`[{"role":"call","name":"pay","result":1,"acted_for":"cust-1"}]`)})
	assert.Equal(t, []string{"cust-1"}, st.ActedFor)
	assert.Nil(t, toStepJSON(domain.TurnStep{AgentID: "a", Entries: json.RawMessage(`[]`)}).ActedFor)
}
