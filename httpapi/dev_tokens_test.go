package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// withDevTokens wires the development token mint over the env's issuer; dev
// says whether the node is a --dev one (Deps.Dev and the use case's Dev).
func withDevTokens(e *env, dev bool) {
	e.deps.Dev = dev
	e.deps.MintDevToken = usecase.MintDevToken{Dev: dev, Tokens: e.iss}
}

// POST /v1/dev/tokens (field report 2026-10-28 finding 10): on a --dev
// node an operator holding admin:write mints a participant's token, which
// works at once as that participant (GET /v1/me) and holds the three
// session scopes and nothing more.
func TestDevTokenMintsAParticipantOnADevNode(t *testing.T) {
	e := newEnv(t)
	withDevTokens(e, true)
	h := e.handler()
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)

	rec := do(t, h, http.MethodPost, "/v1/dev/tokens", `{"subject":"pat","audience":"customer"}`, bearer(admin))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	body := decode(t, rec)
	assert.Equal(t, "pat", body["subject"])
	assert.Equal(t, "customer", body["audience"])
	tok, _ := body["token"].(string)
	require.NotEmpty(t, tok)
	assert.Len(t, body, 3, "{token, subject, audience}")

	me := decode(t, do(t, h, http.MethodGet, "/v1/me", nil, bearer(tok)))
	assert.Equal(t, "pat", me["subject"])
	assert.Equal(t, "customer", me["audience"])
	assert.ElementsMatch(t, []any{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}, me["scopes"])

	// no subject: one made of the name
	rec = do(t, h, http.MethodPost, "/v1/dev/tokens", `{"audience":"employee","name":"Sam Helper"}`, bearer(admin))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "dev-sam-helper", decode(t, rec)["subject"])

	// a bad subject, a reserved audience
	env := decodeErr(t, do(t, h, http.MethodPost, "/v1/dev/tokens", `{"subject":"session:s1","audience":"customer"}`, bearer(admin)), http.StatusBadRequest)
	assert.Equal(t, "subject", env.Details[0].Field)
	env = decodeErr(t, do(t, h, http.MethodPost, "/v1/dev/tokens", `{"subject":"pat","audience":"service"}`, bearer(admin)), http.StatusBadRequest)
	assert.Equal(t, "audience", env.Details[0].Field)
	assert.Equal(t, domain.CodeInvalidParams, env.Code)

	// operators with admin:write alone: a participant, an admin:read operator
	customer := e.token(t, "c", domain.AudienceCustomer, domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite)
	assert.Equal(t, domain.CodeForbidden, decodeErr(t, do(t, h, http.MethodPost, "/v1/dev/tokens", `{"subject":"x","audience":"customer"}`, bearer(customer)), http.StatusForbidden).Code)
	reader := e.token(t, "viewer", domain.AudienceEmployee, domain.ScopeAdminRead)
	assert.Equal(t, domain.CodeForbidden, decodeErr(t, do(t, h, http.MethodPost, "/v1/dev/tokens", `{"subject":"x","audience":"customer"}`, bearer(reader)), http.StatusForbidden).Code)
}

// Off a --dev node the route is refused auth.forbidden (the fork route's
// pattern: the use case's refusal), and a node built without it answers 503.
func TestDevTokenIsRefusedOffADevNode(t *testing.T) {
	e := newEnv(t)
	withDevTokens(e, false)
	h := e.handler()
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	env := decodeErr(t, do(t, h, http.MethodPost, "/v1/dev/tokens", `{"subject":"pat","audience":"customer"}`, bearer(admin)), http.StatusForbidden)
	assert.Equal(t, domain.CodeForbidden, env.Code)
	assert.Contains(t, env.Reason, "--dev")

	e = newEnv(t)
	h = e.handler()
	admin = e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	env = decodeErr(t, do(t, h, http.MethodPost, "/v1/dev/tokens", `{"subject":"pat","audience":"customer"}`, bearer(admin)), http.StatusServiceUnavailable)
	assert.Equal(t, "unavailable.dev_tokens", env.Code)
}

// GET /v1/me says what the node is: dev: true on a --dev node, users: true
// where the identities plane runs, each absent otherwise.
func TestMeSaysDevAndUsers(t *testing.T) {
	e := newEnv(t)
	withDevTokens(e, true)
	h := e.handler()
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeSessionsRead)
	me := decode(t, do(t, h, http.MethodGet, "/v1/me", nil, bearer(tok)))
	assert.Equal(t, true, me["dev"])
	assert.NotContains(t, me, "users")

	e = newEnv(t)
	withUsers(e)
	h = e.handler()
	tok = e.token(t, "ops", domain.AudienceEmployee, domain.ScopeSessionsRead)
	me = decode(t, do(t, h, http.MethodGet, "/v1/me", nil, bearer(tok)))
	assert.Equal(t, true, me["users"])
	assert.NotContains(t, me, "dev")
}
