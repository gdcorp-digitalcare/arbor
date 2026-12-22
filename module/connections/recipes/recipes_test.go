package recipes_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections/recipes"
)

// The shipped recipes (docs/2026-11-10-design-connections.md §3): github, google,
// microsoft and atlassian as oauth2 templates an admin completes with a
// client id and secret, atlassian-mcp as an mcp recipe complete with its
// URL; each valid once completed, each marked shipped.
func TestTheShippedRecipes(t *testing.T) {
	all := recipes.Shipped()
	var names []string
	for _, r := range all {
		names = append(names, r.Name)
		assert.True(t, r.Shipped, r.Name)
		assert.Empty(t, r.ClientSecret, "%s: a template carries no secret", r.Name)
		switch r.Kind {
		case domain.RecipeOAuth2:
			assert.False(t, r.Complete(), "%s: the admin completes it", r.Name)
			r.ClientID, r.ClientSecret = "client", "secret:"+r.Name+"_client"
			require.NoError(t, r.Validate(), r.Name)
			assert.True(t, r.Complete())
		case domain.RecipeMCP:
			require.NoError(t, r.Validate(), r.Name)
			assert.True(t, r.Complete(), "%s: an mcp recipe needs only its URL", r.Name)
		default:
			t.Errorf("%s: kind %q", r.Name, r.Kind)
		}
	}
	assert.Equal(t, []string{"atlassian", "atlassian-mcp", "github", "google", "microsoft"}, names, "by name")
	// Atlassian's documented endpoint for every client (developer.atlassian.com
	// /cloud/rovo-mcp/guides/getting-started, confirmed 2026-11-10): v2, the
	// streamable HTTP transport; v1/mcp answers its 401 with no
	// protected-resource metadata, which discovery needs
	// (docs/live/connections-atlassian-2026-11-10.md §1).
	assert.Equal(t, "https://mcp.atlassian.com/v2/mcp", all[1].URL)
	a := recipes.Shipped()
	a[0].Scopes[0] = "mutated"
	assert.NotEqual(t, "mutated", recipes.Shipped()[0].Scopes[0], "each call is a fresh copy")
}
