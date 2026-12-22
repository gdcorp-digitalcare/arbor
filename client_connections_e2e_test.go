package arbor_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The generated client's connections end to end (docs/2026-11-10-design-connections.md
// §2, §10 N5): the package built from client/src, run in node against a node
// whose connections module reaches the in-process fake provider. A front end
// lists what the app declares before any session, reads the caller's status
// in a session, starts a connect and sends the person to the URL; the
// person consents and the provider's redirect reaches the node's callback;
// the status then reads connected with a refresh token held. No token in
// anything the script read.

const clientConnScriptBefore = `
const { connect } = await import(process.env.ARBOR_CLIENT);
const arbor = connect({ url: process.env.ARBOR_URL, token: process.env.ARBOR_TOKEN });
const out = {};
out.declared = await arbor.declaredConnections('support');
const s = await arbor.sessions.open('support');
out.session = s.id;
out.before = await s.connections();
const a = await s.connect('jira', { returnTo: 'https://app.example/back' });
out.url = a.url;
out.expiresAt = a.expiresAt;
console.log(JSON.stringify(out));
`

const clientConnScriptAfter = `
const { connect } = await import(process.env.ARBOR_CLIENT);
const arbor = connect({ url: process.env.ARBOR_URL, token: process.env.ARBOR_TOKEN });
const s = arbor.sessions.get('support', process.env.ARBOR_SESSION);
console.log(JSON.stringify({ after: await s.connections() }));
`

func runClientScript(t *testing.T, nodeBin, dist, script string, env ...string) (map[string]any, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "script.mjs")
	require.NoError(t, os.WriteFile(p, []byte(script), 0o644))
	cmd := exec.Command(nodeBin, p)
	cmd.Env = append(append(os.Environ(), "ARBOR_CLIENT=file://"+filepath.ToSlash(filepath.Join(dist, "index.js"))), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	require.NoError(t, cmd.Run(), "node: %s\n%s", stderr.String(), stdout.String())
	line := strings.TrimSpace(stdout.String())
	line = line[strings.LastIndex(line, "\n")+1:]
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &out), stdout.String())
	return out, stdout.String()
}

func TestTheClientListsAndConnectsAConnection(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	require.NoError(t, err, "node is required on PATH to run the client SDK end to end")
	dist := t.TempDir()
	buildClient(t, dist)
	e := newE2E(t, e2eStores["memory"])
	alice := e.n.IdentityIn("acme", "cust-alice", domain.AudienceCustomer)
	env := []string{"ARBOR_URL=" + e.n.URL(), "ARBOR_TOKEN=" + alice.Token}

	out, raw := runClientScript(t, nodeBin, dist, clientConnScriptBefore, env...)
	e.bodies = append(e.bodies, raw)
	assert.Equal(t, []any{
		map[string]any{"name": "jira", "provider": "fakejira", "as": []any{"participant"}, "scopes": []any{"read:jira-work", "offline_access"}},
		map[string]any{"name": "repo", "provider": "fakejira", "as": []any{"app"}, "scopes": []any{"read:jira-work"}},
		map[string]any{"name": "team", "provider": "fakejira", "as": []any{"partition"}, "scopes": []any{}, "role": "admin"},
	}, out["declared"], "what the app declares, by name")
	before := out["before"].([]any)
	require.Len(t, before, 1, "the participant's own: jira")
	assert.Equal(t, map[string]any{"name": "jira", "provider": "fakejira", "holder": "participant", "connected": false, "scopes": []any{}, "expired": false, "refresh": false}, before[0])
	link, _ := out["url"].(string)
	require.NotEmpty(t, link)
	assert.NotEmpty(t, out["expiresAt"])

	// the person at the provider, then the provider's redirect to the node
	back, err := e.fake.Consent(link, "alice@jira")
	require.NoError(t, err)
	resp, text := e.callback(t, back)
	require.Equal(t, http.StatusFound, resp.StatusCode, text)
	assert.Equal(t, "https://app.example/back", resp.Header.Get("Location"))

	out, raw = runClientScript(t, nodeBin, dist, clientConnScriptAfter, append(env, "ARBOR_SESSION="+out["session"].(string))...)
	e.bodies = append(e.bodies, raw)
	after := out["after"].([]any)
	require.Len(t, after, 1)
	jira := after[0].(map[string]any)
	assert.Equal(t, true, jira["connected"])
	assert.Equal(t, true, jira["refresh"], "a refresh token is held: the fact, never the token")
	assert.Equal(t, []any{"read:jira-work", "offline_access"}, jira["scopes"])
	assert.NotEmpty(t, jira["expiresAt"])
	assert.NotEmpty(t, jira["obtainedAt"])
	e.assertNoSecrets(t)
}
