package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// A mock tool (an output schema and no handler, docs/2026-10-21-design-eval.md §5.6)
// is the environment's decision, as a capability is: under tools.mock
// refuse (the default) it blocks the revision and fails session creation;
// under generate the model answers it and nothing blocks.
func TestAMockToolIsRefusedUnlessTheEnvironmentGeneratesIt(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(`{"app": "care", "roots": ["front"], "session": {"exposed": ["front"]}, "agents": {"front": {"modules": {},
	  "tool_output": {"lookup_order": {"type": "object"}}, "mock_tools": ["lookup_order"]}}}`))
	require.NoError(t, err)

	check := catalog.CheckRevision(nil, m, domain.AppSettings{}, nil, nil)
	assert.Equal(t, map[string]string{"app.tools.mock": "refused"}, fieldsOf(check.Blocking))
	assert.Contains(t, check.Blocking[0].Message, "lookup_order")
	require.Error(t, check.Err())
	err = catalog.CheckCrashRisk(m, domain.AppSettings{})
	require.Error(t, err, "a session is refused too")
	assert.Equal(t, domain.CodeInvalidSettings, domain.CodeOf(err))
	assert.Equal(t, map[string]string{"app.tools.mock": "refused"}, fieldsOf(domain.As(err).Details))

	generate := domain.AppSettings{AppWideSettings: domain.AppWideSettings{ToolPolicy: &domain.ToolSettings{Mock: domain.ToolsMockGenerate}}}
	assert.Empty(t, catalog.CheckRevision(nil, m, generate, nil, nil).Blocking)
	require.NoError(t, catalog.CheckCrashRisk(m, generate))
}

// app.tools.mock lives in the environment document: a deploy's defaults
// may not opt a bundle into answering its own mocks.
func TestToolsMockIsAnEnvironmentSetting(t *testing.T) {
	var found *catalog.SchemaField
	for _, f := range catalog.SettingsSchema(shipped()) {
		for i, c := range f.Fields {
			if c.Path == "app.tools" {
				found = &f.Fields[i]
			}
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, catalog.HomeEnvironment, found.HomeOf())
	require.Len(t, found.Fields, 1)
	assert.Equal(t, "app.tools.mock", found.Fields[0].Path)
	assert.Equal(t, domain.ToolsMockRefuse, found.Fields[0].Default)
}
