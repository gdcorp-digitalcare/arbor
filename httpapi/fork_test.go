package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// forkCmd is a fork as a fake sees it.
type forkCmd struct {
	usecase.ForkSessionCmd
	SessionID string
}

type forkFn func(context.Context, forkCmd) (usecase.ForkSessionResult, error)

func (f forkFn) Do(ctx context.Context, c domain.Caller, cmd usecase.ForkSessionCmd) (usecase.ForkSessionResult, error) {
	return f(ctx, forkCmd{ForkSessionCmd: cmd, SessionID: c.Scope.Session})
}

// The fork's body carries an overlay and an until (model.md §2.12): the
// route hands them to the use case as sent; a refused overlay answers 400
// req.invalid.overlay.
func TestForkSessionRouteTakesAnOverlayAndAnUntil(t *testing.T) {
	e := newEnv(t)
	var got forkCmd
	e.deps.ForkSession = forkFn(func(_ context.Context, c forkCmd) (usecase.ForkSessionResult, error) {
		got = c
		return usecase.ForkSessionResult{Session: domain.Session{ID: "f1", Definition: domain.Definition{App: "care"}, Status: domain.SessionRunning,
			ForkedFrom: &domain.ForkOrigin{Session: "s1", At: 42}}}, nil
	})
	tok := e.token(t, "olga", domain.AudienceEmployee, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork", map[string]any{"at": 42, "replay": true,
		"overlay": map[string]any{"prompt.style": map[string]any{"text": "Be terse."}, "tool.lookup.description": "d",
			"actor.front.model": map[string]any{"model": "m2", "temperature": 0.5}},
		"until": map[string]any{"steps": 4}}, bearer(tok))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, domain.Overlay{"prompt.style": json.RawMessage(`{"text":"Be terse."}`), "tool.lookup.description": json.RawMessage(`"d"`),
		"actor.front.model": json.RawMessage(`{"model":"m2","temperature":0.5}`)}, got.Overlay)
	assert.Equal(t, domain.Until{Steps: 4}, got.Until)

	e.deps.ForkSession = forkFn(func(context.Context, forkCmd) (usecase.ForkSessionResult, error) {
		return usecase.ForkSessionResult{}, domain.New(domain.CodeInvalidOverlay, "the overlay does not fit the definition").
			WithDetails(domain.FieldDetail("prompt.nope", "unknown_prompt", "x"))
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork", map[string]any{"at": 42, "overlay": map[string]any{"prompt.nope": map[string]any{"text": "x"}}}, bearer(tok))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), `"code":"req.invalid.overlay"`)
	assert.Contains(t, rec.Body.String(), `"field":"prompt.nope"`)
}

// The open's body takes the same overlay and until as a fork's.
func TestCreateSessionRouteTakesAnOverlayAndAnUntil(t *testing.T) {
	e := newEnv(t)
	var got usecase.CreateSessionCmd
	e.deps.CreateSession = createFn(func(_ context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		got = c
		return usecase.CreateSessionResult{Session: domain.Session{ID: "s1", Definition: domain.Definition{App: c.App}, Status: domain.SessionRunning, CreatedAt: t0}}, nil
	})
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{"overlay":{"prompt.style":{"text":"Be terse."}},"until":{"steps":2},"intercepts":[{"cutpoint":"model","mode":"stub","values":["hi"]}],"seed":3,"scenario":"late"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, domain.Overlay{"prompt.style": json.RawMessage(`{"text":"Be terse."}`)}, got.Overlay)
	assert.Equal(t, domain.Until{Steps: 2}, got.Until)
	assert.Equal(t, []domain.Intercept{{Cutpoint: "model", Mode: "stub", Values: []json.RawMessage{json.RawMessage(`"hi"`)}}}, got.Intercepts)
	require.NotNil(t, got.Seed)
	assert.Equal(t, int64(3), *got.Seed)
	assert.Equal(t, "late", got.Scenario)
}

func TestForkSessionRoute(t *testing.T) {
	e := newEnv(t)
	var got forkCmd
	e.deps.ForkSession = forkFn(func(_ context.Context, c forkCmd) (usecase.ForkSessionResult, error) {
		got = c
		return usecase.ForkSessionResult{
			Session: domain.Session{ID: "f1", Definition: domain.Definition{App: "care"}, Status: domain.SessionRunning, ForkedFrom: &domain.ForkOrigin{Session: "s1", At: 42}},
			Agents:  map[string]string{"a1": "b1"},
		}, nil
	})
	tok := e.token(t, "olga", domain.AudienceEmployee, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll) // forking is an operator's
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork",
		map[string]any{"at": 42, "intercepts": []any{map[string]any{"cutpoint": "tool:lookup", "mode": "stub", "values": []any{map[string]any{"ok": true}}},
			map[string]any{"cutpoint": "http:api.example.com", "mode": "fault", "fault": map[string]any{"kind": "timeout"}, "every": 2}}, "seed": 9, "scenario": "late"}, bearer(tok))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"session_id":"f1","status":"running","forked_from":{"session":"s1","at":42},"agents":{"a1":"b1"},"revision":0,"replay":false,"intercepts":[]}`, rec.Body.String())
	assert.Equal(t, "s1", got.SessionID)
	assert.Equal(t, int64(42), got.At)
	require.Len(t, got.Intercepts, 2)
	assert.Equal(t, "stub", got.Intercepts[0].Mode)
	assert.JSONEq(t, `{"ok":true}`, string(got.Intercepts[0].Values[0]))
	assert.Equal(t, &domain.Fault{Kind: "timeout"}, got.Intercepts[1].Fault)
	assert.Equal(t, 2, got.Intercepts[1].Every)
	require.NotNil(t, got.Seed)
	assert.Equal(t, int64(9), *got.Seed)
	assert.Equal(t, "late", got.Scenario)

	// a fork is born in the state its actors put it in: one of closed
	// actors answers closed
	e.deps.ForkSession = forkFn(func(_ context.Context, c forkCmd) (usecase.ForkSessionResult, error) {
		return usecase.ForkSessionResult{
			Session: domain.Session{ID: "f2", Definition: domain.Definition{App: "care"}, Status: domain.SessionClosed, ForkedFrom: &domain.ForkOrigin{Session: "s1", At: 50}},
			Agents:  map[string]string{"a1": "b2"},
		}, nil
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork", map[string]any{"at": 50}, bearer(tok))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"session_id":"f2","status":"closed","forked_from":{"session":"s1","at":50},"agents":{"a1":"b2"},"revision":0,"replay":false,"intercepts":[]}`, rec.Body.String())

	// the coarse scope is sessions:write
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork", map[string]any{"at": 42}, bearer(e.token(t, "olga", domain.AudienceEmployee, domain.ScopeSessionsRead)))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// a node that is not in development mode refuses with 403
	e.deps.ForkSession = forkFn(func(context.Context, forkCmd) (usecase.ForkSessionResult, error) {
		return usecase.ForkSessionResult{}, domain.New(domain.CodeForbidden, "forking is a development and evaluation feature (--dev)")
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork", map[string]any{"at": 42}, bearer(tok))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	var env struct {
		Code   string `json:"code"`
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	assert.Equal(t, "auth.forbidden", env.Code)

	// shape: at is a number
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork", map[string]any{"at": "x"}, bearer(tok))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// The ledger read marks the entries that end a write (fork_point): where a
// fork may be taken. A fork elsewhere is a 400 whose details name the
// nearest write ends.
func TestLedgerMarksForkPoints(t *testing.T) {
	e := newEnv(t)
	e.deps.ReadLedger = ledgerFn(func(context.Context, ledgerQuery) (usecase.ReadLedgerResult, error) {
		return usecase.ReadLedgerResult{Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "care"}, Status: domain.SessionRunning},
			Entries: []domain.LedgerEntry{
				{Pos: 40, Entry: "message", Kind: "user_msg", ToAgent: "a1", Seq: 40, ForkPoint: true},
				{Pos: 41, Entry: "processed", Kind: "user_msg", ToAgent: "a1", Seq: 40},
				{Pos: 45, Entry: "outbox", Kind: "reply", FromAgent: "a1", ForkPoint: true},
			}}, nil
	})
	tok := e.token(t, "olga", domain.AudienceEmployee, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/ledger", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Entries []map[string]any `json:"entries"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out.Entries, 3)
	assert.Equal(t, true, out.Entries[0]["fork_point"])
	assert.NotContains(t, out.Entries[1], "fork_point", "absent where no write ends")
	assert.Equal(t, true, out.Entries[2]["fork_point"])

	e.deps.ForkSession = forkFn(func(_ context.Context, c forkCmd) (usecase.ForkSessionResult, error) {
		return usecase.ForkSessionResult{}, domain.ErrForkPosition(c.SessionID, c.At, 40, 45)
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork", map[string]any{"at": 41}, bearer(tok))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	var env struct {
		Code    string          `json:"code"`
		Details []domain.Detail `json:"details"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	assert.Equal(t, domain.CodeInvalidParams, env.Code)
	assert.Contains(t, env.Details, domain.FieldDetail("at", domain.DetailForkPointBefore, "40"))
	assert.Contains(t, env.Details, domain.FieldDetail("at", domain.DetailForkPointAfter, "45"))
}

// A forked session's JSON says where it came from.
func TestSessionJSONCarriesForkedFrom(t *testing.T) {
	e := newEnv(t)
	at := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	e.deps.GetSession = getFn(func(context.Context, string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: domain.Session{
			ID:         "f1",
			Definition: domain.Definition{App: "care"},
			Status:     domain.SessionRunning,
			CreatedAt:  at,
			ForkedFrom: &domain.ForkOrigin{Session: "s1", At: 42},
		}}, nil
	})
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/f1", nil, bearer(e.token(t, "olga", domain.AudienceEmployee, domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Session map[string]json.RawMessage `json:"session"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.JSONEq(t, `{"session":"s1","at":42}`, string(out.Session["forked_from"]))
}

// The fork command's newer fields reach the use case (a revision or a
// label, a replay, a replay); the answer says what the fork runs.
func TestForkSessionRouteTakesARevisionAReplayAndAReplay(t *testing.T) {
	e := newEnv(t)
	var got forkCmd
	e.deps.ForkSession = forkFn(func(_ context.Context, c forkCmd) (usecase.ForkSessionResult, error) {
		got = c
		return usecase.ForkSessionResult{
			Session: domain.Session{ID: "f1", Definition: domain.Definition{App: "care", Revision: 7,
				Params: json.RawMessage(`{"fork":{"from":"s1","at":42,"revision":7,"replay":true},"intercepts":[{"cutpoint":"model","mode":"recorded","strict":true}]}`)},
				Status: domain.SessionRunning, Kind: domain.SessionReplay, ForkedFrom: &domain.ForkOrigin{Session: "s1", At: 42}},
		}, nil
	})
	tok := e.token(t, "olga", domain.AudienceEmployee, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork",
		map[string]any{"at": 42, "revision": 7, "replay": true, "intercepts": []any{map[string]any{"cutpoint": "model", "mode": "recorded", "strict": true}}}, bearer(tok))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"session_id":"f1","status":"running","forked_from":{"session":"s1","at":42},"agents":{},"revision":7,"replay":true,"intercepts":[{"cutpoint":"model","mode":"recorded","strict":true}]}`, rec.Body.String())
	assert.Equal(t, usecase.ForkSessionCmd{At: 42, Revision: 7, Replay: true, Intercepts: []domain.Intercept{{Cutpoint: "model", Mode: "recorded", Strict: true}}}, got.ForkSessionCmd)

	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork", map[string]any{"at": 42, "label": "stable"}, bearer(tok))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "stable", got.Label)

	e.deps.ForkSession = forkFn(func(context.Context, forkCmd) (usecase.ForkSessionResult, error) {
		return usecase.ForkSessionResult{}, domain.Conflict(usecase.CodeForkIncompatible, "revision r3 no longer runs every actor the fork copies").
			WithDetails(domain.Detail{Field: "roots", Code: "removed", Message: "root two", Value: "two"})
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork", map[string]any{"at": 42, "revision": 3}, bearer(tok))
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), usecase.CodeForkIncompatible)

	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork", map[string]any{"at": 42, "replay": "yes"}, bearer(tok))
	assert.Equal(t, http.StatusBadRequest, rec.Code, "shape: replay is a boolean")
}

type feedFn func(context.Context, string) (usecase.FeedReplayResult, error)

func (f feedFn) Do(ctx context.Context, c domain.Caller) (usecase.FeedReplayResult, error) {
	return f(ctx, c.Scope.Session)
}

func TestReplayNextRoute(t *testing.T) {
	e := newEnv(t)
	var asked string
	e.deps.FeedReplay = feedFn(func(_ context.Context, sid string) (usecase.FeedReplayResult, error) {
		asked = sid
		return usecase.FeedReplayResult{Session: domain.Session{ID: sid, Status: domain.SessionRunning},
			Fed: &domain.OutsideEntry{Pos: 12, Entry: domain.OutsidePosted, Agent: "a1", Kind: "user_msg", Payload: json.RawMessage(`{"text":"hi"}`)}, Left: 2}, nil
	})
	tok := e.token(t, "olga", domain.AudienceEmployee, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/f1/replay/next", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "f1", asked)
	assert.JSONEq(t, `{"session_id":"f1","status":"running","fed":{"pos":12,"entry":"posted","agent":"a1","kind":"user_msg","payload":{"text":"hi"}},"left":2,"at_rest":false,"done":false,"branch":null}`, rec.Body.String())

	e.deps.FeedReplay = feedFn(func(_ context.Context, sid string) (usecase.FeedReplayResult, error) {
		return usecase.FeedReplayResult{Session: domain.Session{ID: sid, Status: domain.SessionClosed}, AtRest: true, Done: true,
			Branch: &domain.ReplayBranch{Agent: "a1", Definition: "table", Epoch: 3, Call: 1, Exchange: "art_x", Diff: []string{"instructions"}, Item: -1, Pos: 30, Step: 2}}, nil
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/f1/replay/next", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"session_id":"f1","status":"closed","fed":null,"left":0,"at_rest":true,"done":true,
		"branch":{"agent":"a1","definition":"table","epoch":3,"call":1,"exchange":"art_x","diff":["instructions"],"item":-1,"pos":30,"step":2}}`, rec.Body.String())

	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/f1/replay/next", nil, bearer(e.token(t, "cust", domain.AudienceCustomer, domain.ScopeSessionsWrite)))
	assert.Equal(t, http.StatusForbidden, rec.Code, "an operator's")
}

type compareFn func(context.Context, usecase.CompareQuery) (usecase.CompareResult, error)

func (f compareFn) Do(ctx context.Context, _ domain.Caller, q usecase.CompareQuery) (usecase.CompareResult, error) {
	return f(ctx, q)
}

func TestCompareSessionsRoute(t *testing.T) {
	e := newEnv(t)
	var got usecase.CompareQuery
	e.deps.CompareSessions = compareFn(func(_ context.Context, q usecase.CompareQuery) (usecase.CompareResult, error) {
		got = q
		step := &usecase.CompareStep{AgentID: "a1", Definition: "table", Epoch: 2, Step: 1, Pos: 9, Consumed: []string{}, Calls: []string{"reply \"hi\""}, Sent: []string{}}
		return usecase.CompareResult{A: usecase.CompareSide{SessionID: "s1", Steps: 1}, B: usecase.CompareSide{SessionID: "f1", Steps: 1, Replay: true},
			From: 5, FirstDifference: 0, Rows: []usecase.CompareRow{{Definition: "table", A: step, B: step, Differs: []string{usecase.CompareSlotCalls}}}}, nil
	})
	tok := e.token(t, "olga", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/compare?with=f1&from=5", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "s1", got.A)
	assert.Equal(t, "f1", got.B)
	require.NotNil(t, got.From)
	assert.Equal(t, int64(5), *got.From)
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, float64(0), out["first_difference"])
	assert.Equal(t, true, out["b"].(map[string]any)["replay"])
	rows := out["rows"].([]any)
	require.Len(t, rows, 1)
	assert.Equal(t, []any{"calls"}, rows[0].(map[string]any)["differs"])

	assert.Nil(t, got.FromB, "no from_b: B read from From")

	// two replays of one prefix, each imported at a point of its own: B's start
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/compare?with=f1&from=5&from_b=7", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotNil(t, got.FromB)
	assert.Equal(t, int64(7), *got.FromB)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/compare?with=f1&from_b=x", nil, bearer(tok))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), `"field":"from_b"`)

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/compare?with=f1", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Nil(t, got.From, "no from: the default")
	assert.Nil(t, got.FromB, "no from_b")
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/compare?with=f1&from=x", nil, bearer(tok))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/compare?with=f1", nil, bearer(e.token(t, "olga", domain.AudienceEmployee, domain.ScopeSessionsRead)))
	assert.Equal(t, http.StatusForbidden, rec.Code, "admin:read")
}

