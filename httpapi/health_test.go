package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// /healthz's operator view (F2): the probe stays "ok" for anyone, and an
// operator's credential (admin:read) reads the node's warnings as JSON,
// the development secret under managed identities among them.
func TestHealthzOperatorViewCarriesTheWarnings(t *testing.T) {
	e := newEnv(t)
	w := domain.NodeWarning{Code: domain.WarningDevSecret, Reason: "managed identities run on the development token secret"}
	e.deps.Warnings = []domain.NodeWarning{w}
	h := e.handler()

	rec := do(t, h, http.MethodGet, "/healthz", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ok", strings.TrimSpace(rec.Body.String()), "the probe says nothing more to anyone")
	customer := e.token(t, "c", domain.AudienceCustomer, domain.ScopeSessionsRead)
	assert.Equal(t, "ok", strings.TrimSpace(do(t, h, http.MethodGet, "/healthz", nil, bearer(customer)).Body.String()))
	assert.Equal(t, "ok", strings.TrimSpace(do(t, h, http.MethodGet, "/healthz", nil, bearer("garbage")).Body.String()), "a bad credential is no failure of the probe")

	op := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec = do(t, h, http.MethodGet, "/healthz", nil, bearer(op))
	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Status   string               `json:"status"`
		Warnings []domain.NodeWarning `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	assert.Equal(t, "ok", body.Status)
	assert.Equal(t, []domain.NodeWarning{w}, body.Warnings)

	e.deps.Warnings = nil
	rec = do(t, e.handler(), http.MethodGet, "/healthz", nil, bearer(op))
	assert.JSONEq(t, `{"status":"ok","warnings":[]}`, rec.Body.String())
}

// An identity from an outside issuer never reads the node's warnings,
// whatever scopes its own credential carries: the operator's view of the
// probe is an operator route in all but its mount, and the probe applies no
// authorizer, so nothing else would cap it (docs/2026-11-11-design-identity.md §6).
func TestHealthzOperatorViewRefusesAnOutsideIdentity(t *testing.T) {
	e := newEnv(t)
	e.deps.Warnings = []domain.NodeWarning{{Code: domain.WarningDevSecret, Reason: "managed identities run on the development token secret"}}
	withOutside(e)
	h := e.handler()

	rec := do(t, h, http.MethodGet, "/healthz", nil, bearer(outsideOperatorToken))
	require.Equal(t, http.StatusOK, rec.Code, "the probe still answers")
	assert.Equal(t, "ok", strings.TrimSpace(rec.Body.String()), "an outside identity carrying admin:read reads no warnings")
}

// /healthz's operator view carries the live warnings (Deps.LiveWarnings)
// after the fixed ones, read at each request, by the reflection's rule
// (domain.MergeWarnings); the anonymous probe and an outside identity
// still read none.
func TestHealthzOperatorViewCarriesTheLiveWarnings(t *testing.T) {
	e := newEnv(t)
	fixed := domain.NodeWarning{Code: domain.WarningDevSecret, Reason: "dev"}
	e.deps.Warnings = []domain.NodeWarning{fixed}
	since := e.clock.Now()
	var live []domain.NodeWarning
	e.deps.LiveWarnings = func() []domain.NodeWarning { return live }
	withOutside(e)
	h := e.handler()
	op := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead)
	read := func() []domain.NodeWarning {
		t.Helper()
		rec := do(t, h, http.MethodGet, "/healthz", nil, bearer(op))
		require.Equal(t, http.StatusOK, rec.Code)
		var body struct {
			Warnings []domain.NodeWarning `json:"warnings"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
		return body.Warnings
	}
	assert.Equal(t, []domain.NodeWarning{fixed}, read(), "none live")
	live = []domain.NodeWarning{{Code: domain.WarningIdentityIssuer, Reason: "down", Since: since}}
	got := read()
	require.Len(t, got, 2)
	assert.Equal(t, fixed, got[0])
	assert.Equal(t, domain.WarningIdentityIssuer, got[1].Code)
	assert.True(t, since.Equal(got[1].Since), "its own since")

	assert.Equal(t, "ok", strings.TrimSpace(do(t, h, http.MethodGet, "/healthz", nil).Body.String()), "the anonymous probe")
	assert.Equal(t, "ok", strings.TrimSpace(do(t, h, http.MethodGet, "/healthz", nil, bearer(outsideOperatorToken)).Body.String()), "an outside identity")
	live = nil
	assert.Equal(t, []domain.NodeWarning{fixed}, read(), "gone at the next read")
}
