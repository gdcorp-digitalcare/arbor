package cli

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `arbor admin host bootstrap get` reads the hash through the node and prints it, nothing else of a secret.
func TestAdminHostBootstrapGetPrintsTheHashAlone(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	srv, reqs, _ := checkServer(t, `{"runtime":"large","arn":"arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/large-GhIjKl","epoch":2,"sha256":"`+sha+`"}`)
	cfg := &cliConfig{Server: srv.URL}

	out, err := runCheckAdmin(t, cfg, "", "host", "bootstrap", "get", "--runtime", "large")
	require.NoError(t, err)
	assert.Equal(t, []string{"GET /v1/admin/hosts/bootstrap?runtime=large"}, *reqs)
	assert.Equal(t, sha+"\n", out)

	out, err = runCheckAdmin(t, cfg, "", "host", "bootstrap", "get", "--runtime", "large", "--json")
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &body), out)
	assert.Equal(t, sha, body["sha256"])
	assert.EqualValues(t, 2, body["epoch"])
	assert.Len(t, body, 4, "the runtime, its ARN, the epoch and the hash: no secret")

	_, err = runCheckAdmin(t, cfg, "", "host", "bootstrap", "get")
	require.Error(t, err, "the runtime is required")
}
