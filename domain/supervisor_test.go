package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func supervisorRow(id string) domain.Agent {
	return domain.Agent{ID: id, SessionID: "s", Modules: map[string]json.RawMessage{domain.ModuleSupervisor: json.RawMessage(`{}`)}}
}

func TestIsSupervisor_ARootCarryingTheModule(t *testing.T) {
	assert.True(t, supervisorRow("r").IsSupervisor())
	child := supervisorRow("c")
	child.ParentID = "p"
	assert.False(t, child.IsSupervisor(), "a child is never the supervisor, whatever its modules say")
	assert.False(t, domain.Agent{ID: "a", SessionID: "s"}.IsSupervisor())
}

func TestHolds_TheSupervisorHoldsItsSession(t *testing.T) {
	r := supervisorRow("r")
	r.Granted = domain.RootGrants(r, domain.AgentDef{})
	assert.Equal(t, []domain.Address{domain.AddressSession}, r.Granted, "a supervisor root's definition grants it the session")
	stranger := domain.Agent{ID: "x", SessionID: "s", ParentID: "front", Path: "/front/x"}
	assert.True(t, domain.Holds(r, stranger), "the supervisor may steer any agent of its session")
	assert.False(t, domain.Holds(r, domain.Agent{ID: "y", SessionID: "other"}), "never another session's")
	other := domain.Agent{ID: "z", SessionID: "s", ParentID: "other", Path: "/other/z"}
	front := domain.Agent{ID: "front", SessionID: "s"}
	assert.Empty(t, domain.RootGrants(front, domain.AgentDef{}))
	assert.False(t, domain.Holds(front, other), "an ordinary root still may not")
}

func TestSupervisorOf_PinnedModeOrObserve(t *testing.T) {
	assert.Equal(t, domain.SupervisorObserve, domain.SupervisorOf(domain.Session{}).Mode, "nothing pinned: observe")
	assert.Equal(t, domain.SupervisorObserve, domain.SupervisorOf(domain.Session{Definition: domain.Definition{Params: json.RawMessage(`{"supervisor":{}}`)}}).Mode)
	assert.Equal(t, domain.SupervisorHeal, domain.SupervisorOf(domain.Session{Definition: domain.Definition{Params: json.RawMessage(`{"supervisor":{"mode":"heal"}}`)}}).Mode)
	assert.Equal(t, domain.SupervisorObserve, domain.SupervisorOf(domain.Session{Definition: domain.Definition{Params: json.RawMessage(`[1]`)}}).Mode, "free-form params pin nothing")
}

func TestSettings_SupervisorModeIsValidated(t *testing.T) {
	s := goodSettings()
	s.Supervisor = &domain.SupervisorConfig{Mode: "heal"}
	require.NoError(t, domain.ValidateSettingsShape(s))
	s.Supervisor = &domain.SupervisorConfig{Mode: "fix-everything"}
	err := domain.ValidateSettingsShape(s)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	assert.Equal(t, "app.supervisor.mode", domain.As(err).Details[0].Field)
}

func TestParseManifest_ForestWiretapSourceAndEvents(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(`{
	  "app": "care", "roots": ["front", "supervisor"], "session": {"exposed": ["front", "supervisor"]},
	  "agents": {
	    "front": {"modules": {}},
	    "supervisor": {"modules": {"supervisor": {}, "wiretap": {"source": "*", "descendants": true, "events": ["park", "budget_exceeded", "turn_crashed"], "inbound": [], "outbound": []}}}
	  }
	}`))
	require.NoError(t, err, "source * is the whole forest, not an agent name")
	w, ok, err := domain.ModuleConfig[domain.WiretapConfig](m.Agents["supervisor"].Modules, domain.ModuleWiretap)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, []string{"park", "budget_exceeded", "turn_crashed"}, w.Events)

	_, err = domain.ParseManifest(json.RawMessage(`{"app": "care", "roots": ["w"], "session": {"exposed": ["w"]}, "agents": {"w": {"modules": {"wiretap": {"source": "ghost"}}}}}`))
	require.Error(t, err, "a named source must still be an agent")
}

func TestIsSupervisorNoteKey(t *testing.T) {
	assert.True(t, domain.IsSupervisorNoteKey("supervisor:budget:1"))
	assert.False(t, domain.IsSupervisorNoteKey("supervisor:"))
	assert.False(t, domain.IsSupervisorNoteKey("diagnosis"))
}
