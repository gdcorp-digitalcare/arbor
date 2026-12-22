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

type parkedRootsFn func(context.Context, []domain.Session) (map[string]usecase.ParkedRoot, error)

func (f parkedRootsFn) Listed(ctx context.Context, rows []usecase.ListedSession) (map[string]usecase.ParkedRoot, error) {
	s := make([]domain.Session, 0, len(rows))
	for _, r := range rows {
		s = append(s, r.Session)
	}
	return f(ctx, s)
}

// A parked agent (status parked) carries its park's facts as `parked`, and
// a running agent with a pending retry wake carries it as `retry`, both
// from the forest read's model (usecase.Stuck); the state never reaches the
// wire. A healthy agent carries neither key.
func TestAgentJSONCarriesParkAndRetry(t *testing.T) {
	e := newEnv(t)
	parkedAt, due := t0.Add(time.Minute), t0.Add(3*time.Minute)
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{
			Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0, Grants: []domain.Grant{grant("alice", domain.ActionRead)}},
			Agents: []domain.Agent{
				{ID: "a1", SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentParked, State: []byte(`{"secret":1}`), CreatedAt: t0},
				{ID: "a2", SessionID: "s1", DefinitionURN: "demo:other:1", Status: domain.AgentRunning, CreatedAt: t0},
				{ID: "a3", SessionID: "s1", DefinitionURN: "demo:fine:1", Status: domain.AgentRunning, State: []byte(`{"n":0}`), CreatedAt: t0},
			},
			Stuck: usecase.Stuck{
				Parks:   map[string]domain.Park{"a1": {Reason: "max_retries", Error: "crashed 3 times; no retries left (lifetime.max_retries = 3)", Step: 1, At: parkedAt}},
				Retries: map[string]domain.PendingRetry{"a2": {Attempt: 2, Reason: "max_retries", Error: "503", DueAt: due}},
			},
		}, nil
	})
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Agents []map[string]json.RawMessage `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Agents, 3)
	assert.JSONEq(t, `"parked"`, string(body.Agents[0]["status"]))
	assert.JSONEq(t, `{"reason":"max_retries","error":"crashed 3 times; no retries left (lifetime.max_retries = 3)","step":1,"at":"2026-09-13T12:01:00Z"}`, string(body.Agents[0]["parked"]))
	assert.NotContains(t, body.Agents[0], "retry")
	assert.JSONEq(t, `"running"`, string(body.Agents[1]["status"]), "between attempts")
	assert.JSONEq(t, `{"attempt":2,"of":5,"reason":"max_retries","error":"503","due_at":"2026-09-13T12:03:00Z"}`, string(body.Agents[1]["retry"]))
	assert.NotContains(t, body.Agents[1], "parked")
	assert.NotContains(t, body.Agents[2], "parked", "a healthy agent carries neither")
	assert.NotContains(t, body.Agents[2], "retry")
	assert.NotContains(t, rec.Body.String(), "secret", "the rest of the state is never exposed")
}

// The console's facts on the session read (docs/2026-11-08-design-console-views.md §5, the
// handoff of 2026-11-09 item 2): a closed session's outcome; a fork's
// fork point as a step beside its position; a park that spent the retry
// wakes as the park's retry_attempt and retry_exhausted and a retry
// exhausted with its allowance (lifetime.retry_wakes); the children a
// pending join waits on (a ledger reader's); the control's refusals,
// counted.
func TestSessionJSONCarriesTheConsoleFacts(t *testing.T) {
	e := newEnv(t)
	closed, parkedAt := t0.Add(time.Hour), t0.Add(time.Minute)
	join := domain.ProjectAgent(domain.WithJoin(nil, &domain.JoinState{Children: []string{"c1"}, Deadline: t0.Add(time.Hour)}))
	inbox := domain.WithProjectedInbox(json.RawMessage(`{}`), &domain.InboxState{Refuse: []string{"customer"}, At: t0, By: domain.InboxBySelf,
		Refused: &domain.InboxRefusals{Count: 3, Role: "customer", At: parkedAt}})
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{
			Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionClosed, CreatedAt: t0, ClosedAt: &closed,
				ForkedFrom: &domain.ForkOrigin{Session: "s0", At: 40}},
			Agents: []domain.Agent{
				{ID: "a1", SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentParked, CreatedAt: t0, Modules: map[string]json.RawMessage{domain.ModuleLifetime: json.RawMessage(`{"max":"1h","retry_wakes":3}`)}},
				{ID: "a2", SessionID: "s1", DefinitionURN: "demo:lead:1", Status: domain.AgentRunning, CreatedAt: t0, Projection: join},
				{ID: "a3", SessionID: "s1", DefinitionURN: "demo:desk:1", Status: domain.AgentRunning, CreatedAt: t0, Projection: inbox},
			},
			Stuck:    usecase.Stuck{Parks: map[string]domain.Park{"a1": {Reason: "model_unavailable", Error: "429", Step: 1, At: parkedAt, RetryAttempt: 4, RetryExhausted: true}}},
			Outcome:  &domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: domain.EndReasonResolved, Summary: "renewed"},
			ForkStep: 7,
		}, nil
	})
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(e.token(t, "ops", domain.AudienceEmployee, domain.ScopeSessionsReadAll)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Session map[string]json.RawMessage   `json:"session"`
		Agents  []map[string]json.RawMessage `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.JSONEq(t, `{"status":"succeeded","end_reason":"resolved","summary":"renewed"}`, string(body.Session["outcome"]))
	assert.JSONEq(t, `{"session":"s0","at":40,"step":7}`, string(body.Session["forked_from"]))
	require.Len(t, body.Agents, 3)
	assert.JSONEq(t, `{"reason":"model_unavailable","error":"429","step":1,"at":"2026-09-13T12:01:00Z","retry_attempt":4,"retry_exhausted":true}`, string(body.Agents[0]["parked"]))
	assert.JSONEq(t, `{"attempt":4,"of":3,"exhausted":true,"reason":"model_unavailable","error":"429"}`, string(body.Agents[0]["retry"]))
	assert.JSONEq(t, `["c1"]`, string(body.Agents[1]["waiting_on"]))
	assert.JSONEq(t, `{"refuse":["customer"],"at":"2026-09-13T12:00:00Z","by":"self","refused":{"count":3,"role":"customer","at":"2026-09-13T12:01:00Z"}}`, string(body.Agents[2]["inbox"]))
}

