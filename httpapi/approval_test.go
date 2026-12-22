package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

// A call that is not waiting is a conflict, answered through the one route
// for a held call of any reason.
func TestAnswerCallRefusesACallThatIsNotPending(t *testing.T) {
	e := newEnv(t)
	e.deps.PostMessage = postFn(func(_ context.Context, c postCmd) (usecase.PostMessageResult, error) {
		return usecase.PostMessageResult{}, domain.Conflict(domain.CodeNoPendingApproval, `tool call "c9" is not waiting for approval`).WithRetryable(false)
	})
	tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/calls/c9", `{"approved":true}`, bearer(tok))
	assert.Equal(t, http.StatusConflict, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, domain.CodeNoPendingApproval, body["code"])
}

// There is one answer route; the approval-only alias is gone.
func TestTheCallAnswerRouteIsTheOnlyAnswerRoute(t *testing.T) {
	var found *httpapi.Route
	for _, r := range httpapi.Routes() {
		require.NotEqual(t, "approval.answer", r.Name)
		require.NotContains(t, r.Pattern, "/approvals/")
		if r.Name == "call.answer" {
			found = &r
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, httpapi.Route{Method: http.MethodPost, Pattern: "/v1/apps/{app}/sessions/{id}/agents/{agent}/calls/{call_id}", Name: "call.answer", Access: httpapi.Access{Class: httpapi.Participants, Scope: domain.ScopeSessionsWrite, Actions: []domain.Action{domain.ActionPost}}}, *found)
	e := newEnv(t)
	tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/approvals/c2", `{"approved":true}`, bearer(tok))
	assert.Equal(t, http.StatusNotFound, rec.Code, "the alias is not a route")
}

// A call waiting for approval reaches the wire from the agent's projection
// (docs/2026-10-04-design-agent.md decision 2), never its held items.
func TestAgentJSONCarriesAPendingApproval(t *testing.T) {
	e := newEnv(t)
	state := domain.WithApproval([]byte(`{"secret":1}`), &domain.ApprovalState{CallID: "c2", Tool: "wipe", Arguments: json.RawMessage(`{"disk":"d1"}`), RequestedAt: t0, Deadline: t0, Held: []domain.Item{domain.UserText("hidden")}})
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{
			Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0, Grants: []domain.Grant{grant("alice", domain.ActionRead)}},
			Agents: []domain.Agent{
				{ID: "a1", SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentRunning, State: state, Projection: domain.ProjectAgent(state), CreatedAt: t0},
				{ID: "a2", SessionID: "s1", DefinitionURN: "demo:fine:1", Status: domain.AgentRunning, State: []byte(`{"n":0}`), CreatedAt: t0},
			},
		}, nil
	})
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Agents []map[string]json.RawMessage `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Agents, 2)
	assert.NotContains(t, rec.Body.String(), "hidden", "held items stay in the state")
}

// The generalized answer route (model.md §7.3c) builds a call_answer client
// event from {approved, note} or {result} / {error} (and token), and the
// post use case checks it.
func TestAnswerCallBuildsTheClientEvent(t *testing.T) {
	e := newEnv(t)
	var got postCmd
	e.deps.PostMessage = postFn(func(_ context.Context, c postCmd) (usecase.PostMessageResult, error) {
		got = c
		return usecase.PostMessageResult{MessageID: "m1", Seq: 7}, nil
	})
	tok := e.token(t, "ada", domain.AudienceCustomer, domain.ScopeSessionsWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/calls/c2", `{"result":{"slot":"fri-09"}}`, bearer(tok))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, domain.KindClientEvent, got.Kind)
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"c2","result":{"slot":"fri-09"}}`, string(got.Payload))

	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/calls/c3", `{"error":"render failed","token":"t0k"}`, bearer(tok))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"c3","error":"render failed","token":"t0k"}`, string(got.Payload))

	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/calls/c4", `{"approved":true,"note":"ok"}`, bearer(tok))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"c4","approved":true,"note":"ok"}`, string(got.Payload))
}

