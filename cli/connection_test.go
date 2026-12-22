package cli

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// connections list prints, beside connected and the expiry, whether a
// refresh token is held (the status's refresh), never a token.
func TestConnectionListPrintsRefresh(t *testing.T) {
	const body = `{"app":"desk","holder":"participant","connections":[
	  {"name":"jira","provider":"atlassian-mcp","holder":"participant","connected":true,"scopes":["read:jira:agent-interface"],
	   "obtained_at":"2026-11-10T08:00:00Z","expires_at":"2026-11-10T16:00:00Z","expired":false,"refresh":true},
	  {"name":"wiki","provider":"confluence","holder":"participant","connected":true,"scopes":[],
	   "obtained_at":"2026-11-10T08:00:00Z","expires_at":"2026-11-10T09:00:00Z","expired":false,"refresh":false},
	  {"name":"repo","provider":"github","holder":"participant","connected":false,"scopes":[],"expired":false,"refresh":false}]}`
	cfg, got := viewServer(t, body)
	cmd := newConnectionCmd(cfg)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"list", "--app", "desk"})
	require.NoError(t, cmd.ExecuteContext(context.Background()))
	assert.Equal(t, []string{"GET /v1/apps/desk/connections"}, *got)
	assert.Equal(t, `jira  atlassian-mcp  connected  scopes [read:jira:agent-interface]  expires 2026-11-10T16:00:00Z  refresh token held
wiki  confluence  connected  expires 2026-11-10T09:00:00Z  no refresh token (authorize again after it expires)
repo  github  not connected (arbor connection authorize repo)
`, out.String())

	cmd = newConnectionCmd(cfg)
	out.Reset()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"list", "--app", "desk", "--json"})
	require.NoError(t, cmd.ExecuteContext(context.Background()))
	assert.JSONEq(t, body, out.String(), "the route's body, refresh included")
}
