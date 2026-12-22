package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

func githubRecipe() catalog.ConnectionRecipe {
	return catalog.ConnectionRecipe{Kind: domain.RecipeOAuth2,
		AuthorizeURL: "https://github.example/login/oauth/authorize", TokenURL: "https://github.example/login/oauth/access_token",
		ClientID: "gh-client", ClientSecret: "secret:github_client", Scopes: []string{"repo"}}
}

// The recipe use cases (docs/2026-11-10-design-connections.md §3): a put validates,
// names the recipe by the path, stamps who and when, and clears the
// shipped mark; a read says whether the recipe is complete; a delete of
// none is not_found.
func TestRecipesPutReadAndDelete(t *testing.T) {
	ctx := domain.WithIdentity(context.Background(), domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee})
	cat := catmem.New()
	clock := memory.NewClock(time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC))
	put := usecase.PutRecipe{Store: cat, Clock: clock}
	get := usecase.GetRecipe{Store: cat}
	list := usecase.ListRecipes{Store: cat}
	del := usecase.DeleteRecipe{Store: cat}

	shipped := githubRecipe()
	shipped.Name, shipped.ClientID, shipped.ClientSecret, shipped.Shipped = "github", "", "", true
	_, err := cat.AddConnectionRecipe(ctx, shipped)
	require.NoError(t, err)
	v, err := get.Do(ctx, "github")
	require.NoError(t, err)
	assert.False(t, v.Complete, "a shipped template lacks its client")
	assert.True(t, v.Shipped)

	r := githubRecipe()
	r.Name = "ignored"
	r.Shipped = true
	got, err := put.Do(ctx, "github", r)
	require.NoError(t, err)
	assert.Equal(t, "github", got.Name, "the path names it")
	assert.False(t, got.Shipped, "an admin's put is the admin's")
	assert.True(t, got.Complete)
	assert.Equal(t, "ops", got.UpdatedBy)
	assert.True(t, got.UpdatedAt.Equal(clock.Now()))

	lit := githubRecipe()
	lit.ClientSecret = "gh-literal-secret"
	_, err = put.Do(ctx, "github", lit)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.NotContains(t, err.Error(), "gh-literal-secret")
	stored, err := cat.GetConnectionRecipe(ctx, "github")
	require.NoError(t, err)
	assert.Equal(t, "secret:github_client", stored.ClientSecret, "a refused put changes nothing")

	_, err = put.Do(ctx, "Bad Name", githubRecipe())
	assert.True(t, domain.HasCode(err, "req.invalid"))

	all, err := list.Do(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1)

	require.NoError(t, del.Do(ctx, "github"))
	err = del.Do(ctx, "github")
	assert.True(t, domain.HasCode(err, domain.CodeRecipeNotFound), "%v", err)
}

// An mcp recipe's registration is the module's (N3): an admin's put that
// keeps the server's URL keeps it; one that moves the URL drops it.
func TestARecipePutKeepsTheRegistrationOfItsURL(t *testing.T) {
	ctx := context.Background()
	cat := catmem.New()
	clock := memory.NewClock(time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC))
	put := usecase.PutRecipe{Store: cat, Clock: clock}
	r := catalog.ConnectionRecipe{Name: "atlassian-mcp", Kind: domain.RecipeMCP, URL: "https://mcp.example/v1/mcp",
		Client: &domain.ConnectionClient{ClientID: "dyn-1"}}
	require.NoError(t, cat.PutConnectionRecipe(ctx, r))

	got, err := put.Do(ctx, "atlassian-mcp", catalog.ConnectionRecipe{Kind: domain.RecipeMCP, URL: "https://mcp.example/v1/mcp", Note: "Jira", Client: &domain.ConnectionClient{ClientID: "forged"}})
	require.NoError(t, err)
	require.NotNil(t, got.Client)
	assert.Equal(t, "dyn-1", got.Client.ClientID, "a put never writes the registration")
	assert.Equal(t, "Jira", got.Note)

	got, err = put.Do(ctx, "atlassian-mcp", catalog.ConnectionRecipe{Kind: domain.RecipeMCP, URL: "https://other.example/mcp"})
	require.NoError(t, err)
	assert.Nil(t, got.Client, "another server: register again")
}