// The operator's listing leaves replays out unless it asks: kind=replay
// alone, kind=any with the rest, kind=live (the default) without them.
func TestFindSessionsAsksForReplays(t *testing.T) {
	e := newEnv(t)
	var got domain.SessionFilter
	e.deps.FindSessions = findFn(func(_ context.Context, f domain.SessionFilter) ([]domain.Session, error) {
		got = f
		return nil, nil
	})
	tok := e.token(t, "olga", domain.AudienceEmployee, domain.ScopeAdminRead)
	for q, want := range map[string]domain.SessionKind{"": "", "&kind=live": domain.SessionLive, "&kind=replay": domain.SessionReplay, "&kind=any": domain.SessionKindAny} {
		rec := do(t, e.handler(), http.MethodGet, "/v1/sessions?app=care"+q, nil, bearer(tok))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, want, got.Kind, q)
	}
	rec := do(t, e.handler(), http.MethodGet, "/v1/sessions?kind=maybe", nil, bearer(tok))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), `"field":"kind"`)
}

// The open route never sets a session's kind (model.md §2.12 "Replays"):
// kind is no field of the open's body, so a body that says kind replay is
// refused with the field named and opens nothing, and an open's command
// never carries a kind: a caller on the wire cannot keep its session out of
// the stats.
func TestCreateSessionRouteSetsNoKind(t *testing.T) {
	e := newEnv(t)
	var got *usecase.CreateSessionCmd
	e.deps.CreateSession = createFn(func(_ context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		got = &c
		return usecase.CreateSessionResult{Session: domain.Session{ID: "s1", Definition: domain.Definition{App: c.App}, Status: domain.SessionRunning, CreatedAt: t0}}, nil
	})
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{"kind":"replay","params":{}}`)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `unknown field \"kind\"`)
	assert.Nil(t, got, "a refused body opens nothing")

	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{"params":{}}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.NotNil(t, got)
	assert.Empty(t, got.Kind, "the wire's kind is no field of the open")
}

