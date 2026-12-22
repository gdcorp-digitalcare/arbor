package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// GET /v1/me shows the caller's own attributes as lists, the values an app's
// roles admit on (docs/2026-11-11-design-identity.md §5, §8): a managed identity has
// them beside its row's stored strings (identity.attributes, unchanged), and
// a caller with no row has them alone, {} when it carries none.
func TestGetMeShowsAttributesAsLists(t *testing.T) {
	e := newEnv(t)
	withUsers(e)
	h := e.handler()
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)

	rec := do(t, h, http.MethodPost, "/v1/admin/identities/invites", `{"audience":"customer","attributes":{"groups":"rpg-dm, players","tier":"gold"}}`, bearer(admin))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	code := decode(t, rec)["invite"].(map[string]any)["code"].(string)
	rec = do(t, h, http.MethodPost, "/v1/auth/redeem", `{"code":"`+code+`","name":"Dana"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	tok := decode(t, rec)["token"].(string)

	rec = do(t, h, http.MethodGet, "/v1/me", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	me := decode(t, rec)
	assert.Equal(t, map[string]any{"groups": []any{"rpg-dm", "players"}, "tier": []any{"gold"}}, me["attributes"], "the values roles admit on")
	assert.Equal(t, map[string]any{"name": "Dana", "attributes": map[string]any{"groups": "rpg-dm, players", "tier": "gold"}}, me["identity"],
		"the row's stored strings, unchanged")

	rec = do(t, h, http.MethodGet, "/v1/me", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	me = decode(t, rec)
	assert.Equal(t, map[string]any{}, me["attributes"], "always present, {} for none")
	assert.NotContains(t, me, "identity", "no row, no identity block")
}
