package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

func connReqManifest(t *testing.T) domain.Manifest {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"app": "support", "roots": []string{"front"},
		"session": map[string]any{"exposed": []string{"front"}},
		"agents":  map[string]any{"front": map[string]any{"modules": map[string]any{}}},
		"uses": map[string]any{"connections": map[string]any{
			"jira":   map[string]any{"provider": "atlassian", "scopes": []string{"read:jira-work", "write:jira-work"}},
			"github": map[string]any{"provider": "github", "as": "app"},
			"wiki":   map[string]any{"provider": "confluence"},
		}},
	})
	require.NoError(t, err)
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err)
	return m
}

// The requirements of a bundle's connections (docs/2026-11-10-design-connections.md
// §2): listed by name with their provider, scopes and holders; checked
// against the environment's recipes, a recipe absent or not completed
// blocks, a scope the recipe does not list warns.
func TestConnectionRequirements(t *testing.T) {
	m := connReqManifest(t)
	reqs := catalog.RequirementsOf(nil, m, domain.AppSettings{App: "support"}, nil, nil)
	require.Len(t, reqs.Connections, 3)
	assert.Equal(t, catalog.ConnectionRequirement{Name: "github", Provider: "github", Scopes: []string{}, As: []domain.ConnectionHolder{domain.HolderApp}}, reqs.Connections[0])
	assert.Equal(t, "jira", reqs.Connections[1].Name)
	assert.Equal(t, []domain.ConnectionHolder{domain.HolderParticipant}, reqs.Connections[1].As)

	recipes := []catalog.ConnectionRecipe{
		{Name: "atlassian", Kind: domain.RecipeOAuth2, AuthorizeURL: "https://a/authorize", TokenURL: "https://a/token", ClientID: "c", Scopes: []string{"read:jira-work"}},
		{Name: "github", Kind: domain.RecipeOAuth2, AuthorizeURL: "https://g/authorize", TokenURL: "https://g/token", Shipped: true},
	}
	blocking, warnings := catalog.CheckConnections(m, recipes)
	assert.Equal(t, map[string]string{"connections.wiki.provider": "absent", "connections.github.provider": "incomplete"}, detailFields(blocking))
	assert.Equal(t, map[string]string{"connections.jira.scopes": "not_offered", "connections.github.scopes": "none", "connections.wiki.scopes": "none"}, detailFields(warnings))

	filled := catalog.WithRecipes(reqs.Connections, recipes)
	assert.Equal(t, catalog.RecipeIncomplete, filled[0].Recipe)
	assert.Equal(t, catalog.RecipePresent, filled[1].Recipe)
	assert.Equal(t, []string{"write:jira-work"}, filled[1].NotOffered)
	assert.Equal(t, catalog.RecipeAbsent, filled[2].Recipe)

	none := catalog.RequirementsOf(nil, domain.Manifest{App: "x"}, domain.AppSettings{}, nil, nil)
	assert.NotNil(t, none.Connections)
	assert.Empty(t, none.Connections)
	b, w := catalog.CheckConnections(domain.Manifest{App: "x"}, nil)
	assert.Empty(t, b)
	assert.Empty(t, w)
}

// A connection that declares no scopes gets the provider's whole default
// set (the Atlassian live test: twenty, write among them): the check warns
// (connections.<name>.scopes "none"), never blocks, and says what to do;
// declared, the warning is gone.
func TestAConnectionWithoutScopesWarns(t *testing.T) {
	manifest := func(scopes []string) domain.Manifest {
		decl := map[string]any{"provider": "atlassian-mcp"}
		if scopes != nil {
			decl["scopes"] = scopes
		}
		raw, err := json.Marshal(map[string]any{
			"app": "desk", "roots": []string{"front"},
			"session": map[string]any{"exposed": []string{"front"}},
			"agents":  map[string]any{"front": map[string]any{"modules": map[string]any{}}},
			"uses":    map[string]any{"connections": map[string]any{"jira": decl}},
		})
		require.NoError(t, err)
		m, err := domain.ParseManifest(raw)
		require.NoError(t, err)
		return m
	}
	recipes := []catalog.ConnectionRecipe{{Name: "atlassian-mcp", Kind: domain.RecipeMCP, URL: "https://mcp.example/v2/mcp"}}

	blocking, warnings := catalog.CheckConnections(manifest(nil), recipes)
	assert.Empty(t, blocking, "a warning, never a block")
	require.Len(t, warnings, 1)
	assert.Equal(t, "connections.jira.scopes", warnings[0].Field)
	assert.Equal(t, "none", warnings[0].Code)
	assert.Contains(t, warnings[0].Message, "the provider's defaults apply; declare what the app needs")

	blocking, warnings = catalog.CheckConnections(manifest([]string{"read:jira:agent-interface", "search:jira:agent-interface"}), recipes)
	assert.Empty(t, blocking)
	assert.Empty(t, warnings, "declared: no warning")
}
