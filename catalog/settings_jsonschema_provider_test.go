package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
)

// A model config's provider is one of the fleet's providers when the
// schema is asked with their names (the schema route reads them), so JSON
// mode completes them; asked with none, it is a name of the right form.
func TestSettingsJSONSchemaProviderEnum(t *testing.T) {
	provider := func(raw json.RawMessage) map[string]any {
		var root map[string]any
		require.NoError(t, json.Unmarshal(raw, &root))
		return root["$defs"].(map[string]any)["ModelConfig"].(map[string]any)["properties"].(map[string]any)["provider"].(map[string]any)
	}
	withNames := provider(catalog.SettingsJSONSchema(shipped(), "cf", "anthropic"))
	assert.Equal(t, []any{"anthropic", "cf"}, withNames["enum"], "sorted")
	assert.NotEmpty(t, withNames["description"])
	bare := provider(catalog.SettingsJSONSchema(shipped()))
	assert.Nil(t, bare["enum"])
	assert.Equal(t, "^[a-z][a-z0-9_-]{0,31}$", bare["pattern"])

	var s jsonschema.Schema
	require.NoError(t, json.Unmarshal(catalog.SettingsJSONSchema(shipped(), "cf"), &s))
	r, err := s.Resolve(nil)
	require.NoError(t, err)
	assert.NoError(t, validateSettings(t, r, `{"name":"care","role":{"user":["customer"]},"model":{"fast":{"provider":"cf","model":"qwen3.8-27b"}}}`))
	assert.Error(t, validateSettings(t, r, `{"name":"care","role":{"user":["customer"]},"model":{"fast":{"provider":"nope","model":"qwen3.8-27b"}}}`))
}
