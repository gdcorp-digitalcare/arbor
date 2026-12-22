package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The diff's contract sections (docs/2026-10-10-design-application.md §4): what a
// conflict.contract_changed names. A change to anything only the app's
// inside sees (a prompt's text) is no contract change.
func TestDiffDeclarationsContractSections(t *testing.T) {
	base := func() domain.Manifest {
		return domain.Manifest{App: "support", Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front"}}}, Roots: []string{"front", "assistant"},
			Agents: map[string]domain.AgentDef{
				"front":     {Modules: map[string]json.RawMessage{}},
				"assistant": {Modules: map[string]json.RawMessage{}},
			},
			PromptFiles: map[string]string{"front": "Hello."}}
	}
	same := catalog.DiffDeclarations(base(), func() domain.Manifest { m := base(); m.PromptFiles["front"] = "Hi."; return m }())
	assert.True(t, same.Empty())
	assert.False(t, same.ContractChanged(), "a prompt's text is not the contract")

	to := base()
	to.Peers = []domain.PeerEdge{{From: "assistant", To: "front"}}
	to.Inputs = map[string]domain.LabelSpec{"region": {Type: domain.LabelString}}
	to.Session.Partition = &domain.PartitionDecl{By: "region"}
	to.Uses = map[string]json.RawMessage{"artifacts": json.RawMessage(`{"kinds": {"ticket": {"schema": {"type": "object"}}}}`)}
	to.Agents["front"] = domain.AgentDef{Modules: map[string]json.RawMessage{domain.ModuleClientEvents: json.RawMessage(`{"subtypes": ["participant_joined"]}`)},
		ClientTools: []domain.ClientToolDecl{{Name: "pick_slot", Description: "Pick a slot", Params: json.RawMessage(`{"type": "object"}`)}}}
	to.HTTP = map[string]domain.HTTPEndpointDecl{"crm": {URL: "https://crm.example", Methods: []string{"POST", "GET"}}}
	to.Session.Roles = map[string]domain.ParticipantRole{"customer": {Max: 1, Principal: true, May: []string{"artifacts.read"}}}
	to.Session.Exposed = []domain.ExposedRoot{{Root: "front"}, {Root: "assistant", Events: &domain.EventExposure{Retract: new(bool)}}}
	d := catalog.DiffDeclarations(base(), to)
	assert.True(t, d.ContractChanged())

	assert.Equal(t, []catalog.DeclItem{{Name: "assistant -> front", Desc: "peer edge"}}, d.Peers.Added)
	assert.Equal(t, []catalog.DeclItem{{Name: "region", Desc: "partition input"}}, d.Partition.Added)
	assert.Equal(t, []catalog.DeclItem{{Name: "ticket", Desc: `{"schema":{"type":"object"}}`}}, d.Kinds.Added)
	assert.Equal(t, []catalog.DeclItem{{Name: "front.pick_slot", Desc: `Pick a slot; params {"type":"object"}`}}, d.ClientTools.Added)
	assert.Equal(t, []catalog.DeclItem{{Name: "front", Desc: `{"subtypes":["participant_joined"]}`}}, d.ClientEvents.Added)
	assert.Equal(t, []catalog.DeclItem{{Name: "crm", Desc: "GET, POST"}}, d.HTTP.Added)
	assert.Equal(t, []catalog.DeclItem{{Name: "customer", Desc: "max 1, principal, join self, may artifacts.read", NeedsSettings: true}}, d.Roles.Added)
	assert.Equal(t, []catalog.DeclItem{{Name: "assistant", Desc: `exposed, 2 of 2, events {"retract":false}`}}, d.Exposed.Added, "the exposed list where the gateways were")
	assert.Equal(t, []catalog.DeclChange{{Name: "front", From: "exposed, 1 of 1", To: "exposed, 1 of 2"}}, d.Exposed.Changed)

	// the exposed list's order is the contract's
	swapped := to
	swapped.Session.Exposed = []domain.ExposedRoot{to.Session.Exposed[1], to.Session.Exposed[0]}
	d2 := catalog.DiffDeclarations(to, swapped)
	assert.True(t, d2.ContractChanged())
	assert.Len(t, d2.Exposed.Changed, 2)

	// a changed schema and a changed client tool are changes, not add and remove
	again := to
	again.Uses = map[string]json.RawMessage{"artifacts": json.RawMessage(`{"kinds": {"ticket": {"schema": {"type": "string"}}}}`)}
	again.Agents = map[string]domain.AgentDef{"assistant": to.Agents["assistant"], "front": {Modules: to.Agents["front"].Modules,
		ClientTools: []domain.ClientToolDecl{{Name: "pick_slot", Description: "Pick a slot", Params: json.RawMessage(`{"type": "object", "required": ["day"]}`)}}}}
	d = catalog.DiffDeclarations(to, again)
	require.Len(t, d.Kinds.Changed, 1)
	assert.Equal(t, "ticket", d.Kinds.Changed[0].Name)
	require.Len(t, d.ClientTools.Changed, 1)
	assert.Equal(t, "front.pick_slot", d.ClientTools.Changed[0].Name)
	assert.True(t, d.ContractChanged())

	// a partition's mode is a change of the partition
	once := to
	once.Session.Partition = &domain.PartitionDecl{By: "region", Mode: domain.PartitionOnce}
	d = catalog.DiffDeclarations(to, once)
	require.Len(t, d.Partition.Changed, 1)
	assert.Equal(t, "region", d.Partition.Changed[0].Name)
	assert.True(t, d.ContractChanged())
	assert.Equal(t, []catalog.DeclItem{{Name: "region", Desc: "partition input, mode once"}}, catalog.DiffDeclarations(base(), once).Partition.Added)

	// the diff's JSON carries every section, never null
	raw, err := json.Marshal(catalog.DiffDeclarations(base(), base()))
	require.NoError(t, err)
	var sections map[string]catalog.DeclSection
	require.NoError(t, json.Unmarshal(raw, &sections))
	for _, k := range []string{"vars", "inputs", "labels", "roles", "imports", "prompts", "models", "roots", "exposed",
		"peers", "partition", "kinds", "client_tools", "client_events", "http"} {
		assert.Contains(t, sections, k)
		assert.NotNil(t, sections[k].Added, k)
	}
}

// A root's route mode and the roles it admits are part of what it declares
// once it declares them.
func TestDiffDeclarationsRootAdmitsAndInstance(t *testing.T) {
	m := func(def domain.AgentDef) domain.Manifest {
		return domain.Manifest{App: "rpg", Roots: []string{"table"}, Agents: map[string]domain.AgentDef{"table": def},
			Session: domain.SessionDecl{Roles: map[string]domain.ParticipantRole{"gm": {Max: 1, Principal: true}, "player": {Max: 4}}}}
	}
	d := catalog.DiffDeclarations(m(domain.AgentDef{}), m(domain.AgentDef{Participants: []string{"gm", "player"}, Instance: "participant"}))
	assert.Equal(t, []catalog.DeclChange{{Name: "table", From: "root", To: "root, instance participant, admits gm, player"}}, d.Roots.Changed)
	assert.True(t, d.ContractChanged())
}
