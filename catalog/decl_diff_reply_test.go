package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// A typed reply's schema is part of the contract: declaring one, changing
// it and dropping it each show in the diff's replies section, by
// definition, and each is a contract change. Its retries are not.
func TestDiffDeclarationsReplies(t *testing.T) {
	two := 2
	with := func(schema string, retries *int) domain.Manifest {
		m := domain.Manifest{App: "triage", Roots: []string{"desk"}, Agents: map[string]domain.AgentDef{"desk": {Modules: map[string]json.RawMessage{}}}}
		if schema != "" {
			m.Agents["desk"] = domain.AgentDef{Modules: map[string]json.RawMessage{}, Reply: &domain.ReplyDecl{Schema: json.RawMessage(schema), Retries: retries}}
		}
		return m
	}
	plain := with("", nil)
	typed := with(`{"type": "object", "required": ["category"]}`, nil)

	d := catalog.DiffDeclarations(plain, typed)
	assert.Equal(t, []catalog.DeclItem{{Name: "desk", Desc: `{"required":["category"],"type":"object"}`}}, d.Replies.Added)
	assert.True(t, d.ContractChanged())

	d = catalog.DiffDeclarations(typed, with(`{"type": "object", "required": ["urgency"]}`, nil))
	require.Len(t, d.Replies.Changed, 1)
	assert.Equal(t, "desk", d.Replies.Changed[0].Name)
	assert.True(t, d.ContractChanged())

	d = catalog.DiffDeclarations(typed, plain)
	assert.Equal(t, []catalog.DeclItem{{Name: "desk", Desc: `{"required":["category"],"type":"object"}`}}, d.Replies.Removed)

	d = catalog.DiffDeclarations(typed, with(`{"required": ["category"], "type": "object"}`, &two))
	assert.True(t, d.Empty(), "a respelling and another retry count change nothing a client binds to")

	raw, err := json.Marshal(catalog.DiffDeclarations(plain, plain))
	require.NoError(t, err)
	var sections map[string]catalog.DeclSection
	require.NoError(t, json.Unmarshal(raw, &sections))
	require.Contains(t, sections, "replies")
	assert.NotNil(t, sections["replies"].Added)
}

// structured is a key of every model's settings form: native or prompted.
func TestSettingsSchemaHasStructured(t *testing.T) {
	var found *catalog.SchemaField
	var walk func(fs []catalog.SchemaField)
	walk = func(fs []catalog.SchemaField) {
		for i := range fs {
			if fs[i].Path == "app.model.structured" {
				found = &fs[i]
			}
			walk(fs[i].Fields)
		}
	}
	walk(catalog.SettingsSchema(shipped()))
	require.NotNil(t, found, "app.model.structured")
	assert.Equal(t, []string{domain.StructuredNative, domain.StructuredPrompted}, found.Enum)
}
