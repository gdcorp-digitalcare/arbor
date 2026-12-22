package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// GET /v1/me shows the caller's display name at its top level when the
// identity has one (the console's ask I3): a development token minted with
// a name carries it, a managed identity's is its row's (beside the
// unchanged identity.name), and a caller with none has no name key.
func TestGetMeShowsTheName(t *testing.T) {
	e := newEnv(t)
	withDevTokens(e, true)
	h := e.handler()
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)

	rec := do(t, h, http.MethodPost, "/v1/dev/tokens", `{"audience":"customer","name":"Sam Helper"}`, bearer(admin))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	tok := decode(t, rec)["token"].(string)
	me := decode(t, do(t, h, http.MethodGet, "/v1/me", nil, bearer(tok)))
	assert.Equal(t, "Sam Helper", me["name"])
	assert.Equal(t, "dev-sam-helper", me["subject"])

	rec = do(t, h, http.MethodPost, "/v1/dev/tokens", `{"subject":"pat","audience":"customer"}`, bearer(admin))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	me = decode(t, do(t, h, http.MethodGet, "/v1/me", nil, bearer(decode(t, rec)["token"].(string))))
	assert.NotContains(t, me, "name", "no name, no key")
	assert.NotContains(t, decode(t, do(t, h, http.MethodGet, "/v1/me", nil, bearer(admin))), "name")

	// a managed identity: its row's name, at the top as in its block
	e = newEnv(t)
	withUsers(e)
	h = e.handler()
	admin = e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	rec = do(t, h, http.MethodPost, "/v1/admin/identities/invites", `{"audience":"customer"}`, bearer(admin))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	code := decode(t, rec)["invite"].(map[string]any)["code"].(string)
	rec = do(t, h, http.MethodPost, "/v1/auth/redeem", `{"code":"`+code+`","name":"Dana"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	me = decode(t, do(t, h, http.MethodGet, "/v1/me", nil, bearer(decode(t, rec)["token"].(string))))
	assert.Equal(t, "Dana", me["name"])
	assert.Equal(t, "Dana", me["identity"].(map[string]any)["name"], "the row's block unchanged")
}
