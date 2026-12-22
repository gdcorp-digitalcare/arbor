package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// A release's capabilities read against an environment: each declared
// module with the policy's word on it and how a revision would stand, and
// each module only the settings name.
func TestReadCapabilities(t *testing.T) {
	var m domain.Manifest
	require.NoError(t, json.Unmarshal([]byte(`{"app":"care","imports":["arbor:http","arbor:node","arbor:crypto"],"uses":{"memory":{}},
	  "http":{"billing":{"url":"https://billing.example/api"}}}`), &m))
	var s domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{"capability":{"arbor:http":{"hosts":["other.example"]},"arbor:memory":false,"arbor:shell":false}}`), &s))
	got := catalog.ReadCapabilities(nil, m, s, []string{"arbor:http", "arbor:node", "arbor:memory"})
	byName := map[string]catalog.CapabilityReading{}
	var names []string
	for _, r := range got {
		byName[r.Name] = r
		names = append(names, r.Name)
	}
	assert.Equal(t, []string{"arbor:crypto", "arbor:http", "arbor:memory", "arbor:node", "arbor:shell"}, names)

	crypto := byName["arbor:crypto"]
	assert.Equal(t, catalog.CapabilityUnset, crypto.State)
	assert.True(t, crypto.Declared)
	assert.Equal(t, catalog.CapabilityAbsent, crypto.Check, "the node lacks it")
	assert.JSONEq(t, `null`, string(crypto.Policy))

	http := byName["arbor:http"]
	assert.Equal(t, catalog.CapabilityGranted, http.State)
	assert.JSONEq(t, `{"hosts":["other.example"]}`, string(http.Policy))
	assert.Equal(t, catalog.CapabilityRefused, http.Check, "the endpoint is off the allowed hosts")
	assert.Contains(t, http.Detail, "billing")

	mem := byName["arbor:memory"]
	assert.Equal(t, catalog.CapabilityResource, mem.Kind)
	assert.Equal(t, catalog.CapabilityRefused, mem.State)
	assert.Equal(t, catalog.CapabilityRefused, mem.Check)

	node := byName["arbor:node"]
	assert.Equal(t, catalog.CapabilityUnset, node.State)
	assert.Equal(t, catalog.CapabilityRefused, node.Check, "arbor:node needs a policy")

	shell := byName["arbor:shell"]
	assert.False(t, shell.Declared)
	assert.Equal(t, "", shell.Kind)
	assert.Equal(t, catalog.CapabilityRefused, shell.State)
	assert.Equal(t, "", shell.Check)
}
