package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	catmem "github.com/loaapp/arbor/catalog/store/memory"
	dirmem "github.com/loaapp/arbor/directory/store/memory"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

var (
	ctx    = context.Background()
	t0     = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	secret = []byte("test-secret")
)

// ---- fakes for the consumer-defined use-case interfaces -------------------

type createFn func(context.Context, usecase.CreateSessionCmd) (usecase.CreateSessionResult, error)

func (f createFn) Do(ctx context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
	return f(ctx, c)
}

// The fakes of the session use cases see what the edge gave them: the
// command, and the session (and, acting for one, the participant) the
// caller was resolved against.

// postCmd is a post as a fake sees it.
type postCmd struct {
	usecase.PostMessageCmd
	SessionID, As string
}

// actingFor is the participant a delegated caller is ("" for none).
func actingFor(c domain.Caller) string {
	if c.Identity.Actor != nil && c.Participant != nil {
		return c.Participant.ID
	}
	return ""
}

type postFn func(context.Context, postCmd) (usecase.PostMessageResult, error)

func (f postFn) Do(ctx context.Context, c domain.Caller, cmd usecase.PostMessageCmd) (usecase.PostMessageResult, error) {
	return f(ctx, postCmd{PostMessageCmd: cmd, SessionID: c.Scope.Session, As: actingFor(c)})
}

// terminateCmd is a terminate as a fake sees it.
type terminateCmd struct{ SessionID string }

type terminateFn func(context.Context, terminateCmd) (usecase.TerminateSessionResult, error)

func (f terminateFn) Do(ctx context.Context, c domain.Caller) (usecase.TerminateSessionResult, error) {
	return f(ctx, terminateCmd{SessionID: c.Scope.Session})
}

func (f terminateFn) ByOperator(ctx context.Context, c domain.Caller) (usecase.TerminateSessionResult, error) {
	return f(ctx, terminateCmd{SessionID: c.Scope.Session})
}

type getFn func(context.Context, string) (usecase.GetSessionResult, error)

func (f getFn) Do(ctx context.Context, c domain.Caller) (usecase.GetSessionResult, error) {
	return f(ctx, c.Scope.Session)
}

// ledgerQuery is a ledger read as a fake sees it.
type ledgerQuery struct {
	usecase.ReadLedgerQuery
	SessionID string
}

type ledgerFn func(context.Context, ledgerQuery) (usecase.ReadLedgerResult, error)

func (f ledgerFn) Do(ctx context.Context, c domain.Caller, q usecase.ReadLedgerQuery) (usecase.ReadLedgerResult, error) {
	return f(ctx, ledgerQuery{ReadLedgerQuery: q, SessionID: c.Scope.Session})
}

type findFn func(context.Context, domain.SessionFilter) ([]domain.Session, error)

func (f findFn) List(ctx context.Context, q usecase.FindSessionsQuery) ([]usecase.ListedSession, error) {
	if q.Mine {
		return nil, errors.New("findFn is an operator's listing; use findQueryFn for mine")
	}
	return listed(f(ctx, q.SessionFilter))
}

// listed is sessions as an operator's listing: spend read, no params
// (usecase.FindSessions.List).
func listed(sessions []domain.Session, err error) ([]usecase.ListedSession, error) {
	out := make([]usecase.ListedSession, 0, len(sessions))
	for _, s := range sessions {
		s.Params = nil
		out = append(out, usecase.ListedSession{Session: s, Spend: true})
	}
	return out, err
}

// findQueryFn sees the whole query, Mine included.
type findQueryFn func(context.Context, usecase.FindSessionsQuery) ([]domain.Session, error)

func (f findQueryFn) List(ctx context.Context, q usecase.FindSessionsQuery) ([]usecase.ListedSession, error) {
	return listed(f(ctx, q))
}

type costsFn func(context.Context, string) (usecase.ReadCostsResult, error)

func (f costsFn) Do(ctx context.Context, c domain.Caller) (usecase.ReadCostsResult, error) {
	return f(ctx, c.Scope.Session)
}

// exchangeQuery is an exchange read as a fake sees it.
type exchangeQuery struct {
	usecase.GetExchangeQuery
	SessionID string
}

type exchangeFn func(context.Context, exchangeQuery) (domain.Exchange, error)

func (f exchangeFn) Do(ctx context.Context, c domain.Caller, q usecase.GetExchangeQuery) (domain.Exchange, error) {
	return f(ctx, exchangeQuery{GetExchangeQuery: q, SessionID: c.Scope.Session})
}

type putSettingsFn func(context.Context, usecase.PutAppSettingsCmd) (usecase.PutAppSettingsResult, error)

func (f putSettingsFn) Do(ctx context.Context, cmd usecase.PutAppSettingsCmd) (usecase.PutAppSettingsResult, error) {
	return f(ctx, cmd)
}

type getSettingsDocFn func(context.Context, string, catalog.SettingsKind) (catalog.SettingsDoc, error)

func (f getSettingsDocFn) Do(ctx context.Context, app string, kind catalog.SettingsKind) (catalog.SettingsDoc, error) {
	return f(ctx, app, kind)
}

type getSettingsFn func(context.Context, string) (domain.AppSettings, error)

func (f getSettingsFn) Do(ctx context.Context, app string) (domain.AppSettings, error) {
	return f(ctx, app)
}

// ---- harness ---------------------------------------------------------------

// stubCallers resolves callers as the node does (usecase.Callers) against a
// session the store holds; for one it does not (a test that fakes its use
// cases names any id), the caller holds every action on a stub of that
// session, so the fake use case alone decides what it answers.
//
// The harness's apps admit anonymous callers (it has no catalog to say
// otherwise): the caller's AnonymousOK is true, so a test of the 401/403 rule
// resolves with a plain usecase.Callers over a catalog instead.
type stubCallers struct{ usecase.Callers }

func (c stubCallers) App(ctx context.Context, app string) (domain.Caller, error) {
	got, err := c.Callers.App(ctx, app)
	got.AnonymousOK = true
	return got, err
}

func (c stubCallers) Ingress(ctx context.Context, app, _ string) (domain.Caller, error) {
	return c.App(ctx, app)
}

func (c stubCallers) Session(ctx context.Context, sessionID string) (domain.Caller, error) {
	got, err := c.Callers.Session(ctx, sessionID)
	got.AnonymousOK = true
	if !domain.HasCode(err, "not_found.session") {
		return got, err
	}
	id := domain.IdentityFrom(ctx)
	all := []domain.Action{domain.ActionRead, domain.ActionPost, domain.ActionTail, domain.ActionTerminate, domain.ActionGrant}
	s := domain.Session{ID: sessionID, Status: domain.SessionRunning,
		Grants: []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: id.Subject}, Actions: all}}}
	got = domain.SessionCaller(id, s)
	got.AnonymousOK = true
	return got, nil
}

// SessionIn is Session's stub for a session the store does not hold; one
// it holds resolves as the node does, another app's session not found.
func (c stubCallers) SessionIn(ctx context.Context, app, sessionID string) (domain.Caller, error) {
	if _, err := c.Coord.GetSession(ctx, sessionID); domain.HasCode(err, "not_found.session") {
		return c.Session(ctx, sessionID)
	}
	got, err := c.Callers.SessionIn(ctx, app, sessionID)
	got.AnonymousOK = true
	return got, err
}

type env struct {
	iss   *auth.Issuer
	clock *memory.Clock
	coord *memory.CoordinationStore
	cat   *catmem.Store // the catalog, beside the kernel
	dir   *dirmem.Store // the directory, the edge's
	eph   *memory.EphemeralStore
	arts  *memory.ArtifactStore
	store *telemetry.Store
	deps  httpapi.Deps
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{
		clock: memory.NewClock(t0),
		coord: memory.NewCoordinationStore(),
		cat:   catmem.New(),
		dir:   dirmem.New(),
		eph:   memory.NewEphemeralStore(),
		arts:  memory.NewArtifactStore(),
		store: telemetry.NewStore(1000),
	}
	// Scopes come only from the token so tests control them exactly.
	e.iss = auth.NewIssuer(secret, "arbor-test", e.clock, auth.WithScopes(auth.StaticScopes{}))
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(e.store))
	t.Cleanup(func() { _ = tp.Shutdown(ctx) })
	notWired := errors.New("use case not wired in this test")
	e.deps = httpapi.Deps{
		// the node's chain: the bearer token, and delegation by a
		// service naming a subject (onBehalfOf); a development node's
		// operators may delegate too (e.dev)
		Authentication: auth.Delegation{Next: auth.Chain{Links: []domain.Authenticator{auth.Builtin(auth.JWT{Verifier: e.iss})}},
			Subjects: userScoped{auth.Subjects{Sessions: e.coord}}},
		CreateSession: createFn(func(context.Context, usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
			return usecase.CreateSessionResult{}, notWired
		}),
		PostMessage: postFn(func(context.Context, postCmd) (usecase.PostMessageResult, error) {
			return usecase.PostMessageResult{}, notWired
		}),
		TerminateSession: terminateFn(func(context.Context, terminateCmd) (usecase.TerminateSessionResult, error) {
			return usecase.TerminateSessionResult{}, notWired
		}),
		GetSession: getFn(func(context.Context, string) (usecase.GetSessionResult, error) {
			return usecase.GetSessionResult{}, notWired
		}),
		ReadCosts: costsFn(func(context.Context, string) (usecase.ReadCostsResult, error) {
			return usecase.ReadCostsResult{}, notWired
		}),
		GetExchange: exchangeFn(func(context.Context, exchangeQuery) (domain.Exchange, error) {
			return domain.Exchange{}, notWired
		}),
		FindSessions: findFn(func(context.Context, domain.SessionFilter) ([]domain.Session, error) {
			return nil, notWired
		}),
		ReadLedger: ledgerFn(func(context.Context, ledgerQuery) (usecase.ReadLedgerResult, error) {
			return usecase.ReadLedgerResult{}, notWired
		}),
		PutAppSettings: putSettingsFn(func(context.Context, usecase.PutAppSettingsCmd) (usecase.PutAppSettingsResult, error) {
			return usecase.PutAppSettingsResult{}, notWired
		}),
		GetAppSettings: getSettingsFn(func(context.Context, string) (domain.AppSettings, error) {
			return domain.AppSettings{}, notWired
		}),
		ListApps:  listAppsFn(func(context.Context) ([]usecase.AppSummary, error) { return nil, notWired }),
		ListNodes: listNodesFn(func(context.Context) ([]usecase.NodeStatus, error) { return nil, notWired }),
		PutLabel: putLabelFn(func(context.Context, usecase.PutLabelCmd) (catalog.Label, error) {
			return catalog.Label{}, notWired
		}),
		GetBundleSource: bundleSourceFn(func(context.Context, usecase.GetBundleSourceQuery) (usecase.GetBundleSourceResult, error) {
			return usecase.GetBundleSourceResult{}, notWired
		}),
		GetBundleManifest: bundleManifestFn(func(context.Context, usecase.GetBundleManifestQuery) (usecase.GetBundleManifestResult, error) {
			return usecase.GetBundleManifestResult{}, notWired
		}),
		Coord:     e.coord,
		Ephemeral: e.eph,
		Artifacts: e.arts,
		Clock:     e.clock,
		Callers:   stubCallers{usecase.Callers{Coord: e.coord}},
		Tracer:    tp.Tracer("test"),
		Logger:    slog.New(slog.DiscardHandler),
		Telemetry: e.store,
	}
	return e
}

