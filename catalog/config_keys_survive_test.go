package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
)

// K-41's class (docs/configuration-model.md §2): the defaults, the
// environment document and the overrides merge RFC 7386, an object key by
// key, so one key of a block at a higher level leaves the lower levels'
// other keys of the block.
func TestKeysSurvive_TheSettingsDocumentsMergeKeyByKey(t *testing.T) {
	defaults := json.RawMessage(`{"actor": {"one": {"model": {"model": "m", "max_tokens": 3}, "lifetime": {"maxRetries": 4}}}, "coding": {"check": {"go": "vet", "ts": "tsc"}}}`)
	env := json.RawMessage(`{"actor": {"one": {"model": {"temperature": 0.2}}}, "coding": {"sandbox": "auto"}}`)
	overrides := json.RawMessage(`{"actor": {"one": {"lifetime": {"idle": "1h"}}}, "coding": {"check": {"go": "build"}}}`)

	merged, err := catalog.MergeSettingsDocs(defaults, env, overrides)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(merged, &got))
	one := got["actor"].(map[string]any)["one"].(map[string]any)
	assert.Equal(t, map[string]any{"model": "m", "max_tokens": float64(3), "temperature": 0.2}, one["model"])
	assert.Equal(t, map[string]any{"maxRetries": float64(4), "idle": "1h"}, one["lifetime"])
	assert.Equal(t, map[string]any{"check": map[string]any{"go": "build", "ts": "tsc"}, "sandbox": "auto"}, got["coding"])
}
