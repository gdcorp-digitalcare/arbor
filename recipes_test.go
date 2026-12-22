package arbor_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

// The recipe routes (docs/2026-11-10-design-connections.md §3): a node boots with the
// shipped templates; an admin completes one; admin:read reads, admin:write
// writes; a literal client secret is refused and never repeated; no answer
// carries a secret.
func TestTheRecipeRoutes(t *testing.T) {
	n := arbortest.New(t)
	admin, err := n.App.Issuer.MintUserToken(n.Ctx, "ops", domain.AudienceEmployee, []string{domain.ScopeAdminWrite, domain.ScopeAdminRead}, time.Hour)
	require.NoError(t, err)
	reader, err := n.App.Issuer.MintUserToken(n.Ctx, "viewer", domain.AudienceEmployee, []string{domain.ScopeAdminRead}, time.Hour)
	require.NoError(t, err)
	const literal = "gh-LITERAL-secret-91"
	var bodies []string
	call := func(tok, method, path string, body any) (int, map[string]any) {
		t.Helper()
		code, raw := arbortest.HTTP(t, n, method, path, tok, body)
		bodies = append(bodies, string(raw))
		if len(raw) == 0 {
			return code, nil
		}
		return code, arbortest.JSONMap(t, raw)
	}

	code, list := call(reader, http.MethodGet, "/v1/admin/recipes", nil)
	require.Equal(t, http.StatusOK, code)
	var names []string
	for _, r := range list["recipes"].([]any) {
		m := r.(map[string]any)
		names = append(names, m["name"].(string))
		assert.Equal(t, true, m["shipped"], m["name"])
		assert.Equal(t, m["kind"] == domain.RecipeMCP, m["complete"], "%v: only the mcp template is complete", m["name"])
	}
	assert.Equal(t, []string{"atlassian", "atlassian-mcp", "github", "google", "microsoft"}, names)

	code, gh := call(reader, http.MethodGet, "/v1/admin/recipes/github", nil)
	require.Equal(t, http.StatusOK, code)
	gh["client_id"], gh["client_secret"] = "gh-1", literal
	code, rec := call(admin, http.MethodPut, "/v1/admin/recipes/github", gh)
	require.Equal(t, http.StatusBadRequest, code, "%v", rec)
	gh["client_secret"] = "secret:github_client"
	code, _ = call(reader, http.MethodPut, "/v1/admin/recipes/github", gh)
	assert.Equal(t, http.StatusForbidden, code, "admin:read does not write")
	code, rec = call(admin, http.MethodPut, "/v1/admin/recipes/github", gh)
	require.Equal(t, http.StatusOK, code, "%v", rec)
	assert.Equal(t, true, rec["complete"])
	assert.Nil(t, rec["shipped"], "the admin's now")
	assert.Equal(t, "ops", rec["updated_by"])

	code, _ = call(admin, http.MethodDelete, "/v1/admin/recipes/github", nil)
	assert.Equal(t, http.StatusNoContent, code)
	code, rec = call(admin, http.MethodGet, "/v1/admin/recipes/github", nil)
	assert.Equal(t, http.StatusNotFound, code)
	assert.Equal(t, domain.CodeRecipeNotFound, rec["code"])
	for _, b := range bodies {
		assert.False(t, strings.Contains(b, literal), "an answer repeated the literal: %s", b)
	}
}
