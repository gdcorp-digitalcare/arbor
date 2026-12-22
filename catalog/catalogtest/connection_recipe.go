package catalogtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// jiraRecipe is a recipe with every field set.
func jiraRecipe() catalog.ConnectionRecipe {
	off := false
	return catalog.ConnectionRecipe{
		Name: "atlassian", Kind: domain.RecipeOAuth2,
		AuthorizeURL: "https://auth.example/authorize", TokenURL: "https://auth.example/oauth/token", RevokeURL: "https://auth.example/oauth/revoke",
		ClientID: "client-1", ClientSecret: "secret:atlassian_client", Scopes: []string{"read:jira-work", "offline_access"},
		PKCE: &off, TokenAuth: domain.TokenAuthPost, AuthorizeParams: map[string]string{"audience": "api.atlassian.com"},
		URL: "https://mcp.example/v1/mcp", Client: &domain.ConnectionClient{ClientID: "dyn-1", Issuer: "https://auth.example", RegisteredAt: T0},
		Shipped: true, Note: "the team's Jira", UpdatedAt: T0, UpdatedBy: "ops@example",
	}
}

func normRecipe(r catalog.ConnectionRecipe) catalog.ConnectionRecipe {
	r.UpdatedAt = r.UpdatedAt.UTC()
	if r.Client != nil {
		c := *r.Client
		c.RegisteredAt = c.RegisteredAt.UTC()
		r.Client = &c
	}
	return r
}

// testRecipes: none is not_found.connection_recipe and an empty list; a
// put is read back field for field; a second put replaces it; the
// caller's maps and lists are theirs, and a reader's are the reader's.
func testRecipes(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	_, err := s.GetConnectionRecipe(ctx, "atlassian")
	assert.True(t, domain.HasCode(err, domain.CodeRecipeNotFound), "%v", err)
	all, err := s.ListConnectionRecipes(ctx)
	require.NoError(t, err)
	assert.NotNil(t, all)
	assert.Empty(t, all)

	r := jiraRecipe()
	require.NoError(t, s.PutConnectionRecipe(ctx, r))
	r.Scopes[0] = "changed"
	r.AuthorizeParams["audience"] = "changed"
	got, err := s.GetConnectionRecipe(ctx, "atlassian")
	require.NoError(t, err)
	assert.Equal(t, jiraRecipe(), normRecipe(got), "stored as given, every field")
	got.Scopes[0] = "mutated"
	again, err := s.GetConnectionRecipe(ctx, "atlassian")
	require.NoError(t, err)
	assert.Equal(t, jiraRecipe(), normRecipe(again), "a reader's copy is the reader's")

	bare := catalog.ConnectionRecipe{Name: "atlassian", Kind: domain.RecipeMCP, URL: "https://mcp.example", UpdatedAt: T0.Add(time.Minute)}
	require.NoError(t, s.PutConnectionRecipe(ctx, bare))
	got, err = s.GetConnectionRecipe(ctx, "atlassian")
	require.NoError(t, err)
	assert.Equal(t, bare, normRecipe(got), "a put replaces the record")
}

// testAddRecipe: an add stores a recipe the name has none of and leaves one
// that is there as it is.
func testAddRecipe(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	shipped := catalog.ConnectionRecipe{Name: "github", Kind: domain.RecipeOAuth2, AuthorizeURL: "https://github.example/authorize", Shipped: true}
	added, err := s.AddConnectionRecipe(ctx, shipped)
	require.NoError(t, err)
	assert.True(t, added)
	mine := shipped
	mine.ClientID, mine.Shipped = "mine", false
	require.NoError(t, s.PutConnectionRecipe(ctx, mine))
	added, err = s.AddConnectionRecipe(ctx, shipped)
	require.NoError(t, err)
	assert.False(t, added, "the name has one")
	got, err := s.GetConnectionRecipe(ctx, "github")
	require.NoError(t, err)
	assert.Equal(t, "mine", got.ClientID, "an add never replaces")
}

// testListRecipes: every recipe, ordered by name.
func testListRecipes(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	for _, name := range []string{"microsoft", "atlassian", "github"} {
		r := jiraRecipe()
		r.Name = name
		require.NoError(t, s.PutConnectionRecipe(ctx, r))
	}
	all, err := s.ListConnectionRecipes(ctx)
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, []string{"atlassian", "github", "microsoft"}, []string{all[0].Name, all[1].Name, all[2].Name})
	want := jiraRecipe()
	want.Name = "microsoft"
	assert.Equal(t, want, normRecipe(all[2]), "listed whole")
}

// testDeleteRecipe: a delete removes the one named and says so; a name not
// there is false, not an error.
func testDeleteRecipe(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutConnectionRecipe(ctx, jiraRecipe()))
	other := jiraRecipe()
	other.Name = "github"
	require.NoError(t, s.PutConnectionRecipe(ctx, other))
	deleted, err := s.DeleteConnectionRecipe(ctx, "atlassian")
	require.NoError(t, err)
	assert.True(t, deleted)
	deleted, err = s.DeleteConnectionRecipe(ctx, "atlassian")
	require.NoError(t, err)
	assert.False(t, deleted, "already gone")
	_, err = s.GetConnectionRecipe(ctx, "atlassian")
	assert.True(t, domain.HasCode(err, domain.CodeRecipeNotFound), "%v", err)
	all, err := s.ListConnectionRecipes(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "github", all[0].Name)
}