func (e *env) handler() http.Handler { return httpapi.New(e.deps) }

func (e *env) token(t *testing.T, subject string, aud domain.Audience, scopes ...string) string {
	t.Helper()
	tok, err := e.iss.MintUserToken(ctx, subject, aud, scopes, time.Hour)
	require.NoError(t, err)
	return tok
}

// seedSession puts a session with the given grants and one agent "a1" into
// the coordination store.
func (e *env) seedSession(t *testing.T, id string, grants ...domain.Grant) {
	t.Helper()
	ses := domain.Session{ID: id, Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, Grants: grants, CreatedAt: t0}
	agent := domain.Agent{ID: id + "-a1", SessionID: id, DefinitionURN: "demo:root:1", Status: domain.AgentRunning, CreatedAt: t0, Modules: exposedRoot}
	require.NoError(t, e.coord.CreateSession(ctx, ses, []domain.Agent{agent}, nil, nil))
}

// seedUploadSession is seedSession with alice seated in a role granted
// session.upload (a role's may), so she uploads; the other subjects the
// grants name hold only what the grants give them.
func (e *env) seedUploadSession(t *testing.T, id string, grants ...domain.Grant) {
	t.Helper()
	ses := domain.Session{ID: id, Definition: domain.Definition{App: "demo", Release: "1.0.0", Params: json.RawMessage(`{"may":{"uploader":["session.upload"]}}`)}, Status: domain.SessionRunning, Grants: grants, CreatedAt: t0,
		Participants: []domain.Participant{{ID: "p-alice", Role: "uploader", Subject: "alice", Audience: domain.AudienceCustomer, JoinedAt: t0}}}
	agent := domain.Agent{ID: id + "-a1", SessionID: id, DefinitionURN: "demo:root:1", Status: domain.AgentRunning, CreatedAt: t0, Modules: exposedRoot}
	require.NoError(t, e.coord.CreateSession(ctx, ses, []domain.Agent{agent}, nil, nil))
}

// exposedRoot is the modules of a root the session declaration exposes:
// the http module the open stamps (domain.IsExposed).
var exposedRoot = map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}

func grant(subject string, actions ...domain.Action) domain.Grant {
	return domain.Grant{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: subject}, Actions: actions}
}

type reqOpt func(*http.Request)

func bearer(tok string) reqOpt {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}
func header(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }

// userScoped resolves a delegated person with the user scopes the node's
// default authorizer gives every audience (this env has no authorizer:
// its tokens carry their scopes).
type userScoped struct{ auth.Subjects }

func (u userScoped) ResolveSubject(ctx context.Context, subject string) (domain.Identity, bool, error) {
	id, ok, err := u.Subjects.ResolveSubject(ctx, subject)
	id.Scopes = auth.UserScopes()
	return id, ok, err
}

// onBehalfOf names the subject a service acts for (auth.HeaderOnBehalfOf).
func onBehalfOf(subject string) reqOpt { return header(auth.HeaderOnBehalfOf, subject) }

// devNode makes the env's node a development one: its operators may
// delegate.
func (e *env) devNode() {
	d := e.deps.Authentication.(auth.Delegation)
	d.Dev = true
	e.deps.Authentication = d
}

func do(t *testing.T, h http.Handler, method, path string, body any, opts ...reqOpt) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	case []byte:
		rd = bytes.NewReader(b)
	default:
		buf, err := json.Marshal(b)
		require.NoError(t, err)
		rd = bytes.NewReader(buf)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, o := range opts {
		o(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"), "body: %s", rec.Body.String())
	var m map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &m), "body: %s", rec.Body.String())
	return m
}

type envelope struct {
	Code      string          `json:"code"`
	Reason    string          `json:"reason"`
	Details   []domain.Detail `json:"details"`
	Retryable bool            `json:"retryable"`
	TraceID   string          `json:"trace_id"`
}

func decodeErr(t *testing.T, rec *httptest.ResponseRecorder, status int) envelope {
	t.Helper()
	require.Equal(t, status, rec.Code, "body: %s", rec.Body.String())
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw), "body: %s", rec.Body.String())
	for _, k := range []string{"code", "reason", "details", "retryable", "trace_id"} {
		assert.Contains(t, raw, k, "envelope key %s", k)
	}
	var env envelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	return env
}

const traceparent = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"

// ---- health -----------------------------------------------------------------

func TestHealthz(t *testing.T) {
	rec := do(t, newEnv(t).handler(), http.MethodGet, "/healthz", nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ok", strings.TrimSpace(rec.Body.String()))
}

// The node says what it is (field report finding 1): Server: arbor/<version>
// on the probe, which arbor dev watch requires before it adopts a node, and
// on every API response; a node built with no version says dev.
func TestEveryResponseNamesArbor(t *testing.T) {
	e := newEnv(t)
	e.deps.Version = "1.2.3"
	rec := do(t, e.handler(), http.MethodGet, "/healthz", nil)
	assert.Equal(t, "arbor/1.2.3", rec.Header().Get("Server"))
	rec = do(t, e.handler(), http.MethodGet, "/v1/no-such-route", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "arbor/1.2.3", rec.Header().Get("Server"))
	e.deps.Version = ""
	rec = do(t, e.handler(), http.MethodGet, "/healthz", nil)
	assert.Equal(t, "arbor/dev", rec.Header().Get("Server"))
}

// The API lives at the root (docs/2026-10-10-design-application.md §9): every route is
// /v1/… but the registry's (/npm/…, §8), the console is at /ui/, the probe
// only at /healthz, and nothing is served under /arbor.
func TestTheAPIIsAtTheRoot(t *testing.T) {
	assert.Equal(t, "/v1", httpapi.APIPrefix)
	assert.Equal(t, "/ui/", httpapi.ConsolePrefix)
	assert.Equal(t, "/healthz", httpapi.HealthPath)
	assert.Equal(t, "https://h:8080/ui/", httpapi.ConsoleURL("https://h:8080/"))
	for _, r := range httpapi.Routes() {
		assert.True(t, strings.HasPrefix(r.Pattern, "/v1/") || strings.HasPrefix(r.Pattern, "/npm/"), "%s is not under /v1/ or /npm/", r.Pattern)
	}
	h := newEnv(t).handler()
	assert.Equal(t, http.StatusOK, do(t, h, http.MethodGet, "/v1/capabilities", nil).Code)
	for _, p := range []string{"/arbor/v2/capabilities", "/arbor/healthz", "/v2/capabilities"} {
		assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodGet, p, nil).Code, "%s is no longer served", p)
	}
}

func TestUnknownRouteIsEnvelope(t *testing.T) {
	rec := do(t, newEnv(t).handler(), http.MethodGet, "/v1/nope", nil)
	env := decodeErr(t, rec, http.StatusNotFound)
	assert.True(t, strings.HasPrefix(env.Code, "not_found"), env.Code)
}

// ---- sessions ---------------------------------------------------------------

func TestCreateSessionAnonymous(t *testing.T) {
	e := newEnv(t)
	var got usecase.CreateSessionCmd
	var gotID domain.Identity
	e.deps.CreateSession = createFn(func(ctx context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		got, gotID = c, domain.IdentityFrom(ctx)
		return usecase.CreateSessionResult{
			Session: domain.Session{ID: "s1", Definition: domain.Definition{App: c.App, Release: "3.0.0", Revision: 5}, Status: domain.SessionRunning, CreatedAt: t0},
			Roots:   map[string]string{"root": "a1"},
			Token:   "minted",
		}, nil
	})
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{"params":{"x":1},"labels":{"k":"v"}}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "demo", got.App)
	assert.JSONEq(t, `{"x":1}`, string(got.Params))
	assert.Equal(t, map[string]string{"k": "v"}, got.Labels)
	assert.Equal(t, domain.Anonymous().Subject, gotID.Subject)
	assert.True(t, gotID.IsAnonymous())
	assert.True(t, gotID.HasScope(domain.ScopeSessionsCreate), "anonymous callers get the default anonymous scopes")

	body := decode(t, rec)
	assert.Equal(t, "s1", body["session_id"])
	assert.Equal(t, "demo", body["app"])
	assert.EqualValues(t, "3.0.0", body["release"])
	assert.EqualValues(t, 5, body["revision"], "the revision the session pinned (model.md §6)")
	assert.Equal(t, map[string]any{"root": "a1"}, body["roots"])
	assert.Equal(t, "minted", body["token"])
}

// The create response carries the creator's participant row: it is built
// from the post-join session (participants are set before the use case
// hands the store the session to create), not an empty pre-join value.
func TestCreateSessionIncludesTheCreatorAsParticipant(t *testing.T) {
	e := newEnv(t)
	e.deps.CreateSession = createFn(func(ctx context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		return usecase.CreateSessionResult{
			Session: domain.Session{
				ID:           "s1",
				Definition:   domain.Definition{App: c.App, Release: "1.0.0"},
				Status:       domain.SessionRunning,
				CreatedAt:    t0,
				Participants: []domain.Participant{{ID: "p1", Role: "staff", Subject: "cust-1", Audience: domain.AudienceCustomer, JoinedAt: t0}},
			},
			Roots: map[string]string{"root": "a1"},
		}, nil
	})
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	body := decode(t, rec)
	participants, ok := body["participants"].([]any)
	require.True(t, ok, "participants: %v", body["participants"])
	require.Len(t, participants, 1)
	p := participants[0].(map[string]any)
	assert.Equal(t, "p1", p["id"])
	assert.Equal(t, "staff", p["role"])
}

