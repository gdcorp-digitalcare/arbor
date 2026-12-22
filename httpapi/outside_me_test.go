package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
)

// GET /v1/me for an outside identity (docs/2026-11-11-design-identity.md §8) shows
// the issuer's URL and the apps its token names beside its name and
// attributes; the node's own callers carry neither key.
func TestGetMeShowsAnOutsideIdentitysIssuerAndApps(t *testing.T) {
	e := newEnv(t)
	withOutside(e)
	e.deps.Authorizer = auth.DefaultScopes()
	h := e.handler()
	rec := do(t, h, http.MethodGet, "/v1/me", nil, bearer(outsideToken))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	me := decode(t, rec)
	assert.Equal(t, outsideSubject, me["subject"])
	assert.Equal(t, outsideIssuer, me["issuer"])
	assert.Equal(t, []any{"demo"}, me["apps"])
	assert.Equal(t, "Pat Example", me["name"])

	own := decode(t, do(t, h, http.MethodGet, "/v1/me", nil, bearer(e.token(t, "ops", domain.AudienceEmployee))))
	assert.NotContains(t, own, "issuer")
	assert.NotContains(t, own, "apps")
}

// capabilities.auth carries the outside issuer's URL and its sign-in page
// when the node trusts one (docs/2026-11-11-design-identity.md §8, the console's ask
// I1), and neither key otherwise.
func TestCapabilitiesCarryTheIssuerAndItsSignInPage(t *testing.T) {
	e := newEnv(t)
	e.deps.Capabilities = capsFn(func(context.Context) domain.Capabilities {
		return domain.Capabilities{Auth: domain.AuthCapabilities{Chain: []string{"oidc", "jwt"}, Tiers: []string{"enterprise"},
			Issuer: outsideIssuer, SignIn: "https://id.example.test/t/1/login"}}
	})
	rec := do(t, e.handler(), http.MethodGet, "/v1/capabilities", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, map[string]any{"chain": []any{"oidc", "jwt"}, "tiers": []any{"enterprise"}, "audiences": []any{},
		"issuer": outsideIssuer, "sign_in": map[string]any{"url": "https://id.example.test/t/1/login"}}, decode(t, rec)["auth"])

	e.deps.Capabilities = capsFn(func(context.Context) domain.Capabilities {
		return domain.Capabilities{Auth: domain.AuthCapabilities{Chain: []string{"oidc", "jwt"}, Tiers: []string{"enterprise"}, Issuer: outsideIssuer}}
	})
	auth := decode(t, do(t, e.handler(), http.MethodGet, "/v1/capabilities", nil))["auth"].(map[string]any)
	assert.Equal(t, outsideIssuer, auth["issuer"])
	assert.NotContains(t, auth, "sign_in", "no sign_in: this deployment offers no sign-in page")
}
