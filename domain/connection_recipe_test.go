package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func oauthRecipe() domain.ConnectionRecipe {
	return domain.ConnectionRecipe{
		Name: "atlassian", Kind: domain.RecipeOAuth2,
		AuthorizeURL: "https://auth.example/authorize", TokenURL: "https://auth.example/token",
		ClientID: "client-1", ClientSecret: "secret:atlassian_client",
	}
}

func recipeFields(t *testing.T, err error) map[string]string {
	t.Helper()
	require.Error(t, err)
	out := map[string]string{}
	for _, d := range domain.As(err).Details {
		out[d.Field] = d.Code
	}
	return out
}

// A recipe (docs/2026-11-10-design-connections.md §3): an oauth2 recipe needs its
// authorize and token URLs and a client id; an mcp recipe its server's
// URL; a client secret is a reference, never a literal.
func TestARecipeIsValidatedByItsKind(t *testing.T) {
	require.NoError(t, oauthRecipe().Validate())
	require.NoError(t, domain.ConnectionRecipe{Name: "atlassian-mcp", Kind: domain.RecipeMCP, URL: "https://mcp.example/v1/mcp"}.Validate())

	bare := domain.ConnectionRecipe{Name: "github", Kind: domain.RecipeOAuth2}
	assert.Equal(t, map[string]string{"authorize_url": "required", "token_url": "required", "client_id": "required"}, recipeFields(t, bare.Validate()))

	lit := oauthRecipe()
	lit.ClientSecret = "hunter2"
	got := recipeFields(t, lit.Validate())
	assert.Equal(t, "reference", got["client_secret"])
	assert.NotContains(t, domain.As(lit.Validate()).Error(), "hunter2", "the refusal never repeats the literal")

	env := oauthRecipe()
	env.ClientSecret = "${GITHUB_CLIENT_SECRET}"
	require.NoError(t, env.Validate(), "an environment reference is a reference")

	for _, r := range []domain.ConnectionRecipe{
		{Name: "Bad Name", Kind: domain.RecipeOAuth2},
		{Name: "x", Kind: "saml"},
		{Name: "x", Kind: domain.RecipeMCP},
		func() domain.ConnectionRecipe { r := oauthRecipe(); r.TokenAuth = "jwt"; return r }(),
		func() domain.ConnectionRecipe { r := oauthRecipe(); r.TokenURL = "not a url"; return r }(),
		func() domain.ConnectionRecipe { r := oauthRecipe(); r.RevokeURL = "ftp://x/revoke"; return r }(),
		func() domain.ConnectionRecipe { r := oauthRecipe(); r.Scopes = []string{"read", "read"}; return r }(),
		func() domain.ConnectionRecipe { r := oauthRecipe(); r.Scopes = []string{"has space"}; return r }(),
	} {
		assert.Error(t, r.Validate(), "%+v", r)
	}
	assert.Equal(t, map[string]string{"name": "format"}, recipeFields(t, domain.ConnectionRecipe{Name: "Bad Name", Kind: domain.RecipeMCP, URL: "https://x"}.Validate()))
}

// The defaults: PKCE on unless the recipe says otherwise; the token
// endpoint's client authentication is basic unless it says post.
func TestARecipesDefaults(t *testing.T) {
	r := oauthRecipe()
	assert.True(t, r.UsesPKCE())
	assert.Equal(t, domain.TokenAuthBasic, r.TokenAuthMethod())
	off := false
	r.PKCE, r.TokenAuth = &off, domain.TokenAuthPost
	assert.False(t, r.UsesPKCE())
	assert.Equal(t, domain.TokenAuthPost, r.TokenAuthMethod())
	assert.True(t, domain.ConnectionRecipe{Kind: domain.RecipeMCP}.UsesPKCE(), "an mcp recipe always uses PKCE")
	assert.True(t, oauthRecipe().Offers("anything"), "a recipe that lists no scopes offers any")
	r.Scopes = []string{"read:jira-work"}
	assert.True(t, r.Offers("read:jira-work"))
	assert.False(t, r.Offers("write:jira-work"))
}

// Complete: a shipped template is a recipe an admin has not finished (no
// client id); an mcp recipe is complete with its URL.
func TestARecipeIsCompleteWithItsClient(t *testing.T) {
	assert.True(t, oauthRecipe().Complete())
	r := oauthRecipe()
	r.ClientID = ""
	assert.False(t, r.Complete())
	assert.True(t, domain.ConnectionRecipe{Kind: domain.RecipeMCP, URL: "https://mcp.example"}.Complete())
}
