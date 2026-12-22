package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

const keyedAppTS = `import { actor, bundle } from '@arbor/sdk';
const front = actor('front', { state: {} }).receive(() => {});
const ticket = actor('ticket', { state: {} }).instance('key').receive(() => {});
export default bundle({ app: 'keyed', roots: [front, ticket], session: { exposed: [front, ticket] } });
`

// `arbor session root open`: the instance of a key-keyed root, its actor id
// alone on stdout; the same key, the same actor; no key, a minted one; the
// route's body under --json. The ingress is read from the session.
func TestSessionRootOpenOnANode(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(keyedAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}})
	pat := n.Identity("pat", domain.AudienceEmployee)
	sid := n.OpenAs(pat, app, nil).Session.ID
	cfg := &cliConfig{Server: n.URL(), Token: pat.Token}

	out, errOut, err := runSession(t, cfg, "root", "open", "--session", sid, "--app", app, "--root", "ticket", "--key", "t-1")
	require.NoError(t, err, errOut)
	id := strings.TrimSpace(out)
	require.NotEmpty(t, id)
	out, _, err = runSession(t, cfg, "root", "open", "--session", sid, "--app", app, "--root", "ticket", "--key", "t-1", "--json")
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got), out)
	assert.Equal(t, id, got["agent_id"])
	assert.Equal(t, false, got["created"])
	out, _, err = runSession(t, cfg, "root", "open", "--session", sid, "--app", app, "--root", "ticket")
	require.NoError(t, err)
	assert.NotEqual(t, id, strings.TrimSpace(out), "a minted key opens another")

	_, _, err = runSession(t, cfg, "root", "open", "--session", sid, "--app", app, "--root", "front")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}
