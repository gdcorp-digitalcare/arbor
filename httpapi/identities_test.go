package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// withUsers wires the managed identity use cases over the env's store and
// the users authenticator ahead of jwt, as a node with --auth users,jwt.
func withUsers(e *env) {
	n := 0
	codes := func() (string, error) { n++; return fmt.Sprintf("code-%d", n), nil }
	ids := memory.NewIDGen("id")
	e.deps.Authentication = auth.Delegation{Next: auth.Chain{Links: []domain.Authenticator{
		auth.Builtin(auth.Users{Tokens: e.iss, Identities: e.dir}), auth.Builtin(auth.JWT{Verifier: e.iss})}}}
	e.deps.Authorizer = auth.DefaultScopes()
	e.deps.ListIdentities = usecase.ListIdentities{Identities: e.dir}
	e.deps.InviteIdentity = usecase.InviteIdentity{Identities: e.dir, Clock: e.clock, IDs: ids, Codes: codes}
	e.deps.RevokeIdentity = usecase.RevokeIdentity{Identities: e.dir, Clock: e.clock}
	e.deps.ReissueIdentity = usecase.ReissueIdentity{Identities: e.dir, Clock: e.clock, Codes: codes}
	e.deps.RedeemInvite = usecase.RedeemInvite{Identities: e.dir, Clock: e.clock, Tokens: e.iss}
	e.deps.WhoAmI = usecase.WhoAmI{Identities: e.dir}
}