// A repeated create with the caller's key answers with the session that
// exists: 200, not 201 (§7.1).
func TestCreateSessionWithExternalIDReturnsTheExisting(t *testing.T) {
	e := newEnv(t)
	var got usecase.CreateSessionCmd
	e.deps.CreateSession = createFn(func(_ context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		got = c
		return usecase.CreateSessionResult{Session: domain.Session{ID: "s1", ExternalID: c.ExternalID, Definition: domain.Definition{App: c.App, Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
			Roots: map[string]string{"root": "a1"}, Token: "minted-again", Existing: true}, nil
	})
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{"external_id":"ticket-77"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "ticket-77", got.ExternalID)
	body := decode(t, rec)
	assert.Equal(t, "s1", body["session_id"])
	assert.Equal(t, "ticket-77", body["external_id"])
	assert.Equal(t, "minted-again", body["token"])

	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{"external_id":"`+strings.Repeat("x", 300)+`"}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

// budget_micros on create sets the session's pool; the session read shows
// the pool and the spend beside each other, and the meter and caps they
// are read from.
func TestCreateSessionWithBudget(t *testing.T) {
	e := newEnv(t)
	var got usecase.CreateSessionCmd
	e.deps.CreateSession = createFn(func(_ context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		got = c
		return usecase.CreateSessionResult{Session: domain.Session{ID: "s1", Definition: domain.Definition{App: c.App, Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
			Roots: map[string]string{"root": "a1"}, Token: "minted"}, nil
	})
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{"budget_micros":2500}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.EqualValues(t, 2500, got.BudgetMicros)
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: domain.Session{
			ID:         "s1",
			Definition: domain.Definition{App: "demo", Release: "1.0.0", Params: json.RawMessage(`{"budget":{"session_micros":2500}}`)},
			Status:     domain.SessionRunning,
			CreatedAt:  t0,
			Meter:      domain.Meter{domain.CounterCostMicros: 40, domain.CounterSteps: 3},
			Caps:       domain.BudgetConfig{}.Caps(2500),
			Grants:     []domain.Grant{grant("alice", domain.ActionRead)},
		}}, nil
	})
	// spend is the operator's (contract change, live RPG third run N9: a
	// read grant's holder read it here); alice holds a read grant only
	tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead)
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	for _, f := range []string{`"budget_micros"`, `"spent_micros"`, `"meter"`, `"caps"`} {
		assert.NotContains(t, rec.Body.String(), f, "a reader who is no ledger reader reads no spend")
	}
	tok = e.token(t, "ops", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsReadAll)
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Session struct {
			BudgetMicros int64        `json:"budget_micros"`
			Meter        domain.Meter `json:"meter"`
			Caps         []domain.Cap `json:"caps"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.EqualValues(t, 2500, body.Session.BudgetMicros, "the pinned pool")
	assert.EqualValues(t, 40, body.Session.Meter.Get(domain.CounterCostMicros), "the meter's cost_micros")
	assert.EqualValues(t, 3, body.Session.Meter.Get(domain.CounterSteps), "every counter")
	assert.Equal(t, domain.BudgetConfig{}.Caps(2500), body.Session.Caps)

	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{"budget_micros":-5}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

func TestCreateSessionAuthenticatedOmitsEmptyToken(t *testing.T) {
	e := newEnv(t)
	var gotID domain.Identity
	e.deps.CreateSession = createFn(func(ctx context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		gotID = domain.IdentityFrom(ctx)
		return usecase.CreateSessionResult{Session: domain.Session{ID: "s1", Definition: domain.Definition{App: c.App}}, Roots: map[string]string{}}, nil
	})
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsCreate)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{}`, bearer(tok))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "alice", gotID.Subject)
	assert.Equal(t, domain.AudienceCustomer, gotID.Audience)
	assert.NotContains(t, decode(t, rec), "token")
}