func TestAnswerCallMapsAWrongAnswererTo403(t *testing.T) {
	e := newEnv(t)
	e.deps.PostMessage = postFn(func(_ context.Context, c postCmd) (usecase.PostMessageResult, error) {
		return usecase.PostMessageResult{}, domain.Forbidden(`tool call "c2" waits on participant p1`)
	})
	tok := e.token(t, "bob", domain.AudienceCustomer, domain.ScopeSessionsWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/calls/c2", `{"result":1}`, bearer(tok))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

type callsFn func(context.Context, string) ([]usecase.WaitingCall, error)

func (f callsFn) Do(ctx context.Context, c domain.Caller) ([]usecase.WaitingCall, error) {
	return f(ctx, c.Scope.Session)
}

func TestListCallsShowsWhatWaits(t *testing.T) {
	e := newEnv(t)
	e.deps.ListCalls = callsFn(func(context.Context, string) ([]usecase.WaitingCall, error) {
		return []usecase.WaitingCall{
			{AgentID: "a1", Call: domain.HeldCall{CallID: "c2", Tool: "pick_delivery_slot", Reason: domain.HoldClient, Arguments: json.RawMessage(`{"day":"fri"}`), To: &domain.CallAddressee{Participant: "p1"}, RequestedAt: t0, ExpiresAt: t0}, State: usecase.CallAnswered},
			{AgentID: "a1", Call: domain.HeldCall{CallID: "c3", Tool: "start_export", Reason: domain.HoldExternal, Arguments: json.RawMessage(`{"secret":1}`), Correlation: "job-7", TokenHash: "abc", RequestedAt: t0, ExpiresAt: t0}, State: usecase.CallWaiting},
		}, nil
	})
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/calls", nil, bearer(e.token(t, "ada", domain.AudienceCustomer, domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"calls":[
		{"agent_id":"a1","call_id":"c2","tool":"pick_delivery_slot","reason":"client","arguments":{"day":"fri"},"to":{"participant":"p1"},"requested_at":"2026-09-13T12:00:00Z","expires_at":"2026-09-13T12:00:00Z","state":"answered"},
		{"agent_id":"a1","call_id":"c3","tool":"start_export","reason":"external","correlation":"job-7","requested_at":"2026-09-13T12:00:00Z","expires_at":"2026-09-13T12:00:00Z","state":"waiting"}]}`, rec.Body.String(),
		"an external call's arguments and token hash stay in the state")
}

// Every held call reaches the wire as the agent's held list.
func TestAgentJSONCarriesItsHeldCalls(t *testing.T) {
	e := newEnv(t)
	state := domain.WithHeld([]byte(`{}`), &domain.HoldState{Calls: []domain.HeldCall{
		{CallID: "c1", Tool: "refund", Reason: domain.HoldApproval, Arguments: json.RawMessage(`{"amount":250}`), Prompt: "over $100", RequestedAt: t0, ExpiresAt: t0},
		{CallID: "c2", Tool: "pick", Reason: domain.HoldClient, RequestedAt: t0, ExpiresAt: t0},
	}})
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{
			Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0, Grants: []domain.Grant{grant("alice", domain.ActionRead)}},
			Agents:  []domain.Agent{{ID: "a1", SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentRunning, State: state, Projection: domain.ProjectAgent(state), CreatedAt: t0}},
		}, nil
	})
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Agents []map[string]json.RawMessage `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.JSONEq(t, `[
		{"call_id":"c1","tool":"refund","reason":"approval","arguments":{"amount":250},"prompt":"over $100","requested_at":"2026-09-13T12:00:00Z","expires_at":"2026-09-13T12:00:00Z"},
		{"call_id":"c2","tool":"pick","reason":"client","arguments":{},"requested_at":"2026-09-13T12:00:00Z","expires_at":"2026-09-13T12:00:00Z"}]`, string(body.Agents[0]["held"]))
}

// An interrupted call held for approval (the resume rule's ask) is listed
// with its mark and the prompt that says why it waits.
func TestListCallsMarksAnInterruptedCall(t *testing.T) {
	e := newEnv(t)
	e.deps.ListCalls = callsFn(func(context.Context, string) ([]usecase.WaitingCall, error) {
		return []usecase.WaitingCall{{AgentID: "a1", Call: domain.HeldCall{CallID: "k1", Tool: "charge", Reason: domain.HoldApproval, Interrupted: true,
			Prompt: "charge was in flight", Arguments: json.RawMessage(`{"amount":1}`), RequestedAt: t0, ExpiresAt: t0}, State: usecase.CallWaiting}}, nil
	})
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/calls", nil, bearer(e.token(t, "ada", domain.AudienceCustomer, domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"calls":[{"agent_id":"a1","call_id":"k1","tool":"charge","reason":"approval","interrupted":true,"prompt":"charge was in flight","arguments":{"amount":1},
		"requested_at":"2026-09-13T12:00:00Z","expires_at":"2026-09-13T12:00:00Z","state":"waiting"}]}`, rec.Body.String())
}
