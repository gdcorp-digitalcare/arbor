package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `arbor admin recipe set` completes a shipped template: it reads the
// recipe, changes the fields its flags give and puts it back, read-only
// fields dropped.
func TestRecipeSetCompletesTheTemplate(t *testing.T) {
	srv, calls := providerServer(t, `{"name":"github","kind":"oauth2","authorize_url":"https://github.com/login/oauth/authorize",
		"token_url":"https://github.com/login/oauth/access_token","token_auth":"post","scopes":["repo"],"shipped":true,"complete":false,
		"updated_at":"2026-11-10T09:00:00Z","authorize_params":{"x":"1"}}`)
	require.NoError(t, runAdmin(t, srv, "recipe", "set", "github", "--client-id", "gh-1", "--client-secret", "secret:github_client",
		"--scope", "repo", "--scope", "read:user", "--param", "x=", "--param", "allow_signup=false", "--pkce=false"))
	require.Len(t, *calls, 2)
	assert.Equal(t, providerCall{Method: "GET", Path: "/v1/admin/recipes/github"}, (*calls)[0])
	assert.Equal(t, providerCall{Method: "PUT", Path: "/v1/admin/recipes/github", Body: map[string]any{
		"kind": "oauth2", "authorize_url": "https://github.com/login/oauth/authorize", "token_url": "https://github.com/login/oauth/access_token",
		"token_auth": "post", "scopes": []any{"repo", "read:user"}, "client_id": "gh-1", "client_secret": "secret:github_client",
		"authorize_params": map[string]any{"allow_signup": "false"}, "pkce": false,
	}}, (*calls)[1])
}

// A new recipe is the flags' fields; a literal client secret is refused
// before anything is sent.
func TestRecipeSetNewAndRefusesALiteral(t *testing.T) {
	srv, calls := providerServer(t, "")
	require.NoError(t, runAdmin(t, srv, "recipe", "set", "jira-mcp", "--kind", "mcp", "--url", "https://mcp.example/v1/mcp", "--note", "Jira"))
	require.Len(t, *calls, 2)
	assert.Equal(t, providerCall{Method: "PUT", Path: "/v1/admin/recipes/jira-mcp", Body: map[string]any{
		"kind": "mcp", "url": "https://mcp.example/v1/mcp", "note": "Jira"}}, (*calls)[1])

	err := runAdmin(t, srv, "recipe", "set", "github", "--client-secret", "s3cr3t-literal")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "s3cr3t-literal")
	assert.Len(t, *calls, 2, "nothing sent")
}

func TestRecipeListGetRm(t *testing.T) {
	srv, calls := providerServer(t, `{"recipes":[]}`)
	require.NoError(t, runAdmin(t, srv, "recipe", "list"))
	require.NoError(t, runAdmin(t, srv, "recipe", "get", "github"))
	out, err := runAdminIn(t, srv.URL, "", "recipe", "rm", "github", "--yes", "--json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"github","deleted":true}`, out)
	require.Len(t, *calls, 3)
	assert.Equal(t, "/v1/admin/recipes", (*calls)[0].Path)
	assert.Equal(t, "/v1/admin/recipes/github", (*calls)[1].Path)
	assert.Equal(t, providerCall{Method: "DELETE", Path: "/v1/admin/recipes/github"}, (*calls)[2])
}

// `arbor admin recipe register` asks the node to discover and register an
// mcp recipe, or to keep a client registered by hand.
func TestRecipeRegister(t *testing.T) {
	srv, calls := providerServer(t, `{"name":"jira-mcp","kind":"mcp","url":"https://mcp.example/v1/mcp","client":{"client_id":"c-1"},"complete":true}`)
	require.NoError(t, runAdmin(t, srv, "recipe", "register", "jira-mcp"))
	require.NoError(t, runAdmin(t, srv, "recipe", "register", "jira-mcp", "--client-id", "by-hand"))
	require.Len(t, *calls, 2)
	assert.Equal(t, providerCall{Method: "POST", Path: "/v1/admin/recipes/jira-mcp/register", Body: map[string]any{}}, (*calls)[0])
	assert.Equal(t, providerCall{Method: "POST", Path: "/v1/admin/recipes/jira-mcp/register", Body: map[string]any{"client_id": "by-hand"}}, (*calls)[1])
}