func TestCreateSessionEmptyBodyAllowed(t *testing.T) {
	e := newEnv(t)
	e.deps.CreateSession = createFn(func(_ context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		return usecase.CreateSessionResult{Session: domain.Session{ID: "s1", Definition: domain.Definition{App: c.App}}}, nil
	})
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", nil)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

func TestCreateSessionBadJSON(t *testing.T) {
	e := newEnv(t)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{"params": [`)
	env := decodeErr(t, rec, http.StatusBadRequest)
	assert.Equal(t, domain.CodeInvalidParams, env.Code)
	require.NotEmpty(t, env.Details)
	assert.Equal(t, "body", env.Details[0].Field)
}

func TestCreateSessionParamsMustBeObject(t *testing.T) {
	e := newEnv(t)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{"params": "nope"}`)
	env := decodeErr(t, rec, http.StatusBadRequest)
	assert.Equal(t, domain.CodeInvalidParams, env.Code)
	require.NotEmpty(t, env.Details)
	assert.Equal(t, "params", env.Details[0].Field)
}

func TestBadTokenIs401(t *testing.T) {
	e := newEnv(t)
	for name, opt := range map[string]reqOpt{
		"garbage":      bearer("not.a.jwt"),
		"wrong scheme": header("Authorization", "Basic abc"),
		"expired": func(r *http.Request) {
			tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsCreate)
			e.clock.Advance(2 * time.Hour)
			r.Header.Set("Authorization", "Bearer "+tok)
		},
	} {
		t.Run(name, func(t *testing.T) {
			rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{}`, opt)
			env := decodeErr(t, rec, http.StatusUnauthorized)
			assert.Equal(t, domain.CodeUnauthenticated, env.Code)
			assert.Equal(t, "Bearer", rec.Header().Get("WWW-Authenticate"))
		})
	}
}

func TestMissingScopeIs403(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsCreate) // no sessions:read
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(tok))
	env := decodeErr(t, rec, http.StatusForbidden)
	assert.Equal(t, domain.CodeForbidden, env.Code)
	assert.Contains(t, env.Reason, domain.ScopeSessionsRead)
}

func TestAnonymousScopesAreConfigurable(t *testing.T) {
	e := newEnv(t)
	e.deps.AnonymousScopes = []string{} // nothing at all
	// the anonymous audience's scopes do not hold the route's: the route
	// does not support anonymous callers, so signing in is the answer (401);
	// a signed-in caller without the scope is forbidden (403).
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{}`)
	assert.Equal(t, domain.CodeUnauthenticated, decodeErr(t, rec, http.StatusUnauthorized).Code)
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead) // no sessions:create
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{}`, bearer(tok))
	assert.Equal(t, domain.CodeForbidden, decodeErr(t, rec, http.StatusForbidden).Code)
}

func TestGetSessionShape(t *testing.T) {
	e := newEnv(t)
	closed := t0.Add(time.Hour)
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		require.Equal(t, "s1", id)
		return usecase.GetSessionResult{
			Session: domain.Session{
				ID:         "s1",
				Definition: domain.Definition{App: "demo", Release: "2.0.0", Params: json.RawMessage(`{"x":1}`)},
				Status:     domain.SessionRunning,
				Labels:     map[string]string{"k": "v"},
				CreatedAt:  t0,
				Grants:     []domain.Grant{grant("alice", domain.ActionRead)},
			},
			Agents: []domain.Agent{
				{ID: "a1", SessionID: "s1", DefinitionURN: "demo:root:2", Status: domain.AgentRunning, State: json.RawMessage(`{"private":1}`), Projection: domain.ProjectAgent(domain.UpdateAgentState(nil, func(s *domain.AgentState) { s.Phase = "greeting" })), Epoch: 4, TurnCount: 3,
					Modules: map[string]json.RawMessage{"wake": []byte(`{}`), "http": []byte(`{"path":"/chat"}`)}, CreatedAt: t0},
				{ID: "a2", SessionID: "s1", ParentID: "a1", DefinitionURN: "demo:child:2", Status: domain.AgentClosed, Epoch: 1, CreatedAt: t0, ClosedAt: &closed},
			},
		}, nil
	})
	tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Session struct {
			ID        string            `json:"id"`
			App       string            `json:"app"`
			Release   string            `json:"release"`
			Status    string            `json:"status"`
			Labels    map[string]string `json:"labels"`
			Params    json.RawMessage   `json:"params"`
			CreatedAt time.Time         `json:"created_at"`
			ClosedAt  *time.Time        `json:"closed_at"`
			Grants    *json.RawMessage  `json:"grants"`
		} `json:"session"`
		Agents []struct {
			ID            string     `json:"id"`
			ParentID      string     `json:"parent_id"`
			DefinitionURN string     `json:"definition_urn"`
			Modules       []string   `json:"modules"`
			Status        string     `json:"status"`
			Phase         string     `json:"phase"`
			Epoch         int64      `json:"epoch"`
			TurnCount     int        `json:"turn_count"`
			CreatedAt     time.Time  `json:"created_at"`
			ClosedAt      *time.Time `json:"closed_at"`
		} `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	assert.Equal(t, "s1", body.Session.ID)
	assert.Equal(t, "demo", body.Session.App)
	assert.Equal(t, "2.0.0", body.Session.Release)
	assert.Equal(t, "running", body.Session.Status)
	assert.Equal(t, map[string]string{"k": "v"}, body.Session.Labels)
	assert.JSONEq(t, `{"x":1}`, string(body.Session.Params))
	assert.True(t, t0.Equal(body.Session.CreatedAt))
	assert.Nil(t, body.Session.ClosedAt)
	assert.Nil(t, body.Session.Grants, "grants are not exposed")

	require.Len(t, body.Agents, 2)
	a1, a2 := body.Agents[0], body.Agents[1]
	assert.Equal(t, "a1", a1.ID)
	assert.Equal(t, "", a1.ParentID)
	assert.Equal(t, "demo:root:2", a1.DefinitionURN)
	assert.Equal(t, []string{"http", "wake"}, a1.Modules, "module names only, sorted")
	assert.Equal(t, "running", a1.Status)
	assert.Equal(t, "greeting", a1.Phase)
	assert.EqualValues(t, 4, a1.Epoch)
	assert.Equal(t, 3, a1.TurnCount)
	assert.Equal(t, "a1", a2.ParentID)
	assert.Equal(t, "closed", a2.Status)
	require.NotNil(t, a2.ClosedAt)
	assert.True(t, closed.Equal(*a2.ClosedAt))
	assert.NotContains(t, rec.Body.String(), `"state"`, "agent state is never exposed")
}

// TestGetSessionMe checks the wire shape of session.me (model.md §4 "Participants"):
// present on a single-session read, carrying the caller's own view as the
// GetSession use case computed it (domain.Caller.View is tested on its own
// in domain and usecase; this only checks the JSON).
func TestGetSessionMe(t *testing.T) {
	e := newEnv(t)
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{
			Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
			Me: domain.CallerView{
				Participant: &domain.Participant{ID: "p1", Role: "staff", Subject: "alice", Audience: domain.AudienceEmployee, JoinedAt: t0},
				May:         domain.CallerMay{Post: true, Tail: true},
			},
		}, nil
	})
	tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Session struct {
			Me struct {
				Participant *struct {
					ID   string `json:"id"`
					Role string `json:"role"`
				} `json:"participant"`
				May struct {
					Post  bool `json:"post"`
					Tail  bool `json:"tail"`
					Grant bool `json:"grant"`
				} `json:"may"`
				Join []struct {
					Role string `json:"role"`
					How  string `json:"how"`
				} `json:"join"`
			} `json:"me"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	require.NotNil(t, body.Session.Me.Participant)
	assert.Equal(t, "p1", body.Session.Me.Participant.ID)
	assert.Equal(t, "staff", body.Session.Me.Participant.Role)
	assert.True(t, body.Session.Me.May.Post)
	assert.True(t, body.Session.Me.May.Tail)
	assert.False(t, body.Session.Me.May.Grant)
	assert.Empty(t, body.Session.Me.Join)

	// Not a participant, no grant: post is false and join is empty, not
	// omitted — the UI's "only participants and grant holders may post"
	// case needs join:[] to tell it there is no way in either.
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{
			Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
			Me:      domain.CallerView{},
		}, nil
	})
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	assert.Nil(t, body.Session.Me.Participant)
	assert.False(t, body.Session.Me.May.Post)
	assert.NotNil(t, body.Session.Me.Join, "join is an empty array, not null, with no way in")
	assert.Empty(t, body.Session.Me.Join)

	// A FindSessions listing never carries me.
	e.deps.FindSessions = findFn(func(_ context.Context, f domain.SessionFilter) ([]domain.Session, error) {
		return []domain.Session{{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}}, nil
	})
	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions", nil, bearer(e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), `"me"`, "a listing carries no me")
}

// TestGetSessionRoles checks the wire shape of session.roles: present on a
// single-session read, one entry per role the use case joined
// (domain.SessionRoles is tested on its own in domain and usecase; this
// only checks the JSON), never on a FindSessions listing.
func TestGetSessionRoles(t *testing.T) {
	e := newEnv(t)
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{
			Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
			Roles: map[string]domain.SessionRole{
				"customer": {Max: 1, Principal: true, Join: domain.ParticipantJoinSelf, Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)}},
				"staff":    {Max: 2, Join: domain.ParticipantJoinInvite, Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAttr("groups", "staff")}},
				"observer": {Max: 2, Join: domain.ParticipantJoinSelf, Admits: []domain.Admit{}},
			},
		}, nil
	})
	tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Session struct {
			Roles map[string]struct {
				Max       int    `json:"max"`
				Principal bool   `json:"principal"`
				Join      string `json:"join"`
				Admits    []any  `json:"admits"`
			} `json:"roles"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	require.Len(t, body.Session.Roles, 3)
	assert.Equal(t, 1, body.Session.Roles["customer"].Max)
	assert.True(t, body.Session.Roles["customer"].Principal)
	assert.Equal(t, "self", body.Session.Roles["customer"].Join)
	assert.Equal(t, []any{"anonymous", "customer"}, body.Session.Roles["customer"].Admits)
	assert.False(t, body.Session.Roles["staff"].Principal)
	assert.Equal(t, "invite", body.Session.Roles["staff"].Join)
	assert.Equal(t, []any{"employee", map[string]any{"attrs": map[string]any{"groups": "staff"}}}, body.Session.Roles["staff"].Admits,
		"an audience entry is a string, an attribute entry {attr, value}")
	assert.NotNil(t, body.Session.Roles["observer"].Admits, "empty, not null, when the role admits none")
	assert.Empty(t, body.Session.Roles["observer"].Admits)

	// A FindSessions listing never carries roles.
	e.deps.FindSessions = findFn(func(_ context.Context, f domain.SessionFilter) ([]domain.Session, error) {
		return []domain.Session{{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}}, nil
	})
	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions", nil, bearer(e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), `"roles"`, "a listing carries no roles")
}

func TestFindSessionsQuery(t *testing.T) {
	e := newEnv(t)
	var got domain.SessionFilter
	e.deps.FindSessions = findFn(func(_ context.Context, f domain.SessionFilter) ([]domain.Session, error) {
		got = f
		return []domain.Session{{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0", Revision: 2, Params: json.RawMessage(`{"secret":true}`)}, Status: domain.SessionRunning, Labels: map[string]string{"channel": "web"},
			Grants: []domain.Grant{grant("alice", domain.ActionRead)}, CreatedAt: t0}}, nil
	})
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/sessions?app=care&status=running&label=channel=web&label=tenant=acme&limit=5", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, domain.SessionFilter{App: "care", Status: domain.SessionRunning, Labels: map[string]string{"channel": "web", "tenant": "acme"}, Limit: 5}, got)
	assert.JSONEq(t, `{"sessions":[{"id":"s1","app":"care","release":"1.0.0","revision":2,"status":"running","kind":"live","labels":{"channel":"web"},"created_at":"2026-09-13T12:00:00Z"}],"next":""}`, rec.Body.String(),
		"a listing carries neither params nor grants")

	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions?label=nope", nil, bearer(tok))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions?limit=x", nil, bearer(tok))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	// an operator's view: the sessions read scope is not enough
	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions", nil, bearer(e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

// The listing pages by a keyset (domain.SessionFilter.After): a full page
// carries next, the cursor of its last row, which after hands back to the
// store as that row's creation time and id; a short page carries "".
func TestFindSessionsPagesByCursor(t *testing.T) {
	e := newEnv(t)
	var got domain.SessionFilter
	e.deps.FindSessions = findFn(func(_ context.Context, f domain.SessionFilter) ([]domain.Session, error) {
		got = f
		rows := []domain.Session{
			{ID: "care.b", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
			{ID: "care.a", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
		}
		if f.After != nil {
			return rows[1:], nil
		}
		return rows, nil
	})
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/sessions?limit=2", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var page struct{ Next string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	require.NotEmpty(t, page.Next, "a full page says where the next starts")
	assert.Nil(t, got.After)

	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions?limit=2&after="+page.Next, nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotNil(t, got.After)
	assert.Equal(t, domain.SessionCursor{CreatedAt: t0, ID: "care.a"}, *got.After, "the cursor is the last row's creation time and id")
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	assert.Empty(t, page.Next, "a short page is the last")

	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions?after=nope", nil, bearer(tok))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"after"`)
}

// The partition (model.md §2): a filter on the listing, a field on every
// session shape that is in one.
func TestFindSessionsByPartition(t *testing.T) {
	e := newEnv(t)
	var got domain.SessionFilter
	e.deps.FindSessions = findFn(func(_ context.Context, f domain.SessionFilter) ([]domain.Session, error) {
		got = f
		return []domain.Session{{ID: "s1", Definition: domain.Definition{App: "rpg", Release: "1.0.0", Partition: "ashfall"}, Status: domain.SessionRunning, CreatedAt: t0}}, nil
	})
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/sessions?app=rpg&partition=ashfall", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, domain.SessionFilter{App: "rpg", Partition: "ashfall"}, got)
	assert.JSONEq(t, `{"sessions":[{"id":"s1","app":"rpg","release":"1.0.0","status":"running","kind":"live","labels":{},"partition":"ashfall","created_at":"2026-09-13T12:00:00Z"}],"next":""}`, rec.Body.String())
}

func TestReadCostsShape(t *testing.T) {
	e := newEnv(t)
	e.deps.ReadCosts = costsFn(func(_ context.Context, id string) (usecase.ReadCostsResult, error) {
		require.Equal(t, "s1", id)
		return usecase.ReadCostsResult{SessionID: "s1", SpentMicros: 1320, UnpricedCalls: 1, BudgetMicros: 5000, Mode: domain.BudgetNormal, OnExhausted: domain.OnExhaustedRefuse,
			CapLines: []domain.CapLine{{Kind: domain.CapLineMoney, Counter: domain.CounterCostMicros, Limit: 5000, Used: 1320, Soft: 4000, WrapUp: 4750, Thresholds: []domain.Threshold{{At: 5000, Action: domain.CapRefuse}}}}, Agents: []usecase.AgentCost{
				{AgentID: "root", DefinitionURN: "care:front:1", Definition: "front", Share: 0.75, Path: "/root", Own: usecase.Spend{LLMMicros: 1000, Calls: 1}, Inclusive: usecase.Spend{LLMMicros: 1300, ToolMicros: 20, Calls: 3, Unpriced: 1}},
				{AgentID: "child", ParentID: "root", DefinitionURN: "care:researcher:1", Definition: "researcher", Share: 0.25, Path: "/root/child", Own: usecase.Spend{LLMMicros: 300, ToolMicros: 20, Calls: 2, Unpriced: 1}, Inclusive: usecase.Spend{LLMMicros: 300, ToolMicros: 20, Calls: 2, Unpriced: 1}},
			}}, nil
	})
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeSessionsReadAll)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/costs", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{
	  "session_id": "s1", "spent_micros": 1320, "unpriced_calls": 1, "budget_micros": 5000, "mode": "normal", "on_exhausted": "refuse",
	  "cap_lines": [{"kind": "money", "counter": "cost_micros", "limit": 5000, "used": 1320, "soft": 4000, "wrap_up": 4750, "thresholds": [{"at": 5000, "action": "refuse"}]}],
	  "agents": [
	    {"id": "root", "definition_urn": "care:front:1", "definition": "front", "share": 0.75,
	     "own": {"llm_micros": 1000, "tool_micros": 0, "total_micros": 1000, "calls": 1, "unpriced_calls": 0},
	     "inclusive": {"llm_micros": 1300, "tool_micros": 20, "total_micros": 1320, "calls": 3, "unpriced_calls": 1}},
	    {"id": "child", "parent_id": "root", "definition_urn": "care:researcher:1", "definition": "researcher", "share": 0.25,
	     "own": {"llm_micros": 300, "tool_micros": 20, "total_micros": 320, "calls": 2, "unpriced_calls": 1},
	     "inclusive": {"llm_micros": 300, "tool_micros": 20, "total_micros": 320, "calls": 2, "unpriced_calls": 1}}
	  ]}`, rec.Body.String(), "unpriced_calls: a spend of nothing priced is unknown, not free (tasks 30e)")

	// costs are the operator's (live RPG rerun N5): a participant holding the
	// session read scope, a player at the table, is refused
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/costs", nil, bearer(e.token(t, "ana", domain.Audience("player"), domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/costs", nil, bearer(e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/costs", nil, bearer(e.token(t, "alice", domain.AudienceEmployee)))
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func TestGetExchangeAnswersTheRecordAsStored(t *testing.T) {
	e := newEnv(t)
	at := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	e.deps.GetExchange = exchangeFn(func(_ context.Context, q exchangeQuery) (domain.Exchange, error) {
		if q.Ref != "art_1" {
			return domain.Exchange{}, domain.NotFound("artifact", q.SessionID+"/"+q.Ref)
		}
		require.Equal(t, "s1", q.SessionID)
		return domain.Exchange{V: 1, Ref: "art_1", At: at, SessionID: "s1", AgentID: "a1", DefinitionURN: "care:front:1", Epoch: 3, Call: 1,
			Purpose: "generate", Served: &domain.Served{Provider: "chat", Model: "m"},
			Request:  json.RawMessage(`{"instructions":"x","items":[],"stream":false}`),
			Response: json.RawMessage(`{"items":[],"text":"hi"}`), Usage: &domain.Usage{Input: 3, Output: 1}, LatencyMS: 12}, nil
	})
	tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsReadAll)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/exchanges/art_1", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{
	  "v": 1, "ref": "art_1", "at": "2026-10-01T12:00:00Z", "session_id": "s1", "agent_id": "a1", "definition_urn": "care:front:1",
	  "epoch": 3, "step": 0, "call": 1, "purpose": "generate", "served": {"provider": "chat", "model": "m", "rank": 0},
	  "request": {"instructions": "x", "items": [], "stream": false},
	  "response": {"items": [], "text": "hi"},
	  "usage": {"input": 3, "output": 1, "cache_read": 0, "cache_write": 0, "reasoning": 0},
	  "latency_ms": 12, "streamed": false}`, rec.Body.String())

	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/exchanges/art_missing", nil, bearer(tok))
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	assert.Equal(t, "not_found.artifact", decode(t, rec)["code"])

	// the read scope gates it like any session read
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/exchanges/art_1", nil, bearer(e.token(t, "alice", domain.AudienceEmployee)))
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// a node without the use case says so
	e.deps.GetExchange = nil
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/exchanges/art_1", nil, bearer(tok))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
}

