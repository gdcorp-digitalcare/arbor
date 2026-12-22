package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// CORS on the API (docs/2026-11-08-plan-defects.md F1): a browser app on a
// listed origin calls the node; the preflight and the actual response
// carry the headers, credentials allowed for a named origin; an origin
// not listed is sent nothing.

const appOrigin = "https://app.example.com"

func corsEnv(t *testing.T, origins ...string) http.Handler {
	t.Helper()
	e := newEnv(t)
	e.deps.CORSOrigins = origins
	e.deps.Registry = registryFixture()
	return e.handler()
}

func TestCORSPreflightForAListedOrigin(t *testing.T) {
	h := corsEnv(t, appOrigin)
	rec := do(t, h, http.MethodOptions, "/v1/apps/demo/sessions/s1/messages", nil,
		header("Origin", appOrigin), header("Access-Control-Request-Method", "POST"),
		header("Access-Control-Request-Headers", "authorization, content-type"))
	require.Equal(t, http.StatusNoContent, rec.Code, "body: %s", rec.Body.String())
	assert.Equal(t, appOrigin, rec.Header().Get("Access-Control-Allow-Origin"))
	assert.Equal(t, "true", rec.Header().Get("Access-Control-Allow-Credentials"))
	assert.Contains(t, rec.Header().Get("Access-Control-Allow-Methods"), "POST")
	assert.Contains(t, rec.Header().Get("Access-Control-Allow-Methods"), "DELETE")
	allowed := rec.Header().Get("Access-Control-Allow-Headers")
	for _, h := range []string{"Authorization", "Content-Type", "Last-Event-ID", "X-Arbor-Session-Token", "Idempotency-Key", "traceparent"} {
		assert.Contains(t, allowed, h)
	}
	assert.NotEmpty(t, rec.Header().Get("Access-Control-Max-Age"))
	assert.Contains(t, rec.Header().Values("Vary"), "Origin")
}

func TestCORSActualResponseForAListedOrigin(t *testing.T) {
	h := corsEnv(t, appOrigin, "http://localhost:3000")
	for name, path := range map[string]string{
		"an API route":  "/v1/apps",
		"the registry":  "/npm/@acme/demo",
		"the health":    "/healthz",
		"a missing one": "/v1/nothing",
	} {
		t.Run(name, func(t *testing.T) {
			rec := do(t, h, http.MethodGet, path, nil, header("Origin", appOrigin))
			assert.Equal(t, appOrigin, rec.Header().Get("Access-Control-Allow-Origin"))
			assert.Equal(t, "true", rec.Header().Get("Access-Control-Allow-Credentials"))
			assert.Contains(t, rec.Header().Get("Access-Control-Expose-Headers"), "Server")
			assert.Contains(t, rec.Header().Values("Vary"), "Origin")
		})
	}
	// the other listed origin gets its own name back, never the first's
	rec := do(t, h, http.MethodGet, "/healthz", nil, header("Origin", "http://localhost:3000"))
	assert.Equal(t, "http://localhost:3000", rec.Header().Get("Access-Control-Allow-Origin"))
}

func TestCORSStreamCarriesTheHeaders(t *testing.T) {
	e := newEnv(t)
	e.deps.CORSOrigins = []string{appOrigin}
	e.seedSession(t, "s1", grant("alice", domain.ActionTail))
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/apps/demo/sessions/s1/agents/s1-a1/events", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Origin", appOrigin)
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	assert.Equal(t, appOrigin, resp.Header.Get("Access-Control-Allow-Origin"))
	assert.Equal(t, "true", resp.Header.Get("Access-Control-Allow-Credentials"))
}

func TestCORSSendsNothingToAnOriginNotListed(t *testing.T) {
	h := corsEnv(t, appOrigin)
	for _, origin := range []string{"https://evil.example.com", "https://app.example.com.evil.com", "null"} {
		rec := do(t, h, http.MethodGet, "/v1/apps", nil, header("Origin", origin))
		assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"), origin)
		assert.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"), origin)
		pre := do(t, h, http.MethodOptions, "/v1/apps", nil, header("Origin", origin), header("Access-Control-Request-Method", "GET"))
		assert.Empty(t, pre.Header().Get("Access-Control-Allow-Origin"), origin)
		assert.Empty(t, pre.Header().Get("Access-Control-Allow-Methods"), origin)
		assert.NotEqual(t, http.StatusNoContent, pre.Code, origin)
	}
}

func TestCORSNoneByDefault(t *testing.T) {
	h := corsEnv(t)
	rec := do(t, h, http.MethodGet, "/v1/apps", nil, header("Origin", appOrigin))
	assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
	pre := do(t, h, http.MethodOptions, "/v1/apps", nil, header("Origin", appOrigin), header("Access-Control-Request-Method", "GET"))
	assert.Empty(t, pre.Header().Get("Access-Control-Allow-Origin"))
}

// The console's own origin is always allowed: the node's public URL, and a
// request whose origin is the host it was sent to.
func TestCORSTheConsolesOwnOriginAlways(t *testing.T) {
	e := newEnv(t)
	e.deps.PublicURL = "https://agents.example.com/"
	h := e.handler()
	rec := do(t, h, http.MethodGet, "/v1/apps", nil, header("Origin", "https://agents.example.com"))
	assert.Equal(t, "https://agents.example.com", rec.Header().Get("Access-Control-Allow-Origin"))
	same := do(t, h, http.MethodGet, "/v1/apps", nil, header("Origin", "http://example.com")) // httptest's host
	assert.Equal(t, "http://example.com", same.Header().Get("Access-Control-Allow-Origin"))
}

// The wildcard (a development node's only) allows every origin and no
// credentials: the browser refuses a credentialed answer to *.
func TestCORSWildcardAllowsAnyOriginWithoutCredentials(t *testing.T) {
	h := corsEnv(t, "*")
	rec := do(t, h, http.MethodGet, "/v1/apps", nil, header("Origin", "https://anything.example"))
	assert.Equal(t, "*", rec.Header().Get("Access-Control-Allow-Origin"))
	assert.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"))
	pre := do(t, h, http.MethodOptions, "/v1/apps", nil, header("Origin", "https://anything.example"), header("Access-Control-Request-Method", "GET"))
	assert.Equal(t, http.StatusNoContent, pre.Code)
	assert.Equal(t, "*", pre.Header().Get("Access-Control-Allow-Origin"))
}

func TestCORSOriginsAreChecked(t *testing.T) {
	require.NoError(t, httpapi.ValidateCORSOrigins([]string{appOrigin, "http://localhost:3000"}, false))
	require.NoError(t, httpapi.ValidateCORSOrigins([]string{"*"}, true))
	for name, tc := range map[string]struct {
		origins []string
		dev     bool
		code    string
	}{
		"the wildcard off a dev node": {[]string{"*"}, false, "dev_only"},
		"a path":                      {[]string{"https://app.example.com/ui"}, false, "format"},
		"no scheme":                   {[]string{"app.example.com"}, false, "format"},
		"another scheme":              {[]string{"ftp://app.example.com"}, false, "format"},
		"a trailing slash":            {[]string{"https://app.example.com/"}, false, "format"},
		"a host wildcard":             {[]string{"https://*.example.com"}, true, "format"},
	} {
		t.Run(name, func(t *testing.T) {
			err := httpapi.ValidateCORSOrigins(tc.origins, tc.dev)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
			var de *domain.Error
			require.ErrorAs(t, err, &de)
			require.NotEmpty(t, de.Details)
			assert.Equal(t, "cors_origins", de.Details[0].Field)
			assert.Equal(t, tc.code, de.Details[0].Code)
		})
	}
}