// A field the fork's body does not have is refused, never dropped (the
// no-legacy-aliases rule): an old-style "tools": "stubbed" is req.invalid
// with a body detail naming the field, and nothing is forked.
func TestForkSessionRouteRefusesAnUnknownField(t *testing.T) {
	e := newEnv(t)
	called := false
	e.deps.ForkSession = forkFn(func(context.Context, forkCmd) (usecase.ForkSessionResult, error) {
		called = true
		return usecase.ForkSessionResult{}, nil
	})
	tok := e.token(t, "olga", domain.AudienceEmployee, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/fork", map[string]any{"at": 42, "tools": "stubbed"}, bearer(tok))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	var env struct {
		Code    string          `json:"code"`
		Details []domain.Detail `json:"details"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	assert.True(t, domain.HasCode(domain.New(env.Code, ""), "req.invalid"), env.Code)
	require.Len(t, env.Details, 1)
	assert.Equal(t, "body", env.Details[0].Field)
	assert.Equal(t, "unknown_field", env.Details[0].Code)
	assert.Contains(t, env.Details[0].Message, `"tools"`)
	assert.False(t, called, "a refused body forks nothing")
}

// sessions.open's settings is the session level: the flat keys reach the use
// case, which refuses a key not tagged session (req.invalid.params).
func TestOpenRouteTakesTheSessionLevel(t *testing.T) {
	e := newEnv(t)
	var got usecase.CreateSessionCmd
	e.deps.CreateSession = createFn(func(_ context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		got = c
		return usecase.CreateSessionResult{Session: domain.Session{ID: "s1", Definition: domain.Definition{App: c.App}, Status: domain.SessionRunning, CreatedAt: t0}}, nil
	})
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{"settings":{"app.caps":[]}}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, domain.SessionSettings{"app.caps": json.RawMessage(`[]`)}, got.Settings)
}
