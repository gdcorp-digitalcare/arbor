package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A definition says what it is (docs/2026-10-04-design-kernel.md §9): an actor, whose
// receive is the bundle's own function over state and a batch, or an agent,
// whose receive is the loop. Absent reads as an agent, so every manifest
// written before actors existed still means what it meant.
func TestParseManifest_DefinitionKinds(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(`{
	  "app": "seed", "roots": ["counter", "front"], "session": {"exposed": ["counter", "front"]},
	  "agents": {
	    "counter": {"kind": "actor", "modules": {"labels": {"keys": {}}}, "initial_state": {"n": 0}},
	    "front":   {"instructions": "be brief", "modules": {}}
	  }
	}`))
	require.NoError(t, err)
	assert.True(t, m.Agents["counter"].IsActor())
	assert.Equal(t, domain.DefinitionActor, m.Agents["counter"].DefinitionKind())
	assert.False(t, m.Agents["front"].IsActor(), "no kind reads as an agent")
	assert.Equal(t, domain.DefinitionAgent, m.Agents["front"].DefinitionKind())

	for name, tc := range map[string]struct {
		def, field, code string
	}{
		"unknown kind":        {`{"kind": "robot", "modules": {}}`, "agents.x.kind", "unknown_kind"},
		"actor instructions":  {`{"kind": "actor", "instructions": "think", "modules": {}}`, "agents.x.instructions", "not_applicable"},
		"actor model role":    {`{"kind": "actor", "model": "fast", "modules": {}}`, "agents.x.model", "not_applicable"},
		"actor tools":         {`{"kind": "actor", "modules": {"tools": {"select": ["roll"]}}}`, "agents.x.modules.tools", "not_applicable"},
		"actor context":       {`{"kind": "actor", "modules": {"context": {}}}`, "agents.x.modules.context", "not_applicable"},
		"actor skills":        {`{"kind": "actor", "modules": {}, "skills": [{"name": "combat"}]}`, "agents.x.skills", "not_applicable"},
		"actor model default": {`{"kind": "actor", "modules": {}, "defaults": {"temperature": 0.2}}`, "agents.x.defaults", "not_applicable"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := domain.ParseManifest(json.RawMessage(`{"app": "seed", "roots": ["x"], "agents": {"x": ` + tc.def + `}, "models": {"fast": {}}, "skills": {"combat": {"description": "fights"}}}`))
			codes := detailCodes(t, err)
			assert.Equal(t, tc.code, codes[tc.field], "details: %v", domain.As(err).Details)
		})
	}
}

// A relay (docs/model.md §3 "The relay") is an actor the manifest flags,
// with the kinds it declares and their audiences; the kernel reads nothing
// from either.
func TestParseManifest_Relay(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(`{
	  "app": "seed", "roots": ["lobby"], "session": {"exposed": ["lobby"]},
	  "agents": {"lobby": {"kind": "actor", "relay": true, "modules": {},
	    "relay_kinds": {"text": {}, "note": {"for": [{"role": "employee"}]}, "whisper": {"for": [{"participant": "to"}]},
	      "aside": {"for": [{"role": "employee"}, {"participant": "to"}]}, "hush": {"for": []}}}}
	}`))
	require.NoError(t, err)
	def := m.Agents["lobby"]
	assert.True(t, def.Relay)
	assert.Equal(t, []domain.RelayFor{{Role: "employee"}}, def.RelayKinds["note"].For)
	assert.Equal(t, []domain.RelayFor{{Participant: "to"}}, def.RelayKinds["whisper"].For)
	assert.Equal(t, []domain.RelayFor{{Role: "employee"}, {Participant: "to"}}, def.RelayKinds["aside"].For, "a list: an entry per member")
	assert.Empty(t, def.RelayKinds["hush"].For)
	assert.Nil(t, def.RelayKinds["text"].For)
	assert.Equal(t, map[string]bool{"lobby": true}, m.RelayDefinitions())

	for name, tc := range map[string]struct {
		def, field, code string
	}{
		"an agent relay":  {`{"relay": true, "instructions": "x", "modules": {}, "relay_kinds": {"text": {}}}`, "agents.x.relay", "not_applicable"},
		"no kinds":        {`{"kind": "actor", "relay": true, "modules": {}}`, "agents.x.relay_kinds", "required"},
		"kinds, no relay": {`{"kind": "actor", "modules": {}, "relay_kinds": {"text": {}}}`, "agents.x.relay_kinds", "not_applicable"},
		"both audiences":  {`{"kind": "actor", "relay": true, "modules": {}, "relay_kinds": {"t": {"for": [{"role": "a"}, {"role": "a", "participant": "b"}]}}}`, "agents.x.relay_kinds.t.for.1", "one_of"},
		"a bad role name": {`{"kind": "actor", "relay": true, "modules": {}, "relay_kinds": {"t": {"for": [{"role": "Staff"}]}}}`, "agents.x.relay_kinds.t.for.0.role", "format"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := domain.ParseManifest(json.RawMessage(`{"app": "seed", "roots": ["x"], "session": {"exposed": ["x"]}, "agents": {"x": ` + tc.def + `}}`))
			codes := detailCodes(t, err)
			assert.Equal(t, tc.code, codes[tc.field], "details: %v", domain.As(err).Details)
		})
	}
}

// A workspace is an actor, in a bundle that declares the coding module.
func TestParseManifest_Workspace(t *testing.T) {
	parse := func(uses, kind string) error {
		_, err := domain.ParseManifest(json.RawMessage(`{
		  "app": "fixer", "roots": ["fixer"], "session": {"exposed": ["fixer"]}` + uses + `,
		  "agents": {
		    "fixer": {"instructions": "fix it", "modules": {"subagents": {"templates": [{"template": "workspace"}]}}},
		    "workspace": {` + kind + `"workspace": true, "modules": {}}
		  }}`))
		return err
	}
	require.NoError(t, parse(`, "uses": {"coding": {}}`, `"kind": "actor", `))
	err := parse(``, `"kind": "actor", `)
	require.Error(t, err)
	e := domain.As(err)
	require.NotNil(t, e)
	assert.Contains(t, details(e), "agents.workspace.workspace:requires_module")
	e = domain.As(parse(`, "uses": {"coding": {}}`, ``))
	require.NotNil(t, e)
	assert.Contains(t, details(e), "agents.workspace.workspace:not_applicable")
}

func details(e *domain.Error) []string {
	var out []string
	for _, d := range e.Details {
		out = append(out, d.Field+":"+d.Code)
	}
	return out
}
