package shipped_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/docs"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/console"
)

// guideNode is a node given the shipped documentation, as the binary's
// main gives every node it builds (arbor.WithDocs).
func guideNode(t *testing.T) *arbortest.Node {
	return arbortest.New(t, arbortest.WithArborOptions(arbor.WithDocs(docs.FS())))
}

// consoleTools is the console module's tools on n, by name (as
// tests/scenarios' helper of the name).
func consoleTools(t *testing.T, n *arbortest.Node) map[string]module.Tool {
	t.Helper()
	m, ok := n.App.Modules.Get(console.Name)
	require.True(t, ok, "every node has the console module")
	d, err := m.Declare(json.RawMessage(`{}`))
	require.NoError(t, err)
	out := map[string]module.Tool{}
	for _, tl := range m.For(module.ActorScope{Kind: domain.DefinitionAgent}, d).Tools() {
		out[tl.Name] = tl
	}
	return out
}

// read_guide lists the scripting guide's headings and reads one section
// (moved from tests/scenarios' TestConsoleReadsSourcesExamplesAndTheGuide,
// which keeps the sources and the examples).
func TestConsoleReadsTheGuide(t *testing.T) {
	n := guideNode(t)
	tools := consoleTools(t, n)
	ops := domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead}}
	call := func(name, args string) map[string]any {
		t.Helper()
		raw, err := tools[name].Call(n.Ctx, module.CallInfo{CallID: "c", Identity: ops}, json.RawMessage(args))
		require.NoError(t, err, "%s %s", name, args)
		var out map[string]any
		require.NoError(t, json.Unmarshal(raw, &out))
		return out
	}
	var err error

	guide := call(console.ToolReadGuide, `{}`)
	var headings []string
	for _, h := range guide["sections"].([]any) {
		headings = append(headings, h.(string))
	}
	assert.Contains(t, headings, "Prompts")
	assert.Contains(t, headings, "Linting")
	assert.Contains(t, headings, "3. API reference")
	sec := call(console.ToolReadGuide, `{"section":"prompts"}`)
	assert.Equal(t, "Prompts", sec["section"])
	assert.Contains(t, sec["markdown"], "### Prompts\n")
	assert.NotContains(t, sec["markdown"], "### Hooks", "one section, up to the next heading")
	assert.Equal(t, "3. API reference", call(console.ToolReadGuide, `{"section":"API reference"}`)["section"], "the number is optional")
	_, err = tools[console.ToolReadGuide].Call(n.Ctx, module.CallInfo{CallID: "c", Identity: ops}, json.RawMessage(`{"section":"Nope"}`))
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

// Moved from tests/scenarios/scenario_console_test.go.
// read_guide takes loose names: a heading as written, then a part of one,
// then the words of one (a plural for a singular), ignoring case; the
// guide's "#### " headings are sections too, and a section runs to the
// next heading of its level or above. No match still lists the headings.
func TestConsoleReadGuideTakesLooseNames(t *testing.T) {
	n := guideNode(t)
	guide := consoleTools(t, n)[console.ToolReadGuide]
	ops := domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead}}
	read := func(section string) (string, string) {
		t.Helper()
		raw, err := guide.Call(n.Ctx, module.CallInfo{CallID: "c", Identity: ops}, json.RawMessage(`{"section":"`+section+`"}`))
		require.NoError(t, err, section)
		var out struct{ Section, Markdown string }
		require.NoError(t, json.Unmarshal(raw, &out))
		return out.Section, out.Markdown
	}
	for asked, want := range map[string]string{
		"participants": "Participants", "models": "Model roles", "MODEL ROLES": "Model roles", "model role": "Model roles",
		"hooks": "Hooks", "route mode": "Route modes", "definition": "Definitions", "held calls": "Held calls: approval, client tools, external work",
	} {
		got, _ := read(asked)
		assert.Equal(t, want, got, "%q", asked)
	}
	_, md := read("Bundle")
	assert.Contains(t, md, "#### Participants", "a section holds its subsections")
	assert.NotContains(t, md, "### Prompts", "up to the next heading of its level")
	_, md = read("Participants")
	assert.NotContains(t, md, "#### Route modes", "a subsection runs to the next of its level")

	_, err := guide.Call(n.Ctx, module.CallInfo{CallID: "c", Identity: ops}, json.RawMessage(`{"section":"zebras"}`))
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	assert.Contains(t, err.Error(), "Model roles", "the refusal lists the headings")
}
