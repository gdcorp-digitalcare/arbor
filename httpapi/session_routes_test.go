package httpapi_test

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

var pathVar = regexp.MustCompile(`\{([a-z_]+)(\.\.\.)?\}`)

// fillPattern writes a route's pattern as a request path: {app} and {id}
// as given, any other variable a placeholder.
func fillPattern(pattern, app, id string) string {
	return pathVar.ReplaceAllStringFunc(pattern, func(v string) string {
		switch pathVar.FindStringSubmatch(v)[1] {
		case "app":
			return app
		case "id":
			return id
		}
		return "x"
	})
}

// Every route that names one session is under its app, and a session of
// another app answers exactly as one that does not exist: not_found.session,
// its reason the same, to an operator holding every scope and to a
// participant the session grants everything, on every such route of the
// table (the caller's resolution decides it once, so a route added later
// cannot skip it). No route answers at the old /v1/sessions/{id}… paths.
func TestEverySessionRouteIsUnderItsAppAndRefusesAnotherAppsSession(t *testing.T) {
	e := newEnv(t)
	e.deps.Callers = usecase.Callers{Coord: e.coord}
	all := []domain.Action{domain.ActionRead, domain.ActionPost, domain.ActionTail, domain.ActionTerminate, domain.ActionGrant, domain.ActionLedgerRead, domain.ActionUpload}
	e.seedSession(t, "s1", grant("alice", all...)) // an app "demo" session
	h := e.handler()
	op := bearer(e.token(t, "op", domain.AudienceEmployee, domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite,
		domain.ScopeSessionsReadAll, domain.ScopeAdminRead, domain.ScopeAdminWrite, domain.ScopeBundlesPublish, domain.ScopeSettingsWrite))
	alice := bearer(e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite))
	absent := domain.NotFound("session", "s1")

	n := 0
	for _, r := range httpapi.Routes() {
		assert.False(t, strings.HasPrefix(r.Pattern, httpapi.APIPrefix+"/sessions/"), "route %s (%s) names a session outside its app", r.Name, r.Pattern)
		if !strings.HasPrefix(r.Pattern, httpapi.SessionRoutes) {
			continue
		}
		n++
		who := map[string]func(*http.Request){"operator": op}
		if r.Access.Class == httpapi.Participants || r.Access.Class == httpapi.Anyone {
			who["participant"] = alice
		}
		for name, as := range who {
			path := fillPattern(r.Pattern, "other", "s1")
			env := decodeErr(t, do(t, h, r.Method, path, map[string]any{}, as), http.StatusNotFound)
			assert.Equal(t, "not_found.session", env.Code, "%s %s as the %s", r.Method, path, name)
			assert.Equal(t, absent.Reason, env.Reason, "%s %s as the %s: the answer is the absent session's", r.Method, path, name)

			// the old path is no route at all
			old := strings.Replace(fillPattern(r.Pattern, "demo", "s1"), "/v1/apps/demo/sessions/", "/v1/sessions/", 1)
			gone := decodeErr(t, do(t, h, r.Method, old, map[string]any{}, as), http.StatusNotFound)
			assert.Equal(t, "not_found.route", gone.Code, "%s %s as the %s", r.Method, old, name)
		}
	}
	assert.GreaterOrEqual(t, n, 36, "the table's session routes")

	// the session's own app reaches the use case
	reached := 0
	e.deps.GetSession = getFn(func(context.Context, string) (usecase.GetSessionResult, error) {
		reached++
		return usecase.GetSessionResult{Session: domain.Session{ID: "s1"}}, nil
	})
	h = e.handler()
	rec := do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1", nil, alice)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, reached)
}

// A session of another app is refused before the partition claim is asked:
// a token bound to another partition learns nothing more than an unbound one.
func TestAnotherAppsSessionIsNotFoundBeforeTheClaim(t *testing.T) {
	e := newEnv(t)
	e.deps.Callers = usecase.Callers{Coord: e.coord}
	e.seedSession(t, "s1", grant("alice", domain.ActionRead))
	c := usecase.Callers{Coord: e.coord}
	bound := domain.WithIdentity(ctx, domain.Identity{Subject: "alice", Audience: domain.AudienceCustomer, Partition: "elsewhere"})
	_, err := c.SessionIn(bound, "other", "s1")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	_, err = c.SessionIn(bound, "demo", "s1")
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "%v", err)
	got, err := c.SessionIn(domain.WithIdentity(ctx, domain.Identity{Subject: "alice", Audience: domain.AudienceCustomer}), "demo", "s1")
	require.NoError(t, err)
	assert.True(t, got.May(domain.ActionRead))
}
