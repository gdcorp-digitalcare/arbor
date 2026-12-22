package httpapi_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

const (
	outsideIssuer = "https://id.example.test/t/1"
	// outsideToken is an outside identity's token for the app demo;
	// outsideOperatorToken the same identity (wrongly) carrying operator
	// scopes of its own, to prove the operator routes' second lock.
	outsideToken         = "outside-demo"
	outsideOperatorToken = "outside-demo-operator"
	outsideSubject       = "user:95c9"
)

func outsideIdentity() domain.Identity {
	return domain.Identity{Subject: outsideSubject, Audience: "member", Name: "Pat Example", Issuer: outsideIssuer, Apps: []string{"demo"}}
}

// withOutside adds an outside identity's tokens to the env's chain, as
// arbor.WithAuthenticator adds a composer's authenticator: unmarked (never
// auth.Builtin), before the node's own JWT (which judges any bearer token).
func withOutside(e *env) {
	op := outsideIdentity()
	op.Scopes = []string{domain.ScopeAdminWrite, domain.ScopeAdminRead, domain.ScopeSessionsReadAll, domain.ScopeBundlesPublish, domain.ScopeSettingsWrite, domain.ScopeIdentitiesWrite}
	static := auth.NewStatic(map[string]domain.Identity{outsideToken: outsideIdentity(), outsideOperatorToken: op})
	d := e.deps.Authentication.(auth.Delegation)
	chain := d.Next.(auth.Chain)
	chain.Links = append([]domain.Authenticator{static}, chain.Links...)
	d.Next = chain
	e.deps.Authentication = d
}

// countingCallers counts every resolution of a caller (a session's read
// among them) and records the identity each ran with: what reached admit's
// resolution, before any handler.
type countingCallers struct {
	httpapi.Callers
	mu    sync.Mutex
	calls []string
	ids   []domain.Identity
}

func (c *countingCallers) saw(ctx context.Context, what string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, what)
	c.ids = append(c.ids, domain.IdentityFrom(ctx))
}

func (c *countingCallers) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls, c.ids = nil, nil
}

func (c *countingCallers) seen() ([]string, []domain.Identity) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.calls), slices.Clone(c.ids)
}

func (c *countingCallers) Session(ctx context.Context, id string) (domain.Caller, error) {
	c.saw(ctx, "session")
	return c.Callers.Session(ctx, id)
}
func (c *countingCallers) SessionIn(ctx context.Context, app, id string) (domain.Caller, error) {
	c.saw(ctx, "session_in")
	return c.Callers.SessionIn(ctx, app, id)
}
func (c *countingCallers) App(ctx context.Context, app string) (domain.Caller, error) {
	c.saw(ctx, "app")
	return c.Callers.App(ctx, app)
}
func (c *countingCallers) Ingress(ctx context.Context, app, ingress string) (domain.Caller, error) {
	c.saw(ctx, "ingress")
	return c.Callers.Ingress(ctx, app, ingress)
}
func (c *countingCallers) Partition(ctx context.Context, app, partition string) (domain.Caller, error) {
	c.saw(ctx, "partition")
	return c.Callers.Partition(ctx, app, partition)
}
func (c *countingCallers) Resolve(ctx context.Context, q usecase.ModuleRequest) (domain.ModuleAccess, error) {
	c.saw(ctx, "module")
	return c.Callers.Resolve(ctx, q)
}

func detailCodes(env envelope) []string {
	var out []string
	for _, d := range env.Details {
		out = append(out, d.Code)
	}
	return out
}

func hasDetailCode(env envelope, field, code string) bool {
	for _, d := range env.Details {
		if d.Field == field && d.Code == code {
			return true
		}
	}
	return false
}

