package domain

import (
	"encoding/json"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// contractManifest is a manifest that declares something of every part of
// the contract.
func contractManifest(t *testing.T) Manifest {
	t.Helper()
	m, err := ParseManifest(json.RawMessage(`{
	  "app": "support", "roots": ["front", "assistant"],
	  "session": {
	    "roles": {"customer": {"max": 1, "principal": true}},
	    "partition": {"by": "region"},
	    "exposed": [{"root": "front"}, {"root": "assistant", "events": {"retract": false}}]
	  },
	  "agents": {
	    "front": {"instructions": "prompt:file:front", "modules": {"clientEvents": {"subtypes": ["participant_joined"]}},
	      "participants": ["customer"],
	      "client_tools": [{"name": "pick_slot", "description": "Pick a slot", "params": {"type": "object", "properties": {"day": {"type": "string"}}}}]},
	    "assistant": {"instructions": "You help.", "modules": {}, "participants": ["customer"]}
	  },
	  "vars": {"TENANT": {"type": "string"}},
	  "inputs": {"region": {"type": "string", "required": true}},
	  "models": {"fast": {}},
	  "imports": ["arbor:http"],
	  "prompt_files": {"front": "Greet the customer."},
	  "doc_files": {"docs/faq.md": "FAQ"},
	  "peers": [{"from": "assistant", "to": "front"}],
	  "uses": {"artifacts": {"kinds": {"ticket": {"schema": {"type": "object", "properties": {"title": {"type": "string"}}}}}}},
	  "http": {"crm": {"url": "https://crm.example", "methods": ["GET"]}}
	}`))
	require.NoError(t, err)
	return m
}

func edit(t *testing.T, f func(m *Manifest)) string {
	m := contractManifest(t)
	f(&m)
	return ContractOf(m).Hash()
}

func TestContractHashIsStable(t *testing.T) {
	h := ContractOf(contractManifest(t)).Hash()
	assert.Regexp(t, regexp.MustCompile(`^[0-9a-f]{64}$`), h)
	for range 20 {
		assert.Equal(t, h, ContractOf(contractManifest(t)).Hash(), "the same manifest, the same hash (maps are canonical)")
	}
}

func TestContractHashIgnoresWhatClientsDoNotBindTo(t *testing.T) {
	base := ContractOf(contractManifest(t)).Hash()
	assert.Equal(t, base, edit(t, func(m *Manifest) { m.PromptFiles = map[string]string{"front": "Say hello."} }), "a prompt's text")
	assert.Equal(t, base, edit(t, func(m *Manifest) { m.Session.Partition.Mode = PartitionMany }), "many named is many by default")
	assert.Equal(t, base, edit(t, func(m *Manifest) { m.Session.Partition.From = PartitionFromSubject }), "where the partition's value comes from")
	assert.Equal(t, base, edit(t, func(m *Manifest) {
		a := m.Agents["assistant"]
		a.Instructions = "You help a lot."
		m.Agents["assistant"] = a
	}), "an agent's instructions")
	assert.Equal(t, base, edit(t, func(m *Manifest) { m.DocFiles = map[string]string{"docs/faq.md": "FAQ v2"} }), "a doc file")
	assert.Equal(t, base, edit(t, func(m *Manifest) {
		m.Agents["helper"] = AgentDef{Modules: map[string]json.RawMessage{}}
	}), "a definition that is not a root")
}

func TestContractHashChangesWithTheContract(t *testing.T) {
	base := ContractOf(contractManifest(t)).Hash()
	for name, f := range map[string]func(m *Manifest){
		"a root added": func(m *Manifest) {
			m.Roots = append(m.Roots, "extra")
			m.Agents["extra"] = AgentDef{Modules: map[string]json.RawMessage{}}
		},
		"a root removed": func(m *Manifest) { m.Roots = []string{"front"}; m.Peers = nil },
		"the exposed order": func(m *Manifest) {
			m.Session.Exposed[0], m.Session.Exposed[1] = m.Session.Exposed[1], m.Session.Exposed[0]
		},
		"an exposed root removed": func(m *Manifest) { m.Session.Exposed = m.Session.Exposed[:1] },
		"an exposed entry's events": func(m *Manifest) {
			on := true
			m.Session.Exposed[1].Events = &EventExposure{Retract: &on}
		},
		"an exposed entry's events added": func(m *Manifest) {
			on := true
			m.Session.Exposed[0].Events = &EventExposure{Fallback: &on}
		},
		"a root's gate": func(m *Manifest) {
			a := m.Agents["assistant"]
			a.Participants = []string{"customer", "agent"}
			m.Agents["assistant"] = a
			m.Session.Roles["agent"] = ParticipantRole{Max: 1}
		},
		"a role changed": func(m *Manifest) { m.Session.Roles["customer"] = ParticipantRole{Max: 2, Principal: true} },
		"a role added":   func(m *Manifest) { m.Session.Roles["agent"] = ParticipantRole{Max: 1} },
		"a role's may": func(m *Manifest) {
			m.Session.Roles["customer"] = ParticipantRole{Max: 1, Principal: true, May: []string{"artifacts.read"}}
		},
		"a peer edge":    func(m *Manifest) { m.Peers = nil },
		"an input added": func(m *Manifest) { m.Inputs["topic"] = LabelSpec{Type: LabelString} },
		"an input changed": func(m *Manifest) {
			m.Inputs["region"] = LabelSpec{Type: LabelString, Required: true, Enum: []string{"eu", "us"}}
		},
		"the partition":        func(m *Manifest) { m.Session.Partition = nil },
		"the partition's mode": func(m *Manifest) { m.Session.Partition.Mode = PartitionOne },
		"a kind's schema": func(m *Manifest) {
			m.Uses["artifacts"] = json.RawMessage(`{"kinds": {"ticket": {"schema": {"type": "object", "properties": {"title": {"type": "integer"}}}}}}`)
		},
		"a kind added": func(m *Manifest) {
			m.Uses["artifacts"] = json.RawMessage(`{"kinds": {"ticket": {"schema": {"type": "object", "properties": {"title": {"type": "string"}}}}, "note": {}}}`)
		},
		"a client tool's params": func(m *Manifest) {
			a := m.Agents["front"]
			a.ClientTools = []ClientToolDecl{{Name: "pick_slot", Description: "Pick a slot", Params: json.RawMessage(`{"type":"object"}`)}}
			m.Agents["front"] = a
		},
		"a client tool removed": func(m *Manifest) {
			a := m.Agents["front"]
			a.ClientTools = nil
			m.Agents["front"] = a
		},
		"client events": func(m *Manifest) {
			a := m.Agents["front"]
			a.Modules = map[string]json.RawMessage{ModuleClientEvents: json.RawMessage(`{"subtypes":["participant_left"]}`)}
			m.Agents["front"] = a
		},
		"a var":        func(m *Manifest) { m.Vars["REGION"] = LabelSpec{Type: LabelString} },
		"a label":      func(m *Manifest) { m.Labels = map[string]LabelSpec{"tier": {Type: LabelString}} },
		"a model role": func(m *Manifest) { m.Models["smart"] = ModelRole{} },
		"an import":    func(m *Manifest) { m.Imports = nil },
		"an endpoint": func(m *Manifest) {
			m.HTTP["crm"] = HTTPEndpointDecl{URL: "https://crm.example", Methods: []string{"GET", "POST"}}
		},
	} {
		assert.NotEqual(t, base, edit(t, f), name)
	}
}

func TestContractIsCanonical(t *testing.T) {
	a := contractManifest(t)
	b := contractManifest(t)
	b.Roots = []string{"assistant", "front"}
	b.Uses["artifacts"] = json.RawMessage(`{ "kinds" : { "ticket": {"schema": {"properties": {"title": {"type": "string"}}, "type": "object"}}}}`)
	assert.Equal(t, ContractOf(a).Hash(), ContractOf(b).Hash(), "root order and a schema's spelling do not change the contract")
	assert.Equal(t, []ContractClientTool{{Agent: "front", Name: "pick_slot", Description: "Pick a slot",
		Params: json.RawMessage(`{"properties":{"day":{"type":"string"}},"type":"object"}`)}}, ContractOf(a).ClientTools)
	assert.JSONEq(t, `{"schema":{"properties":{"title":{"type":"string"}},"type":"object"}}`, string(ContractOf(a).Kinds["ticket"]))
}