func TestManagedIdentityLifecycleOverHTTP(t *testing.T) {
	e := newEnv(t)
	withUsers(e)
	h := e.handler()
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)

	rec := do(t, h, http.MethodPost, "/v1/admin/identities/invites", `{"audience":"customer","attributes":{"groups":"players"},"ttl":"10m"}`,
		bearer(admin), header("X-Forwarded-Proto", "https"), header("X-Forwarded-Host", "arbor.example"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	inv := decode(t, rec)["invite"].(map[string]any)
	assert.Equal(t, map[string]any{
		"code": "code-1", "url": "https://arbor.example/ui/join?code=code-1", "expires_at": t0.Add(10 * time.Minute).Format(time.RFC3339),
		"audience": "customer", "name": "", "attributes": map[string]any{"groups": "players"},
	}, inv)

	rec = do(t, h, http.MethodGet, "/v1/admin/identities", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	list := decode(t, rec)["identities"].([]any)
	require.Len(t, list, 1)
	row := list[0].(map[string]any)
	assert.Equal(t, "u_id1", row["subject"])
	assert.Equal(t, "ops", row["created_by"])
	assert.Equal(t, t0.Format(time.RFC3339), row["invited_at"])
	assert.NotContains(t, row, "redeemed_at")
	assert.NotContains(t, row, "revoked_at")

	// redeem: no auth, a stale credential does not stop it
	rec = do(t, h, http.MethodPost, "/v1/auth/redeem", `{"code":"code-1","name":"Sam"}`, bearer("garbage"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := decode(t, rec)
	tok := body["token"].(string)
	assert.Equal(t, map[string]any{"subject": "u_id1", "name": "Sam", "audience": "customer", "attributes": map[string]any{"groups": "players"}}, body["identity"])
	assert.Equal(t, directory.CodeInviteRedeemed, decodeErr(t, do(t, h, http.MethodPost, "/v1/auth/redeem", `{"code":"code-1"}`), http.StatusConflict).Code)
	assert.Equal(t, directory.CodeInviteNotFound, decodeErr(t, do(t, h, http.MethodPost, "/v1/auth/redeem", `{"code":"nope"}`), http.StatusNotFound).Code)

	// the token works at once: /v1/me with the identity block
	rec = do(t, h, http.MethodGet, "/v1/me", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	me := decode(t, rec)
	assert.Equal(t, "u_id1", me["subject"])
	assert.Equal(t, "customer", me["audience"])
	assert.Equal(t, map[string]any{"name": "Sam", "attributes": map[string]any{"groups": "players"}}, me["identity"])
	rec = do(t, h, http.MethodGet, "/v1/me", nil, bearer(admin))
	assert.NotContains(t, decode(t, rec), "identity", "only a managed identity has the block")

	// revoke: every token of it stops
	rec = do(t, h, http.MethodPost, "/v1/admin/identities/u_id1/revoke", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, t0.Format(time.RFC3339), decode(t, rec)["identity"].(map[string]any)["revoked_at"])
	assert.Equal(t, domain.CodeUnauthenticated, decodeErr(t, do(t, h, http.MethodGet, "/v1/me", nil, bearer(tok)), http.StatusUnauthorized).Code)
	assert.Equal(t, directory.CodeIdentityRevoked, decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/identities/u_id1/revoke", nil, bearer(admin)), http.StatusConflict).Code)
	assert.Equal(t, directory.CodeIdentityNotFound, decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/identities/u_nobody/revoke", nil, bearer(admin)), http.StatusNotFound).Code)

	// reissue: a fresh invite for the same subject; its token works, the old one stays dead
	rec = do(t, h, http.MethodPost, "/v1/admin/identities/u_id1/reissue", `{"ttl":"1h"}`, bearer(admin))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	inv = decode(t, rec)["invite"].(map[string]any)
	assert.Equal(t, "Sam", inv["name"])
	assert.Equal(t, "http://example.com/ui/join?code=code-2", inv["url"])
	rec = do(t, h, http.MethodPost, "/v1/auth/redeem", `{"code":"code-2"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	fresh := decode(t, rec)["token"].(string)
	require.Equal(t, http.StatusOK, do(t, h, http.MethodGet, "/v1/me", nil, bearer(fresh)).Code)
	decodeErr(t, do(t, h, http.MethodGet, "/v1/me", nil, bearer(tok)), http.StatusUnauthorized)
}

func TestIdentityRoutesNeedTheirScopes(t *testing.T) {
	e := newEnv(t)
	withUsers(e)
	h := e.handler()
	reader := e.token(t, "viewer", domain.AudienceEmployee) // admin:read by audience
	customer := e.token(t, "c", domain.AudienceCustomer)

	require.Equal(t, http.StatusOK, do(t, h, http.MethodGet, "/v1/admin/identities", nil, bearer(reader)).Code)
	decodeErr(t, do(t, h, http.MethodGet, "/v1/admin/identities", nil, bearer(customer)), http.StatusForbidden)
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/identities/invites", `{"audience":"customer"}`, bearer(reader)), http.StatusForbidden)
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/identities/u_x/revoke", nil, bearer(reader)), http.StatusForbidden)
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/identities/u_x/reissue", nil, bearer(reader)), http.StatusForbidden)

	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	env := decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/identities/invites", `{"audience":"customer","ttl":"soon"}`, bearer(admin)), http.StatusBadRequest)
	assert.Equal(t, "ttl", env.Details[0].Field)
	env = decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/identities/invites", `{"audience":"anonymous"}`, bearer(admin)), http.StatusBadRequest)
	assert.Equal(t, "audience", env.Details[0].Field)
}

func TestIdentityRoutesWithoutUsersAreUnavailable(t *testing.T) {
	e := newEnv(t)
	h := e.handler()
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite, domain.ScopeSessionsRead)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/v1/admin/identities", ""},
		{http.MethodPost, "/v1/admin/identities/invites", `{"audience":"customer"}`},
		{http.MethodPost, "/v1/admin/identities/u_x/revoke", ""},
		{http.MethodPost, "/v1/admin/identities/u_x/reissue", ""},
		{http.MethodPost, "/v1/auth/redeem", `{"code":"x"}`},
	} {
		var body any
		if c.body != "" {
			body = c.body
		}
		env := decodeErr(t, do(t, h, c.method, c.path, body, bearer(admin)), http.StatusServiceUnavailable)
		assert.Equal(t, directory.CodeUsersUnavailable, env.Code, c.path)
	}
	rec := do(t, h, http.MethodGet, "/v1/me", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, decode(t, rec), "identity")
}

type capsFn func(context.Context) domain.Capabilities

func (f capsFn) Do(ctx context.Context) domain.Capabilities { return f(ctx) }

func TestCapabilitiesArePublic(t *testing.T) {
	e := newEnv(t)
	e.deps.Capabilities = capsFn(func(context.Context) domain.Capabilities {
		return domain.Capabilities{
			Features: []domain.Capability{{Name: "users", Scope: domain.ScopeAdminRead}, {Name: "seed", Scope: domain.ScopeBundlesPublish}, {Name: "participants", Scope: domain.ScopeSessionsRead}},
			Auth:     domain.AuthCapabilities{Chain: []string{"users", "jwt", "local"}, Tiers: []string{"local", "none"}, Audiences: []domain.Audience{"dm", "employee", "player"}},
			Modules: []domain.ModuleInfo{{Name: "counter", Actions: []domain.ModuleActionInfo{{Name: "counter.read", Description: "read it"}},
				Views: []domain.ModuleView{{Name: "counts", Kind: domain.ModuleViewList, Route: "/items"}}}},
		}
	})
	e.deps.AnonymousScopes = []string{} // nothing at all: the route needs no scope
	h := e.handler()
	want := map[string]any{
		"capabilities": map[string]any{
			"users":        map[string]any{"scope": "admin:read", "enabled": true},
			"seed":         map[string]any{"scope": "bundles:publish", "enabled": true},
			"participants": map[string]any{"scope": "sessions:read", "enabled": true},
		},
		"auth": map[string]any{"chain": []any{"users", "jwt", "local"}, "tiers": []any{"local", "none"}, "audiences": []any{"dm", "employee", "player"}},
		"modules": []any{map[string]any{"name": "counter", "actions": []any{map[string]any{"name": "counter.read", "description": "read it"}},
			"views": []any{map[string]any{"name": "counts", "kind": "list", "route": "/items"}}}},
	}
	for name, opts := range map[string][]reqOpt{
		"anonymous":   nil,
		"a bad token": {bearer("garbage")},
		"a good one":  {bearer(e.token(t, "alice", domain.AudienceCustomer))},
	} {
		rec := do(t, h, http.MethodGet, "/v1/capabilities", nil, opts...)
		require.Equal(t, http.StatusOK, rec.Code, name+": "+rec.Body.String())
		assert.Equal(t, want, decode(t, rec), name)
	}

	e.deps.Capabilities = nil
	rec := do(t, e.handler(), http.MethodGet, "/v1/capabilities", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, map[string]any{"capabilities": map[string]any{}, "auth": map[string]any{"chain": []any{}, "tiers": []any{}, "audiences": []any{}}, "modules": []any{}}, decode(t, rec))
}

// identities:write (F2): a service that mints invites needs no
// admin:write; it invites, revokes and reissues the identities it could
// hold itself, and nothing wider.
func TestIdentitiesWriteMintsInvitesWithoutAdminWrite(t *testing.T) {
	e := newEnv(t)
	withUsers(e)
	table := auth.DefaultScopes()
	inv := e.deps.InviteIdentity.(usecase.InviteIdentity)
	inv.Audiences = table
	e.deps.InviteIdentity = inv
	h := e.handler()
	minter := e.token(t, "svc-signup", "signup", domain.ScopeIdentitiesWrite)

	rec := do(t, h, http.MethodPost, "/v1/admin/identities/invites", `{"audience":"customer"}`, bearer(minter))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	env := decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/identities/invites", `{"audience":"employee"}`, bearer(minter)), http.StatusForbidden)
	assert.Equal(t, domain.CodeForbidden, env.Code)
	assert.Contains(t, env.Reason, domain.ScopeSessionsReadAll)
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/identities/invites", `{"audience":"customer","attributes":{"scopes":"admin:read"}}`, bearer(minter)), http.StatusForbidden)
	// it lists nothing: the listing stays admin:read's
	decodeErr(t, do(t, h, http.MethodGet, "/v1/admin/identities", nil, bearer(minter)), http.StatusForbidden)
}