func TestTerminateSession(t *testing.T) {
	e := newEnv(t)
	var got terminateCmd
	e.deps.TerminateSession = terminateFn(func(_ context.Context, c terminateCmd) (usecase.TerminateSessionResult, error) {
		got = c
		return usecase.TerminateSessionResult{Terminated: 2}, nil
	})
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite)
	rec := do(t, e.handler(), http.MethodDelete, "/v1/apps/demo/sessions/s1", nil, bearer(tok))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, "s1", got.SessionID)
	assert.EqualValues(t, 2, decode(t, rec)["terminated"])
}

// ---- messages ---------------------------------------------------------------

func TestPostMessagePropagatesTraceparent(t *testing.T) {
	e := newEnv(t)
	var got postCmd
	var gotID domain.Identity
	e.deps.PostMessage = postFn(func(ctx context.Context, c postCmd) (usecase.PostMessageResult, error) {
		got, gotID = c, domain.IdentityFrom(ctx)
		return usecase.PostMessageResult{MessageID: "m1", Seq: 42}, nil
	})
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/messages",
		`{"kind":"client_event","payload":{"text":"hi"}}`, bearer(tok), header("traceparent", traceparent))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, "s1", got.SessionID)
	assert.Equal(t, "a1", got.AgentID)
	assert.Equal(t, domain.KindClientEvent, got.Kind)
	assert.JSONEq(t, `{"text":"hi"}`, string(got.Payload))
	assert.Equal(t, traceparent, got.TraceContext)
	assert.Equal(t, "alice", gotID.Subject)

	body := decode(t, rec)
	assert.Equal(t, "m1", body["message_id"])
	assert.EqualValues(t, 42, body["seq"])
}

func TestPostMessageWithoutTraceparentCarriesServerSpan(t *testing.T) {
	e := newEnv(t)
	var got postCmd
	e.deps.PostMessage = postFn(func(_ context.Context, c postCmd) (usecase.PostMessageResult, error) {
		got = c
		return usecase.PostMessageResult{MessageID: "m1", Seq: 1}, nil
	})
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/messages", `{"payload":{}}`, bearer(tok))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, "", string(got.Kind), "kind defaulting is the use case's job")
	assert.True(t, strings.HasPrefix(got.TraceContext, "00-"), "server span becomes the trace context: %q", got.TraceContext)
}

func TestPostMessageShapeErrors(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite)
	for name, tc := range map[string]struct{ body, field string }{
		"missing payload":    {`{"kind":"user_msg"}`, "payload"},
		"payload not object": {`{"payload":"text"}`, "payload"},
		"not json":           {`nope`, "body"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/messages", tc.body, bearer(tok))
			env := decodeErr(t, rec, http.StatusBadRequest)
			assert.Equal(t, domain.CodeInvalidParams, env.Code)
			require.NotEmpty(t, env.Details)
			assert.Equal(t, tc.field, env.Details[0].Field)
		})
	}
}

// ---- error mapping ------------------------------------------------------------

func TestErrorEnvelopeMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"invalid", domain.Invalid("bad", domain.FieldDetail("x", "required", "x required")), 400, "req.invalid.params"},
		{"unsupported mime", domain.New(domain.CodeUnsupportedMime, "nope"), 415, "req.invalid.unsupported_mime"},
		{"unauthenticated", domain.Unauthenticated("who"), 401, "auth.unauthenticated"},
		{"forbidden", domain.Forbidden("no"), 403, "auth.forbidden"},
		{"not found", domain.NotFound("session", "s1"), 404, "not_found.session"},
		{"conflict", domain.Conflict(domain.CodeSessionClosing, "closing"), 409, "conflict.session_closing"},
		{"unavailable", domain.Unavailable("db", errors.New("down")), 503, "unavailable"},
		{"limit budget", domain.LimitBudget("the month's budget is spent"), 402, "limit.budget"},
		{"limit rate", domain.LimitRate("too many requests"), 429, "limit.rate"},
		{"limit other", domain.New("limit.something", "x"), 429, "limit.something"},
		{"internal", domain.Internal("oops", errors.New("secret detail")), 500, "internal"},
		{"plain error", errors.New("secret detail"), 500, "internal"},
		{"wrapped", errors.Join(errors.New("ctx"), domain.NotFound("agent", "a1")), 404, "not_found.agent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.deps.GetSession = getFn(func(context.Context, string) (usecase.GetSessionResult, error) {
				return usecase.GetSessionResult{}, tc.err
			})
			tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead)
			rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(tok), header("traceparent", traceparent))
			env := decodeErr(t, rec, tc.status)
			assert.Equal(t, tc.code, env.Code)
			assert.Equal(t, "0af7651916cd43dd8448eb211c80319c", env.TraceID, "trace id comes from the active span")
			assert.NotContains(t, env.Reason, "secret detail", "causes never leak")
			assert.NotContains(t, rec.Body.String(), "secret detail", "causes never leak")
			assert.Equal(t, domain.IsRetryable(tc.err), env.Retryable)
			if de := domain.As(tc.err); de != nil && de.Code != domain.CodeInternal {
				assert.Equal(t, de.Reason, env.Reason)
				if len(de.Details) > 0 {
					assert.Equal(t, de.Details, env.Details)
				}
			} else {
				assert.NotEmpty(t, env.Reason)
			}
			assert.NotNil(t, env.Details, "details is a list, never null")
		})
	}
}

func TestPanicIs500Envelope(t *testing.T) {
	e := newEnv(t)
	e.deps.GetSession = getFn(func(context.Context, string) (usecase.GetSessionResult, error) { panic("boom") })
	tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(tok))
	env := decodeErr(t, rec, http.StatusInternalServerError)
	assert.Equal(t, domain.CodeInternal, env.Code)
	assert.NotContains(t, rec.Body.String(), "boom")
}

func TestTraceIDEmptyWithoutSpan(t *testing.T) {
	e := newEnv(t)
	e.deps.Tracer = nil                 // falls back to a no-op tracer: no trace id to report
	e.deps.AnonymousScopes = []string{} // so the bare request stops at the scope check
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil)
	env := decodeErr(t, rec, http.StatusUnauthorized)
	assert.Equal(t, "", env.TraceID)
}

// ---- artifacts ------------------------------------------------------------------

func TestArtifactRoundTrip(t *testing.T) {
	e := newEnv(t)
	e.seedUploadSession(t, "s1", grant("alice", domain.ActionPost, domain.ActionRead))
	h := e.handler()
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)

	rec := do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/artifacts", []byte("hello"), bearer(tok), header("Content-Type", "text/plain; charset=utf-8"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	body := decode(t, rec)
	ref, _ := body["ref"].(string)
	assert.Equal(t, domain.ArtifactRef([]byte("hello")), ref)
	assert.Equal(t, "text/plain", body["mime"])
	assert.EqualValues(t, 5, body["bytes"])

	got, err := e.arts.Stat(ctx, "s1", ref)
	require.NoError(t, err)
	assert.Equal(t, "alice", got.CreatedBy)
	assert.Equal(t, t0, got.CreatedAt)

	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/artifacts/"+ref, nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "hello", rec.Body.String())
	assert.Equal(t, "text/plain", rec.Header().Get("Content-Type"))
	assert.Equal(t, "5", rec.Header().Get("Content-Length"))
}

func TestArtifactAccessRules(t *testing.T) {
	e := newEnv(t)
	e.deps.Callers = usecase.Callers{Coord: e.coord} // an unknown session is not found
	e.seedUploadSession(t, "s1", grant("alice", domain.ActionPost, domain.ActionRead), grant("reader", domain.ActionRead), grant("poster", domain.ActionPost, domain.ActionRead))
	h := e.handler()
	alice := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)
	bob := e.token(t, "bob", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)
	reader := e.token(t, "reader", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)

	t.Run("no upload grant", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/artifacts", []byte("x"), bearer(reader), header("Content-Type", "text/plain"))
		assert.Equal(t, domain.CodeForbidden, decodeErr(t, rec, http.StatusForbidden).Code)
	})
	t.Run("posting is not uploading", func(t *testing.T) {
		poster := e.token(t, "poster", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)
		rec := do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/artifacts", []byte("x"), bearer(poster), header("Content-Type", "text/plain"))
		env := decodeErr(t, rec, http.StatusForbidden)
		assert.Equal(t, domain.CodeForbidden, env.Code)
		assert.Contains(t, env.Reason, "session.upload", "the refusal names the missing grant")
	})
	t.Run("unknown session", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, "/v1/apps/demo/sessions/nope/artifacts", []byte("x"), bearer(alice), header("Content-Type", "text/plain"))
		assert.Equal(t, "not_found.session", decodeErr(t, rec, http.StatusNotFound).Code)
	})
	t.Run("missing content type", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/apps/demo/sessions/s1/artifacts", strings.NewReader("x"))
		req.Header.Set("Authorization", "Bearer "+alice)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		env := decodeErr(t, rec, http.StatusBadRequest)
		require.NotEmpty(t, env.Details)
		assert.Equal(t, "content_type", env.Details[0].Field)
	})
	t.Run("empty body", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/artifacts", []byte{}, bearer(alice), header("Content-Type", "text/plain"))
		decodeErr(t, rec, http.StatusBadRequest)
	})
	t.Run("too large", func(t *testing.T) {
		small := newEnv(t)
		small.seedUploadSession(t, "s1", grant("alice", domain.ActionPost))
		small.deps.MaxArtifactBytes = 4
		rec := do(t, small.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/artifacts", []byte("hello"), bearer(alice), header("Content-Type", "text/plain"))
		env := decodeErr(t, rec, http.StatusRequestEntityTooLarge)
		assert.True(t, domain.HasCode(domain.New(env.Code, ""), "req.invalid"), env.Code)
	})
	t.Run("no read grant", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/artifacts", []byte("x"), bearer(alice), header("Content-Type", "text/plain"))
		require.Equal(t, http.StatusCreated, rec.Code)
		ref := decode(t, rec)["ref"].(string)
		rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/artifacts/"+ref, nil, bearer(bob))
		decodeErr(t, rec, http.StatusForbidden)
	})
	t.Run("unknown ref", func(t *testing.T) {
		rec := do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/artifacts/art_nope", nil, bearer(alice))
		assert.Equal(t, "not_found.artifact", decodeErr(t, rec, http.StatusNotFound).Code)
	})
}

