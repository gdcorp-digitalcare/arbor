package httpapi_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
)

// The partition claim (docs/2026-10-04-design-access.md §6) at the edge: GET /v1/me
// shows it; a session outside it is refused before the route's own checks.

func (e *env) boundToken(t *testing.T, partition, subject string, aud domain.Audience, scopes ...string) string {
	t.Helper()
	tok, err := e.iss.MintUserToken(ctx, subject, aud, scopes, time.Hour, auth.InPartition(partition))
	require.NoError(t, err)
	return tok
}

func TestGetMeShowsThePartitionClaim(t *testing.T) {
	e := newEnv(t)
	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, bearer(e.boundToken(t, "acme", "pat", "customer", domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "acme", decode(t, rec)["partition"])

	rec = do(t, e.handler(), http.MethodGet, "/v1/me", nil, bearer(e.token(t, "pat", "customer", domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, decode(t, rec), "partition", "no claim, no field")
}

func TestAPartitionClaimRefusesASessionOutsideIt(t *testing.T) {
	e := newEnv(t)
	e.seedSession(t, "s1")
	op := []string{domain.ScopeSessionsRead, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/participants", nil, bearer(e.boundToken(t, "acme", "op", domain.AudienceEmployee, op...)))
	assert.Equal(t, domain.CodeForbidden, decodeErr(t, rec, http.StatusForbidden).Code, "a session in no partition, to an operator bound to acme")
	// without the claim the same operator reaches the (unwired) use case
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/participants", nil, bearer(e.token(t, "op", domain.AudienceEmployee, op...)))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
}

// The partition claim on the operator's reads that name no session and no
// partition (docs/2026-10-04-design-access.md §6, "Where it is asked"): a bound
// token is refused on every one of them, a read or a write, before its
// handler runs, but where the route's use case narrows to the claim (the
// listings, an explicit open, traces by a session); a token without one
// reaches them as before.
func TestAPartitionClaimRefusesTheOperatorWideRoutes(t *testing.T) {
	e := newEnv(t)
	op := []string{domain.ScopeSessionsRead, domain.ScopeSessionsReadAll, domain.ScopeAdminRead, domain.ScopeAdminWrite}
	bound := bearer(e.boundToken(t, "acme", "op", domain.AudienceEmployee, op...))
	free := bearer(e.token(t, "op", domain.AudienceEmployee, op...))
	for _, path := range []string{
		"/v1/admin/traces?trace_id=abc",
		"/v1/admin/traces?agent_id=a1",
		"/v1/admin/metrics",
		"/v1/admin/stats",
		"/v1/admin/apps/app/stats",
		"/v1/admin/apps",
		"/v1/admin/apps/app/releases",
		"/v1/admin/apps/app/settings",
		"/v1/admin/views",
		"/v1/admin/nodes",
		"/v1/admin/config",
		"/v1/admin/identities",
	} {
		rec := do(t, e.handler(), http.MethodGet, path, nil, bound)
		er := decodeErr(t, rec, http.StatusForbidden)
		assert.Equal(t, domain.CodeForbidden, er.Code, path)
		require.NotEmpty(t, er.Details, path)
		assert.Equal(t, domain.CodePartitionClaim, er.Details[0].Code, path)
		rec = do(t, e.handler(), http.MethodGet, path, nil, free)
		assert.NotEqual(t, http.StatusForbidden, rec.Code, "%s without a claim: %s", path, rec.Body.String())
	}
	// a write too
	rec := do(t, e.handler(), http.MethodPut, "/v1/admin/apps/app/settings/environment", map[string]any{}, bound)
	assert.Equal(t, domain.CodeForbidden, decodeErr(t, rec, http.StatusForbidden).Code, "a settings put")
	// traces by a session: the session's claim check, before the telemetry
	e.seedSession(t, "s1")
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/traces?session_id=s1", nil, bound)
	assert.Equal(t, domain.CodeForbidden, decodeErr(t, rec, http.StatusForbidden).Code, "a session in no partition, to an operator bound to acme")
}