// Every route whose pattern names {app} holds an outside identity to the
// apps its token names (docs/2026-11-11-design-identity.md §4.4): asked under another
// app, it is 403 auth.forbidden with the detail app_claim, and neither the
// caller's resolution (a session's lookup among it) nor the handler ran, so
// a token for another app never learns whether a session exists. The walk
// is by pattern: a route added later with {app} in its path is covered.
// Public routes are the one exception by class
// (TestPublicRouteReadsATokenForAnotherAppAsNoCredential).
func TestEveryAppRouteRefusesATokenForAnotherApp(t *testing.T) {
	e := newEnv(t)
	withOutside(e)
	e.deps.Authorizer = auth.DefaultScopes()
	counting := &countingCallers{Callers: usecase.Callers{Coord: e.coord}}
	e.deps.Callers = counting
	e.seedSession(t, "s1", grant(outsideSubject, domain.ActionRead, domain.ActionPost, domain.ActionTail, domain.ActionLedgerRead))
	h := e.handler()

	n := 0
	for _, r := range httpapi.Routes() {
		if !strings.Contains(r.Pattern, "{app}") || r.Access.Class == httpapi.Public {
			continue
		}
		n++
		for _, tok := range []string{outsideToken, outsideOperatorToken} {
			counting.reset()
			path := fillPattern(r.Pattern, "other", "s1")
			rec := do(t, h, r.Method, path, map[string]any{}, bearer(tok))
			env := envelope{}
			if rec.Code == http.StatusForbidden {
				env = decodeErr(t, rec, http.StatusForbidden)
			}
			calls, _ := counting.seen()
			ok := rec.Code == http.StatusForbidden && env.Code == domain.CodeForbidden && hasDetailCode(env, "aud", domain.CodeAppClaim) && len(calls) == 0
			assert.True(t, ok, "route %s %s (%s, access %s) under another app with token %s answered %d %s %v and resolved %v: "+
				"every route whose path names {app} is refused by the audience claim in authn (403 auth.forbidden, detail app_claim) "+
				"before any caller is resolved; a route added with {app} must be served through Server.route",
				r.Method, r.Pattern, r.Name, r.Access, tok, rec.Code, env.Code, detailCodes(env), calls)
		}
	}
	assert.GreaterOrEqual(t, n, 108, "the table's routes under {app}, but the public ones")

	// the same identity at its own app passes the claim: a session route
	// resolves its caller and reaches the handler
	reached := 0
	e.deps.GetSession = getFn(func(context.Context, string) (usecase.GetSessionResult, error) {
		reached++
		return usecase.GetSessionResult{Session: domain.Session{ID: "s1"}}, nil
	})
	h = e.handler()
	counting.reset()
	rec := do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(outsideToken))
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, reached)
	calls, ids := counting.seen()
	assert.Equal(t, []string{"session_in"}, calls)
	require.Len(t, ids, 1)
	assert.Equal(t, outsideIssuer, ids[0].Issuer, "the route ran as the outside identity")

	// a token for the right app naming another app's session is the
	// session routes' not_found.session, as for any caller
	other := decodeErr(t, do(t, h, http.MethodGet, "/v1/apps/demo/sessions/nope", nil, bearer(outsideToken)), http.StatusNotFound)
	assert.Equal(t, "not_found.session", other.Code)

	// the node's own tokens name no apps: they reach the resolution under
	// any app, as before
	counting.reset()
	own := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)
	env := decodeErr(t, do(t, h, http.MethodGet, "/v1/apps/other/sessions/s1", nil, bearer(own)), http.StatusNotFound)
	assert.Equal(t, "not_found.session", env.Code)
	calls, _ = counting.seen()
	assert.Equal(t, []string{"session_in"}, calls)
}

