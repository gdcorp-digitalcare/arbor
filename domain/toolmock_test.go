package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A tool's output schema is declared beside it and recorded on its
// agent's definition (tool_output, by tool name); a mock tool (output, no
// handler) is named in mock_tools (docs/2026-10-21-design-eval.md §5.6).
func TestParseManifest_ToolOutputAndMockTools(t *testing.T) {
	m, err := domain.ParseManifest(retryManifest(`{"modules": {}, "tool_output": {
	  "lookup": {"type": "object", "properties": {"id": {"type": "string"}}}
	}, "mock_tools": ["lookup"]}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"type": "object", "properties": {"id": {"type": "string"}}}`, string(m.Agents["a"].ToolOutput["lookup"]))
	assert.Equal(t, []domain.MockTool{{Agent: "a", Tool: "lookup"}}, m.MockTools())
}

// A mock tool without an output schema has nothing to be answered
// against; a schema that is not an object is no schema.
func TestParseManifest_MockToolNeedsAnOutputSchema(t *testing.T) {
	_, err := domain.ParseManifest(retryManifest(`{"modules": {}, "tool_output": {"x": "string"}, "mock_tools": ["y"]}`))
	assert.Equal(t, map[string]string{
		"agents.a.tool_output.x": "format.schema",
		"agents.a.mock_tools[0]": "required",
	}, detailCodes(t, err))
}

// An actor has no loop, so it has no tools to hold to a schema or mock.
func TestParseManifest_ActorHasNoToolOutput(t *testing.T) {
	_, err := domain.ParseManifest(retryManifest(`{"kind": "actor", "modules": {}, "tool_output": {"x": {"type": "object"}}, "mock_tools": ["x"]}`))
	assert.Equal(t, map[string]string{"agents.a.tool_output": "not_applicable", "agents.a.mock_tools": "not_applicable"}, detailCodes(t, err))
}

// tools.mock is generate or refuse; refuse is the default.
func TestToolSettings_Mock(t *testing.T) {
	assert.Equal(t, domain.ToolsMockRefuse, (*domain.ToolSettings)(nil).MockOrDefault())
	assert.Equal(t, domain.ToolsMockRefuse, (&domain.ToolSettings{}).MockOrDefault())
	assert.Equal(t, domain.ToolsMockGenerate, (&domain.ToolSettings{Mock: "generate"}).MockOrDefault())

	err := domain.ValidateSettingsShape(domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience("customer")}}, AppWideSettings: domain.AppWideSettings{ToolPolicy: &domain.ToolSettings{Mock: "maybe"}}})
	assert.Equal(t, map[string]string{"app.tools.mock": "enum"}, detailCodes(t, err))
	require.NoError(t, domain.ValidateSettingsShape(domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience("customer")}}, AppWideSettings: domain.AppWideSettings{ToolPolicy: &domain.ToolSettings{Mock: "generate"}}}))
}

// A manifest's mock tools are refused unless the environment's tools.mock
// is generate: one detail per tool, on the setting that would admit it.
func TestMockToolDetails(t *testing.T) {
	m := domain.Manifest{App: "care", Agents: map[string]domain.AgentDef{
		"b": {MockTools: []string{"ship", "charge"}, ToolOutput: map[string]json.RawMessage{"ship": json.RawMessage(`{}`), "charge": json.RawMessage(`{}`)}},
		"a": {MockTools: []string{"lookup"}, ToolOutput: map[string]json.RawMessage{"lookup": json.RawMessage(`{}`)}},
		"c": {},
	}}
	assert.Equal(t, []domain.MockTool{{"a", "lookup"}, {"b", "charge"}, {"b", "ship"}}, m.MockTools())
	refused := domain.MockToolDetails(m, domain.AppSettings{})
	require.Len(t, refused, 3)
	for _, d := range refused {
		assert.Equal(t, "app.tools.mock", d.Field)
		assert.Equal(t, "refused", d.Code)
	}
	assert.Contains(t, refused[0].Message, "agent a's tool lookup is a mock")
	assert.Len(t, domain.MockToolDetails(m, domain.AppSettings{AppWideSettings: domain.AppWideSettings{ToolPolicy: &domain.ToolSettings{Mock: domain.ToolsMockRefuse}}}), 3)
	assert.Empty(t, domain.MockToolDetails(m, domain.AppSettings{AppWideSettings: domain.AppWideSettings{ToolPolicy: &domain.ToolSettings{Mock: domain.ToolsMockGenerate}}}))
	assert.Empty(t, domain.MockToolDetails(domain.Manifest{}, domain.AppSettings{}), "no mock tool, nothing refused")
}

// A tool result's unit of record is the handler's result, before an after
// hook shaped it.
func TestItemHandledText(t *testing.T) {
	it := domain.FunctionResult("c1", "lookup", `{"shown":true}`)
	assert.Equal(t, `{"shown":true}`, it.HandledText())
	it.Arbor = &domain.ItemMeta{Handled: json.RawMessage(`{"raw":true}`)}
	assert.Equal(t, `{"raw":true}`, it.HandledText())
}