// ---- SSE ------------------------------------------------------------------------

// sseClient opens the events stream against a live server and yields frames.
type sseClient struct {
	resp   *http.Response
	frames chan string
}

func openSSE(t *testing.T, srv *httptest.Server, path, tok string) *sseClient {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+path, nil)
	require.NoError(t, err)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	c := &sseClient{resp: resp, frames: make(chan string, 64)}
	go func() {
		defer close(c.frames)
		sc := bufio.NewScanner(resp.Body)
		var frame []string
		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				if len(frame) > 0 {
					c.frames <- strings.Join(frame, "\n")
					frame = nil
				}
				continue
			}
			frame = append(frame, line)
		}
	}()
	return c
}

func (c *sseClient) next(t *testing.T) string {
	t.Helper()
	select {
	case f, ok := <-c.frames:
		require.True(t, ok, "stream closed")
		return f
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for an SSE frame")
		return ""
	}
}

func sseEnv(t *testing.T) (*env, *httptest.Server, string) {
	t.Helper()
	e := newEnv(t)
	e.seedSession(t, "s1", grant("alice", domain.ActionTail))
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	return e, srv, e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)
}

// armed waits until the tail's blocking read waits on key (the memory
// store's Waiting). A tail reads an agent's live stream from its last entry
// as of the moment its read is armed, so a delta appended before that is
// rightly never sent; a test that expects the delta appends after the
// arming, never after a pause (CI, 2026-11-08: the append raced the first
// read and the frame never came).
func armed(t *testing.T, e *env, key domain.Key) {
	t.Helper()
	select {
	case <-e.eph.Waiting(key):
	case <-time.After(10 * time.Second):
		t.Fatalf("the tail never armed its read on %s", key)
	}
}

func TestSSEStreamsOutboxAndDeltas(t *testing.T) {
	e, srv, tok := sseEnv(t)
	c := openSSE(t, srv, "/v1/apps/demo/sessions/s1/agents/s1-a1/events", tok)
	require.Equal(t, http.StatusOK, c.resp.StatusCode)
	assert.Equal(t, "text/event-stream", c.resp.Header.Get("Content-Type"))
	assert.Equal(t, "no-cache", c.resp.Header.Get("Cache-Control"))
	// nothing is sent before the first append: the next frame is that append's

	outbox := domain.OutboxStreamKey("s1", "s1-a1")
	deltas := domain.DeltaStreamKey("s1", "s1-a1")
	armed(t, e, deltas)
	_, err := e.eph.AppendStream(ctx, deltas, nil, map[string]string{domain.StreamFieldText: "hel"}, domain.AppendOpts{}, e.clock.Now())
	require.NoError(t, err)
	assert.Equal(t, "event: delta\ndata: {\"text\":\"hel\"}", c.next(t))

	_, err = e.eph.AppendStream(ctx, outbox, &domain.StreamID{Major: 1, Minor: 0},
		domain.OutboxFields(domain.OutboxEvent{Kind: "reply", Payload: []byte(`{"text":"hello"}`)}), domain.AppendOpts{}, e.clock.Now())
	require.NoError(t, err)
	assert.Equal(t, "event: reply\nid: 1-0\ndata: {\"text\":\"hello\"}", c.next(t))

	// Deltas appended between reads are not lost.
	_, err = e.eph.AppendStream(ctx, deltas, nil, map[string]string{domain.StreamFieldText: "lo"}, domain.AppendOpts{}, e.clock.Now().Add(time.Millisecond))
	require.NoError(t, err)
	assert.Equal(t, "event: delta\ndata: {\"text\":\"lo\"}", c.next(t))

	_, err = e.eph.AppendStream(ctx, outbox, &domain.StreamID{Major: 1, Minor: 1},
		domain.OutboxFields(domain.OutboxEvent{Kind: "status", Payload: []byte(`{"phase":"done"}`)}), domain.AppendOpts{}, e.clock.Now())
	require.NoError(t, err)
	assert.Equal(t, "event: status\nid: 1-1\ndata: {\"phase\":\"done\"}", c.next(t))
}

// A tool's progress frame rides the agent's live stream and reaches a tail
// as its own event, tool_progress, with no id: like a delta it is never
// replayed.
func TestSSEDeliversToolProgress(t *testing.T) {
	e, srv, tok := sseEnv(t)
	c := openSSE(t, srv, "/v1/apps/demo/sessions/s1/agents/s1-a1/events", tok)
	require.Equal(t, http.StatusOK, c.resp.StatusCode)
	// nothing is sent before the append: the next frame is its
	armed(t, e, domain.DeltaStreamKey("s1", "s1-a1"))
	_, err := e.eph.AppendStream(ctx, domain.DeltaStreamKey("s1", "s1-a1"), nil, map[string]string{
		domain.StreamFieldKind: domain.StreamKindToolProgress, domain.StreamFieldPayload: `{"call_id":"c1","tool":"search","text":"searching…"}`, domain.StreamFieldEpoch: "3",
	}, domain.AppendOpts{}, e.clock.Now())
	require.NoError(t, err)
	assert.Equal(t, "event: tool_progress\ndata: {\"call_id\":\"c1\",\"tool\":\"search\",\"text\":\"searching…\"}", c.next(t))
}

// A tail resumes strictly after its cursor. A cursor below the stream's
// window is healed from the store (tail_events_test.go); this store holds
// no rows and these entries name no previous row, so nothing is missing
// that anything could supply or report, and no gap frame is sent (the gap
// frame is only for rows an entry's prev names that the store cannot
// supply).
func TestSSEResumesFromCursor(t *testing.T) {
	e, srv, tok := sseEnv(t)
	outbox := domain.OutboxStreamKey("s1", "s1-a1")
	for i := 0; i < 3; i++ {
		_, err := e.eph.AppendStream(ctx, outbox, &domain.StreamID{Major: 1, Minor: int64(i)},
			domain.OutboxFields(domain.OutboxEvent{Kind: "reply", Payload: []byte(`{"i":` + string(rune('0'+i)) + `}`)}), domain.AppendOpts{MaxLen: 2}, e.clock.Now())
		require.NoError(t, err)
	}
	// Window is now [1-1, 1-2]; a cursor before the window gets everything
	// still retained.
	c := openSSE(t, srv, "/v1/apps/demo/sessions/s1/agents/s1-a1/events?cursor=0-5", tok)
	require.Equal(t, http.StatusOK, c.resp.StatusCode)
	assert.Equal(t, "event: reply\nid: 1-1\ndata: {\"i\":1}", c.next(t))
	assert.Equal(t, "event: reply\nid: 1-2\ndata: {\"i\":2}", c.next(t))

	// A cursor inside the window resumes silently.
	c2 := openSSE(t, srv, "/v1/apps/demo/sessions/s1/agents/s1-a1/events?cursor=1-1", tok)
	assert.Equal(t, "event: reply\nid: 1-2\ndata: {\"i\":2}", c2.next(t))

	// Nothing more came on either after the replay: a later reply is the
	// next frame on both (a sentinel, not a pause).
	_, err := e.eph.AppendStream(ctx, outbox, &domain.StreamID{Major: 1, Minor: 3},
		domain.OutboxFields(domain.OutboxEvent{Kind: "reply", Payload: []byte(`{"i":3}`)}), domain.AppendOpts{}, e.clock.Now())
	require.NoError(t, err)
	assert.Equal(t, "event: reply\nid: 1-3\ndata: {\"i\":3}", c.next(t))
	assert.Equal(t, "event: reply\nid: 1-3\ndata: {\"i\":3}", c2.next(t))

	// No cursor: replay from the beginning of what is retained, no gap.
	c3 := openSSE(t, srv, "/v1/apps/demo/sessions/s1/agents/s1-a1/events", tok)
	assert.Equal(t, "event: reply\nid: 1-1\ndata: {\"i\":1}", c3.next(t))
}

func TestSSEPing(t *testing.T) {
	e := newEnv(t)
	e.seedSession(t, "s1", grant("alice", domain.ActionTail))
	e.deps.PingInterval = 10 * time.Millisecond
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)
	c := openSSE(t, srv, "/v1/apps/demo/sessions/s1/agents/s1-a1/events", tok)
	assert.Equal(t, ": ping", c.next(t))
}

func TestSSEEndsWhenClientDisconnects(t *testing.T) {
	e := newEnv(t)
	e.seedSession(t, "s1", grant("alice", domain.ActionTail))
	done := make(chan struct{})
	e.deps.Logger = slog.New(slog.DiscardHandler)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.handler().ServeHTTP(w, r)
		close(done)
	}))
	t.Cleanup(srv.Close)
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)
	c := openSSE(t, srv, "/v1/apps/demo/sessions/s1/agents/s1-a1/events", tok)
	require.Equal(t, http.StatusOK, c.resp.StatusCode)
	require.NoError(t, c.resp.Body.Close())
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("handler did not return after client disconnect")
	}
}

func TestSSERejections(t *testing.T) {
	e := newEnv(t)
	e.seedSession(t, "s1", grant("alice", domain.ActionTail))
	e.seedSession(t, "s2", grant("alice", domain.ActionTail))
	h := e.handler()
	alice := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)
	bob := e.token(t, "bob", domain.AudienceCustomer, domain.ScopeSessionsRead)
	for name, tc := range map[string]struct {
		path   string
		tok    string
		status int
		field  string
	}{
		"unknown session":        {"/v1/apps/demo/sessions/nope/agents/s1-a1/events", alice, 404, ""},
		"unknown agent":          {"/v1/apps/demo/sessions/s1/agents/nope/events", alice, 404, ""},
		"agent of other session": {"/v1/apps/demo/sessions/s1/agents/s2-a1/events", alice, 404, ""},
		"no tail grant":          {"/v1/apps/demo/sessions/s1/agents/s1-a1/events", bob, 403, ""},
		"bad cursor":             {"/v1/apps/demo/sessions/s1/agents/s1-a1/events?cursor=abc", alice, 400, "cursor"},
		"no scope":               {"/v1/apps/demo/sessions/s1/agents/s1-a1/events", e.token(t, "alice", domain.AudienceCustomer), 403, ""},
	} {
		t.Run(name, func(t *testing.T) {
			rec := do(t, h, http.MethodGet, tc.path, nil, bearer(tc.tok))
			env := decodeErr(t, rec, tc.status)
			if tc.field != "" {
				require.NotEmpty(t, env.Details)
				assert.Equal(t, tc.field, env.Details[0].Field)
			}
		})
	}
}