// The sessions listing marks a session whose root is parked: its status
// still reads running.
func TestFindSessionsMarksAParkedRoot(t *testing.T) {
	e := newEnv(t)
	e.deps.FindSessions = findFn(func(context.Context, domain.SessionFilter) ([]domain.Session, error) {
		return []domain.Session{
			{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
			{ID: "s2", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
		}, nil
	})
	e.deps.ParkedRoots = parkedRootsFn(func(_ context.Context, s []domain.Session) (map[string]usecase.ParkedRoot, error) {
		require.Len(t, s, 2, "the page the listing answers")
		return map[string]usecase.ParkedRoot{"s2": {AgentID: "a9", Park: domain.Park{Reason: "crash", Error: "boom", Step: 2, At: t0}}}, nil
	})
	rec := do(t, e.handler(), http.MethodGet, "/v1/sessions", nil, bearer(e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"sessions":[
		{"id":"s1","app":"care","release": "1.0.0","status":"running","kind":"live","labels":{},"created_at":"2026-09-13T12:00:00Z"},
		{"id":"s2","app":"care","release": "1.0.0","status":"running","kind":"live","labels":{},"created_at":"2026-09-13T12:00:00Z",
		 "parked":{"agent_id":"a9","reason":"crash","error":"boom","step":2,"at":"2026-09-13T12:00:00Z"}}],"next":""}`, rec.Body.String())
}

// A park for a spent budget reads with its code, the words the person was
// told and the provider's details; it is no retry, so no retry block.
func TestSessionJSONCarriesABudgetPark(t *testing.T) {
	e := newEnv(t)
	parkedAt := t0.Add(time.Minute)
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{
			Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
			Agents:  []domain.Agent{{ID: "a1", SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentParked, CreatedAt: t0}},
			Stuck: usecase.Stuck{Parks: map[string]domain.Park{"a1": {Reason: "budget_spent", Error: "402", Step: 1, At: parkedAt, Code: domain.CodeLimitBudget,
				Message: "This app's model budget is spent: spent. An operator can raise it.", Details: []domain.Detail{{Field: "limit", Value: "balance"}}}}},
		}, nil
	})
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(e.token(t, "ops", domain.AudienceEmployee, domain.ScopeSessionsReadAll)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Agents []map[string]json.RawMessage `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Agents, 1)
	assert.JSONEq(t, `{"reason":"budget_spent","error":"402","step":1,"at":"2026-09-13T12:01:00Z","code":"limit.budget","message":"This app's model budget is spent: spent. An operator can raise it.","details":[{"field":"limit","message":"","value":"balance"}]}`, string(body.Agents[0]["parked"]))
	assert.NotContains(t, body.Agents[0], "retry")
}