// A public route under an app reads a token for another app as no
// credential: the caller is anonymous with the anonymous scopes, as for a
// stale token; at its own app, and on a public route with no {app}, the
// identity is what it verifies as.
func TestPublicRouteReadsATokenForAnotherAppAsNoCredential(t *testing.T) {
	e := newEnv(t)
	withOutside(e)
	e.deps.AnonymousScopes = []string{domain.ScopeSessionsCreate}
	counting := &countingCallers{Callers: e.deps.Callers}
	e.deps.Callers = counting
	h := e.handler()

	asked := func(path string) domain.Identity {
		t.Helper()
		counting.reset()
		do(t, h, http.MethodGet, path, nil, bearer(outsideToken))
		_, ids := counting.seen()
		require.NotEmpty(t, ids, "%s resolved no caller", path)
		return ids[0]
	}
	var publicUnderApp, publicElsewhere int
	for _, r := range httpapi.Routes() {
		if r.Access.Class != httpapi.Public || r.Method != http.MethodGet {
			continue
		}
		if strings.Contains(r.Pattern, "{app}") {
			publicUnderApp++
			got := asked(fillPattern(r.Pattern, "other", "s1"))
			assert.True(t, got.IsAnonymous(), "%s %s: a token for another app is no credential", r.Method, r.Pattern)
			assert.Equal(t, []string{domain.ScopeSessionsCreate}, got.Scopes, "the anonymous scopes")
			assert.Empty(t, got.Issuer)
			got = asked(fillPattern(r.Pattern, "demo", "s1"))
			assert.Equal(t, outsideSubject, got.Subject, "%s %s at its own app", r.Method, r.Pattern)
			assert.Equal(t, outsideIssuer, got.Issuer)
			continue
		}
		publicElsewhere++
		got := asked(fillPattern(r.Pattern, "other", "s1"))
		assert.Equal(t, outsideSubject, got.Subject, "%s %s names no app: the identity is what it verifies as", r.Method, r.Pattern)
	}
	assert.GreaterOrEqual(t, publicUnderApp, 1, "the agent card")
	assert.GreaterOrEqual(t, publicElsewhere, 2, "the capabilities, the connections callback")

	// the redeem (a POST, no {app}) reads the identity as it verifies
	counting.reset()
	do(t, h, http.MethodPost, "/v1/auth/redeem", map[string]any{}, bearer(outsideToken))
	if _, ids := counting.seen(); len(ids) > 0 {
		assert.Equal(t, outsideSubject, ids[0].Subject)
	}
}