// A request's span says whether its caller's credential was verified, which
// the fleet's trace store reads (telemetry.TraceFilter): an authenticated
// caller's refusal carries it true, and a request refused before any identity
// was resolved carries none, so it is never kept as an authenticated one.
func TestRequestSpanSaysWhetherTheCallerWasAuthenticated(t *testing.T) {
	e := newEnv(t)
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: domain.Session{ID: id}}, nil
	})
	h := e.handler()
	reader := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeAdminRead)
	const authedTrace, bareTrace = "0af7651916cd43dd8448eb211c80319c", "1af7651916cd43dd8448eb211c80319c"
	tp := func(trace string) string { return "00-" + trace + "-b7ad6b7169203331-01" }

	rec := do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/agents/nope/events", nil, bearer(e.token(t, "alice", domain.AudienceCustomer)), header("traceparent", tp(authedTrace)))
	require.GreaterOrEqual(t, rec.Code, 400, rec.Body.String())
	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer("not-a-token"), header("traceparent", tp(bareTrace)))
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())

	const anonTrace = "2af7651916cd43dd8448eb211c80319c"
	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1", nil, header("traceparent", tp(anonTrace)))
	require.Equal(t, http.StatusOK, rec.Code, "no credential is anonymity, which this route admits")

	span := func(trace string) map[string]string {
		rec := do(t, h, http.MethodGet, "/v1/admin/traces?trace_id="+trace, nil, bearer(reader))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Spans []struct {
				Attributes map[string]string `json:"attributes"`
			} `json:"spans"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.NotEmpty(t, body.Spans)
		return body.Spans[0].Attributes
	}
	a := span(authedTrace)
	assert.Equal(t, "true", a[string(telemetry.KeyIdentityAuthenticated)])
	assert.Equal(t, "false", span(anonTrace)[string(telemetry.KeyIdentityAuthenticated)], "anonymity is not authenticated")
	b := span(bareTrace)
	assert.Equal(t, "401", b[string(telemetry.KeyHTTPResponseStatus)])
	assert.Empty(t, b[string(telemetry.KeyIdentityAuthenticated)], "a bad credential is refused before any identity was resolved")

	// a public route reads a bad credential as none: anonymous, never stamped authenticated
	const publicBadTrace = "3af7651916cd43dd8448eb211c80319c"
	rec = do(t, h, http.MethodGet, "/v1/capabilities", nil, bearer("not-a-token"), header("traceparent", tp(publicBadTrace)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "false", span(publicBadTrace)[string(telemetry.KeyIdentityAuthenticated)], "a bad credential on a public route is not authenticated")

	// an anonymous participant's minted session token is a credential the node verified: authenticated, a stated choice
	const mintedTrace = "4af7651916cd43dd8448eb211c80319c"
	minted := e.token(t, "anon-1", domain.AudienceAnonymous, domain.ScopeSessionsRead)
	do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(minted), header("traceparent", tp(mintedTrace)))
	assert.Equal(t, "true", span(mintedTrace)[string(telemetry.KeyIdentityAuthenticated)], "a minted session token was verified")
}

// ---- admin ----------------------------------------------------------------------

func TestAdminTraces(t *testing.T) {
	e := newEnv(t)
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: domain.Session{ID: id}}, nil
	})
	h := e.handler()
	reader := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeAdminRead)

	// Produce a server span under a known trace id.
	rec := do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(reader), header("traceparent", traceparent))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = do(t, h, http.MethodGet, "/v1/admin/traces?trace_id=0af7651916cd43dd8448eb211c80319c", nil, bearer(reader))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Spans []struct {
			TraceID    string            `json:"trace_id"`
			SpanID     string            `json:"span_id"`
			ParentID   string            `json:"parent_id"`
			Name       string            `json:"name"`
			Start      time.Time         `json:"start"`
			End        time.Time         `json:"end"`
			Status     string            `json:"status"`
			Attributes map[string]string `json:"attributes"`
		} `json:"spans"`
		Logs []any `json:"logs"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	require.NotEmpty(t, body.Spans)
	sp := body.Spans[0]
	assert.Equal(t, "0af7651916cd43dd8448eb211c80319c", sp.TraceID)
	assert.Equal(t, "arbor.http.sessions.get", sp.Name)
	assert.Equal(t, "b7ad6b7169203331", sp.ParentID, "server span is a child of the incoming span")
	assert.Equal(t, "s1", sp.Attributes[string(telemetry.KeySessionID)])
	assert.Equal(t, "emp", sp.Attributes[string(telemetry.KeyIdentity)])
	assert.Equal(t, "true", sp.Attributes[string(telemetry.KeyIdentityAuthenticated)], "a verified credential")
	assert.NotNil(t, body.Logs, "logs is a list, never null")

	t.Run("by session id", func(t *testing.T) {
		rec := do(t, h, http.MethodGet, "/v1/admin/traces?session_id=s1", nil, bearer(reader))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "arbor.http.sessions.get")
	})
	t.Run("by agent id with no spans", func(t *testing.T) {
		rec := do(t, h, http.MethodGet, "/v1/admin/traces?agent_id=nope", nil, bearer(reader))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.JSONEq(t, `{"spans":[],"logs":[]}`, rec.Body.String())
	})
	t.Run("no filter", func(t *testing.T) {
		rec := do(t, h, http.MethodGet, "/v1/admin/traces", nil, bearer(reader))
		decodeErr(t, rec, http.StatusBadRequest)
	})
	t.Run("wrong scope", func(t *testing.T) {
		rec := do(t, h, http.MethodGet, "/v1/admin/traces?trace_id=x", nil, bearer(e.token(t, "x", domain.AudienceCustomer, domain.ScopeSessionsRead)))
		decodeErr(t, rec, http.StatusForbidden)
	})
	t.Run("telemetry unavailable", func(t *testing.T) {
		e2 := newEnv(t)
		e2.deps.Telemetry = nil
		rec := do(t, e2.handler(), http.MethodGet, "/v1/admin/traces?trace_id=x", nil, bearer(reader))
		env := decodeErr(t, rec, http.StatusServiceUnavailable)
		assert.Equal(t, "unavailable.telemetry", env.Code)
	})
}

// Every route, including health, runs under an arbor.http.<route> span.
func TestEveryRouteHasSpan(t *testing.T) {
	e := newEnv(t)
	rec := do(t, e.handler(), http.MethodGet, "/healthz", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	spans := e.store.Spans(telemetry.Query{NamePrefix: "arbor.http.healthz"})
	require.Len(t, spans, 1)
}

// ---- app settings -------------------------------------------------------------

const settingsBody = `{
  "role": {"user": ["anonymous", "customer"]},
  "var": {"FRONT_PROMPT": "Be brief."},
  "app": {"lifetime": {"max": "6h"}}
}`

// echoDoc is a PutAppSettings that stores the command's document as the
// given version and answers it with the effective settings it decodes to.
func echoDoc(t *testing.T, got *usecase.PutAppSettingsCmd, version int, warnings []domain.Detail) putSettingsFn {
	return func(_ context.Context, cmd usecase.PutAppSettingsCmd) (usecase.PutAppSettingsResult, error) {
		*got = cmd
		var eff domain.AppSettings
		require.NoError(t, json.Unmarshal(cmd.Doc, &eff))
		eff.App, eff.Version = cmd.App, version
		return usecase.PutAppSettingsResult{AppSettings: eff, Warnings: warnings,
			Doc: catalog.SettingsDoc{App: cmd.App, Kind: cmd.Kind, Doc: cmd.Doc, Version: version, UpdatedAt: t0, UpdatedBy: "svc"}}, nil
	}
}

// PUT …/settings/overrides and …/settings/environment write one document
// each: the body is the document, the kind is the path's, the app the
// path's (a body naming another is a shape error), a "version" the document
// version read. The answer is the stored document, the effective settings
// and the warnings.
func TestPutAppSettingsDocs(t *testing.T) {
	e := newEnv(t)
	var got usecase.PutAppSettingsCmd
	e.deps.PutAppSettings = echoDoc(t, &got, 3, nil)
	tok := e.token(t, "svc", domain.AudienceService, domain.ScopeAdminWrite)

	rec := do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/overrides", settingsBody, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "care", got.App, "the app comes from the path")
	assert.Equal(t, catalog.SettingsOverrides, got.Kind, "the kind comes from the path")
	assert.Equal(t, 0, got.Version)
	var doc domain.AppSettings
	require.NoError(t, json.Unmarshal(got.Doc, &doc))
	assert.Equal(t, map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)}}, doc.Roles)
	assert.Equal(t, "Be brief.", doc.Vars["FRONT_PROMPT"])
	assert.Equal(t, 6*time.Hour, doc.Lifetime.Max.D())
	body := decode(t, rec)
	assert.Equal(t, "care", body["app"])
	assert.Equal(t, "overrides", body["kind"])
	assert.EqualValues(t, 3, body["version"], "the stored document's version")
	assert.Equal(t, "svc", body["updated_by"])
	assert.Equal(t, "6h", body["doc"].(map[string]any)["app"].(map[string]any)["lifetime"].(map[string]any)["max"], "the document as written")
	assert.Equal(t, "6h0m0s", body["settings"].(map[string]any)["app"].(map[string]any)["lifetime"].(map[string]any)["max"], "the effective settings")
	assert.Equal(t, []any{}, body["warnings"])

	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/environment", `{"name": "care", "app": {"model": {"model": "m", "api_key": "sk-literal"}}}`, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, catalog.SettingsEnvironment, got.Kind)
	body = decode(t, rec)
	assert.Equal(t, domain.Redacted, body["doc"].(map[string]any)["app"].(map[string]any)["model"].(map[string]any)["api_key"], "a literal credential is never answered")
	assert.NotContains(t, rec.Body.String(), "sk-literal")
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/overrides", `{"name": "other", "role": {"user": ["customer"]}}`, bearer(tok))
	env := decodeErr(t, rec, http.StatusBadRequest)
	require.NotEmpty(t, env.Details)
	assert.Equal(t, "name", env.Details[0].Field)

	// the defaults travel with a deploy: there is no route to put them
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/defaults", `{"role": {"user": ["customer"]}}`, bearer(tok))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, rec.Body.String())
	// nor is the old one-document route there
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings", `{"role": {"user": ["customer"]}}`, bearer(tok))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, rec.Body.String())

	// A conditional put passes the version through and a stale one is 409.
	e.deps.PutAppSettings = putSettingsFn(func(_ context.Context, cmd usecase.PutAppSettingsCmd) (usecase.PutAppSettingsResult, error) {
		if cmd.Version != 0 {
			return usecase.PutAppSettingsResult{}, domain.Conflict(domain.CodeStaleVersion, "stale").WithRetryable(false)
		}
		return usecase.PutAppSettingsResult{}, nil
	})
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/overrides", `{"roles": {"user": ["customer"]}, "version": 2}`, bearer(tok))
	env = decodeErr(t, rec, http.StatusConflict)
	assert.Equal(t, domain.CodeStaleVersion, env.Code)
	assert.False(t, env.Retryable)
}

