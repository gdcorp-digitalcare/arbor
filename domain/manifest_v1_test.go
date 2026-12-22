package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The manifest's v1 grants and params_schema are gone (defect pass P10):
// no session took access from them, yet ParseManifest checked grants. A
// manifest that carries them reads as one that does not, as any key the
// manifest does not know does, and the parsed manifest has neither.
func TestTheManifestHasNoV1GrantsOrParamsSchema(t *testing.T) {
	raw := json.RawMessage(`{"app":"xyz","roots":["front"],"agents":{"front":{}},"session":{"exposed":[{"root":"front"}]},
		"grants":[{"agent":"ghost","principal":"nobody","actions":[]}],"params_schema":{"type":"object"}}`)
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err, "the v1 keys are no part of the manifest: nothing checks them")
	out, err := json.Marshal(m)
	require.NoError(t, err)
	var keys map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(out, &keys))
	assert.NotContains(t, keys, "grants")
	assert.NotContains(t, keys, "params_schema")
}