// An operator route refuses an identity from an outside issuer
// (docs/2026-11-11-design-identity.md §6): 403 auth.forbidden, detail
// {field: issuer, code: outside_identity}, even when the identity (wrongly)
// carries the route's scope, a second lock beside the scope table's cap. On
// an admin route under an app the audience claim is asked first.
func TestOperatorRoutesRefuseAnOutsideIdentity(t *testing.T) {
	e := newEnv(t)
	withOutside(e)
	withDevTokens(e, true)
	counting := &countingCallers{Callers: e.deps.Callers}
	e.deps.Callers = counting
	h := e.handler()

	n := 0
	for _, r := range httpapi.Routes() {
		if r.Access.Class != httpapi.Operators || r.Access.When != nil {
			continue
		}
		n++
		counting.reset()
		path := fillPattern(r.Pattern, "demo", "s1")
		rec := do(t, h, r.Method, path, map[string]any{}, bearer(outsideOperatorToken))
		env := decodeErr(t, rec, http.StatusForbidden)
		calls, _ := counting.seen()
		assert.True(t, env.Code == domain.CodeForbidden && hasDetailCode(env, "issuer", domain.CodeOutsideIdentity) && len(calls) == 0,
			"route %s %s (%s, access %s) at the token's own app answered %s %v and resolved %v: an operator route refuses an outside identity",
			r.Method, r.Pattern, r.Name, r.Access, env.Code, detailCodes(env), calls)
	}
	assert.GreaterOrEqual(t, n, 114, "the table's operator routes but the two with a variant, asked below")

	// the order on an admin route under an app: the app claim first
	env := decodeErr(t, do(t, h, http.MethodGet, "/v1/admin/apps/other/labels", nil, bearer(outsideOperatorToken)), http.StatusForbidden)
	assert.Equal(t, []string{domain.CodeAppClaim}, detailCodes(env), "another app's token reads app_claim")
	env = decodeErr(t, do(t, h, http.MethodGet, "/v1/admin/apps/demo/labels", nil, bearer(outsideOperatorToken)), http.StatusForbidden)
	assert.Equal(t, []string{domain.CodeOutsideIdentity}, detailCodes(env), "its own app's reads outside_identity")

	// the operator's listing and the development token mint are operator routes
	env = decodeErr(t, do(t, h, http.MethodGet, "/v1/sessions", nil, bearer(outsideOperatorToken)), http.StatusForbidden)
	assert.Equal(t, []string{domain.CodeOutsideIdentity}, detailCodes(env))
	env = decodeErr(t, do(t, h, http.MethodPost, "/v1/dev/tokens", `{"subject":"x","audience":"customer"}`, bearer(outsideOperatorToken)), http.StatusForbidden)
	assert.Equal(t, []string{domain.CodeOutsideIdentity}, detailCodes(env))
	// a build that publishes (its variant is an operator route too)
	env = decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/build", `{"publish":true}`, bearer(outsideOperatorToken)), http.StatusForbidden)
	assert.Equal(t, []string{domain.CodeOutsideIdentity}, detailCodes(env))

	// the node's own operator is unchanged: it reaches the route
	op := e.token(t, "op", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec := do(t, h, http.MethodGet, "/v1/admin/apps/demo/labels", nil, bearer(op))
	if rec.Code == http.StatusForbidden {
		env := decodeErr(t, rec, http.StatusForbidden)
		assert.NotContains(t, detailCodes(env), domain.CodeOutsideIdentity)
	}
}

// The listing an outside caller may read is its own (?mine=true is anyone's,
// as a participant's today), narrowed to the apps its token names; the
// registry (packages:read) refuses it, since the scope table caps an
// outside identity to the session scopes.
func TestOutsideIdentityListsItsOwnSessionsAndIsRefusedTheRegistry(t *testing.T) {
	e := newEnv(t)
	withOutside(e)
	e.deps.Authorizer = auth.DefaultScopes()
	e.deps.FindSessions = usecase.FindSessions{Coord: e.coord}
	for _, s := range []domain.Session{
		{ID: "s-demo", Definition: domain.Definition{App: "demo", Release: "1.0.0"}},
		{ID: "s-desk", Definition: domain.Definition{App: "desk", Release: "1.0.0"}},
	} {
		s.Status, s.CreatedAt = domain.SessionRunning, t0
		s.Participants = []domain.Participant{{ID: "p1", Role: "customer", Subject: outsideSubject, Audience: "member", JoinedAt: t0}}
		require.NoError(t, e.coord.CreateSession(ctx, s, []domain.Agent{{ID: s.ID + "-a1", SessionID: s.ID, DefinitionURN: s.App + ":root:1", Status: domain.AgentRunning, CreatedAt: t0}}, nil, nil))
	}
	h := e.handler()

	rec := do(t, h, http.MethodGet, "/v1/sessions?mine=true", nil, bearer(outsideToken))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var ids []string
	for _, s := range decode(t, rec)["sessions"].([]any) {
		ids = append(ids, s.(map[string]any)["id"].(string))
	}
	assert.Equal(t, []string{"s-demo"}, ids, "narrowed to the token's apps")

	// the registry: an outside identity holds no packages:read
	env := decodeErr(t, do(t, h, http.MethodGet, "/npm/-/ping", nil, bearer(outsideToken)), http.StatusForbidden)
	assert.Equal(t, domain.CodeForbidden, env.Code)
	assert.Contains(t, env.Reason, domain.ScopePackagesRead)
	// the node's own identity of the same audience holds it
	own := e.token(t, "m", "member")
	rec = do(t, h, http.MethodGet, "/npm/-/ping", nil, bearer(own))
	assert.NotEqual(t, http.StatusForbidden, rec.Code, rec.Body.String())
}