// The put response carries the use case's warnings beside the document; an
// app whose requirements are all satisfied gets an empty array, not an
// absent key, so a client never has to distinguish "no warnings" from
// "field missing".
func TestPutAppSettingsWarnings(t *testing.T) {
	e := newEnv(t)
	var got usecase.PutAppSettingsCmd
	e.deps.PutAppSettings = echoDoc(t, &got, 1, []domain.Detail{
		{Field: "vars.FRONT_PROMPT", Code: "required", Message: `bundle requires var "FRONT_PROMPT"`},
	})
	tok := e.token(t, "svc", domain.AudienceService, domain.ScopeAdminWrite)

	rec := do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/overrides", `{"roles":{"user":["customer"]}}`, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := decode(t, rec)
	assert.Equal(t, "care", body["app"], "the document's fields are at the top level")
	warnings, ok := body["warnings"].([]any)
	require.True(t, ok, "warnings: %v", body["warnings"])
	require.Len(t, warnings, 1)
	w := warnings[0].(map[string]any)
	assert.Equal(t, "vars.FRONT_PROMPT", w["field"])
	assert.Equal(t, "required", w["code"])

	// Nothing unsatisfied: an empty array, not a missing key.
	e.deps.PutAppSettings = echoDoc(t, &got, 1, nil)
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/overrides", `{"roles":{"user":["customer"]}}`, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body = decode(t, rec)
	warnings, ok = body["warnings"].([]any)
	require.True(t, ok)
	assert.Empty(t, warnings)
}

func TestPutAppSettingsShapeErrors(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "svc", domain.AudienceService, domain.ScopeAdminWrite)
	rec := do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/overrides", `{not json`, bearer(tok))
	decodeErr(t, rec, http.StatusBadRequest)
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/overrides", `[1, 2]`, bearer(tok))
	decodeErr(t, rec, http.StatusBadRequest)
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/environment", `{"version": "two"}`, bearer(tok))
	decodeErr(t, rec, http.StatusBadRequest)

	ro := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/overrides", settingsBody, bearer(ro))
	decodeErr(t, rec, http.StatusForbidden)
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/environment", settingsBody, bearer(ro))
	decodeErr(t, rec, http.StatusForbidden)
}

// GET …/settings/{kind} reads one document; an unknown kind is a shape
// error; the schema's route is not a kind.
func TestGetAppSettingsDoc(t *testing.T) {
	e := newEnv(t)
	e.deps.GetAppSettingsDoc = getSettingsDocFn(func(_ context.Context, app string, kind catalog.SettingsKind) (catalog.SettingsDoc, error) {
		if kind != catalog.SettingsDefaults {
			return catalog.SettingsDoc{}, domain.NotFound("app_settings", app+"/"+string(kind))
		}
		return catalog.SettingsDoc{App: app, Kind: kind, Doc: json.RawMessage(`{"roles":{"user":["employee"]}}`), Version: 4, UpdatedAt: t0}, nil
	})
	ro := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/settings/defaults", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := decode(t, rec)
	assert.Equal(t, "defaults", body["kind"])
	assert.EqualValues(t, 4, body["version"])
	assert.Equal(t, map[string]any{"roles": map[string]any{"user": []any{"employee"}}}, body["doc"])

	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/settings/overrides", nil, bearer(ro)), http.StatusNotFound)
	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/settings/live", nil, bearer(ro)), http.StatusBadRequest)
	assert.Equal(t, "kind", env.Details[0].Field)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/settings/defaults", nil), http.StatusUnauthorized)
}

func TestGetAppSettings(t *testing.T) {
	e := newEnv(t)
	e.deps.GetAppSettings = getSettingsFn(func(_ context.Context, app string) (domain.AppSettings, error) {
		if app != "care" {
			return domain.AppSettings{}, domain.NotFound("app_settings", app)
		}
		return domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
			Vars: map[string]string{"FRONT_PROMPT": "Be brief."}, Version: 2, UpdatedAt: t0}, nil
	})
	ro := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/settings", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := decode(t, rec)
	assert.Equal(t, "care", body["name"])
	assert.EqualValues(t, 2, body["version"])
	assert.Equal(t, map[string]any{"FRONT_PROMPT": "Be brief."}, body["var"])
	assert.Equal(t, map[string]any{"user": []any{"customer"}}, body["role"])

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/nope/settings", nil, bearer(ro))
	env := decodeErr(t, rec, http.StatusNotFound)
	assert.Equal(t, "not_found.app_settings", env.Code)

	// admin:read is required; sessions scopes do not cover admin reads.
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/settings", nil)
	decodeErr(t, rec, http.StatusUnauthorized)
}

// GET /v1/sessions?mine=true is the caller's own list: any caller with
// sessions:read may ask, the filter travels with Mine set, and the
// operator's listing still needs admin:read.
func TestFindSessionsMine(t *testing.T) {
	e := newEnv(t)
	var got usecase.FindSessionsQuery
	var who string
	e.deps.FindSessions = findQueryFn(func(ctx context.Context, q usecase.FindSessionsQuery) ([]domain.Session, error) {
		got, who = q, domain.IdentityFrom(ctx).Subject
		return []domain.Session{{ID: "s1", App: "rpg", Status: domain.SessionRunning, CreatedAt: t0}}, nil
	})
	alice := bearer(e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead))
	rec := do(t, e.handler(), http.MethodGet, "/v1/sessions?mine=true&app=rpg&limit=3", nil, alice)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.FindSessionsQuery{SessionFilter: domain.SessionFilter{App: "rpg", Limit: 3}, Mine: true}, got)
	assert.Equal(t, "alice", who, "resolved from the caller, never named")
	assert.Contains(t, rec.Body.String(), `"id":"s1"`)

	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions?mine=false", nil, alice)
	require.Equal(t, http.StatusForbidden, rec.Code, "mine=false is the operator's listing: %s", rec.Body.String())
	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions?mine=maybe", nil, alice)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions?mine=true", nil, bearer(e.token(t, "bob", domain.AudienceCustomer)))
	require.Equal(t, http.StatusForbidden, rec.Code, "sessions:read is still the route's coarse scope: %s", rec.Body.String())
}

type setCapsFn func(context.Context, domain.Caller, usecase.SetCapsCmd) (usecase.SetCapsResult, error)

func (f setCapsFn) Do(ctx context.Context, c domain.Caller, cmd usecase.SetCapsCmd) (usecase.SetCapsResult, error) {
	return f(ctx, c, cmd)
}

// PUT /v1/apps/{app}/sessions/{id}/caps replaces a session's caps or an agent's, under
// admin:write; it answers with what the change released.
func TestSetCapsRoute(t *testing.T) {
	e := newEnv(t)
	var got usecase.SetCapsCmd
	var on string
	e.deps.SetCaps = setCapsFn(func(_ context.Context, c domain.Caller, cmd usecase.SetCapsCmd) (usecase.SetCapsResult, error) {
		got = cmd
		if c.Session != nil {
			on = c.Session.ID
		}
		return usecase.SetCapsResult{Released: []string{"a1"}}, nil
	})
	body := `{"agent_id":"a1","caps":[{"counter":"cost_micros","scope":"subtree","thresholds":[{"at":5000,"action":"stop"}]}]}`
	reader := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead)
	rec := do(t, e.handler(), http.MethodPut, "/v1/apps/demo/sessions/s1/caps", body, bearer(reader))
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	ops := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	rec = do(t, e.handler(), http.MethodPut, "/v1/apps/demo/sessions/s1/caps", body, bearer(ops))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"released":["a1"]}`, rec.Body.String())
	assert.Equal(t, usecase.SetCapsCmd{AgentID: "a1", Caps: []domain.Cap{{Counter: "cost_micros", Scope: domain.CapSubtree,
		Thresholds: []domain.Threshold{{At: 5000, Action: domain.CapStop}}}}}, got)
	assert.Equal(t, "s1", on, "the caller resolved against the session")
}

// Every JSON answer carries its length (docs/uplink-protocol.md §3.4), and
// its body is byte for byte what the edge wrote before: one compact line,
// HTML escaped, a trailing newline. A route's answer and the route table's
// own 404 both.
func TestJSONAnswersCarryTheirLength(t *testing.T) {
	e := newEnv(t)
	h := e.handler()

	rec := do(t, h, http.MethodGet, "/v1/no/such/route", nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, strconv.Itoa(rec.Body.Len()), rec.Header().Get("Content-Length"))
	assert.Equal(t, `{"code":"not_found.route","reason":"route \"GET /v1/no/such/route\" not found","details":[],"retryable":false,"trace_id":""}`+"\n", rec.Body.String())

	e.seedUploadSession(t, "s1", grant("alice", domain.ActionPost, domain.ActionRead))
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/artifacts", []byte("<hello>"), bearer(tok), header("Content-Type", "text/plain; charset=utf-8"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, strconv.Itoa(rec.Body.Len()), rec.Header().Get("Content-Length"))
	assert.True(t, strings.HasSuffix(rec.Body.String(), "}\n"), rec.Body.String())
	assert.NotContains(t, strings.TrimSuffix(rec.Body.String(), "\n"), "\n", "one compact line")
}

// A node started for a project names it beside Server: (docs/bugs.md, the
// project command that reaches another project's node): X-Arbor-Project on
// every response; a node with none sends no header.
func TestEveryResponseNamesTheNodesProject(t *testing.T) {
	e := newEnv(t)
	rec := do(t, e.handler(), http.MethodGet, "/healthz", nil)
	_, has := rec.Header()[http.CanonicalHeaderKey(httpapi.ProjectHeader)]
	assert.False(t, has, "a node started without a project names none")
	e.deps.Project = "hello"
	rec = do(t, e.handler(), http.MethodGet, "/healthz", nil)
	assert.Equal(t, "hello", rec.Header().Get(httpapi.ProjectHeader))
	rec = do(t, e.handler(), http.MethodGet, "/v1/no-such-route", nil)
	assert.Equal(t, "hello", rec.Header().Get(httpapi.ProjectHeader))
}
