package httpapi_test

import (
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// holdOnTable commits a step holding calls on s1's table.
func holdOnTable(t *testing.T, e *env, calls ...domain.HeldCall) {
	t.Helper()
	c, ok, err := e.coord.ClaimAgent(ctx, "s1-table", "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: "s1-table", Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), State: domain.WithHeld(json.RawMessage(`{}`), &domain.HoldState{Calls: calls}), Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, "s1-table", c.Agent.Epoch))
}

// lastPayload is the payload of the last message due for s1's table.
func lastPayload(t *testing.T, e *env) string {
	t.Helper()
	return string(lastPosted(t, e).Payload)
}

// lastPosted is the table's newest due message: its payload as posted
// and its speaker on the field (defect pass P5).
func lastPosted(t *testing.T, e *env) domain.Message {
	t.Helper()
	due, err := e.coord.PeekDue(ctx, "s1-table", e.clock.Now())
	require.NoError(t, err)
	require.NotEmpty(t, due)
	return due[len(due)-1]
}

// Delegation (docs/2026-10-04-design-access.md §4 "Decided" 2; before, ?as=) on the
// message routes: a service identity naming a participant's subject in
// X-Arbor-On-Behalf-Of posts as that participant, recorded as the
// participant's speaker and posted_by the service, a user message and a
// client event alike; a player delegating is 403; a client event a player
// posts is stamped with its speaker, and a forged speaker or posted_by is 400.
func TestPostingOnBehalfOfAParticipant(t *testing.T) {
	e := newEnv(t)
	seedRoots(t, e)
	h := e.handler()
	rw := []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
	house := e.token(t, "house", domain.AudienceService, rw...)
	p2 := e.token(t, "cust-1", domain.AudienceCustomer, rw...)
	p3 := e.token(t, "cust-2", domain.AudienceCustomer, rw...)

	rec := do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/roots/table/messages", map[string]any{"payload": map[string]any{"text": "I open the door"}}, bearer(house), onBehalfOf("cust-1"))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"text":"I open the door","posted_by":"house"}`, lastPayload(t, e))
	assert.Equal(t, &domain.Speaker{Participant: "p2", Role: "player"}, lastPosted(t, e).Speaker)

	rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/agents/s1-table/messages", map[string]any{"kind": "client_event", "payload": map[string]any{"subtype": "rpg.roll", "total": 9}}, bearer(house), onBehalfOf("cust-2"))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"subtype":"rpg.roll","total":9,"posted_by":"house"}`, lastPayload(t, e))
	assert.Equal(t, &domain.Speaker{Participant: "p3", Role: "player"}, lastPosted(t, e).Speaker)

	rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/roots/table/messages", map[string]any{"payload": map[string]any{"text": "as you"}}, bearer(p3), onBehalfOf("cust-1"))
	assert.Equal(t, http.StatusForbidden, rec.Code, "a player never delegates")
	assert.Contains(t, rec.Body.String(), "auth.forbidden")

	rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/agents/s1-table/messages", map[string]any{"kind": "client_event", "payload": map[string]any{"subtype": "rpg.roll", "total": 12}}, bearer(p2))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"subtype":"rpg.roll","total":12}`, lastPayload(t, e))
	assert.Equal(t, &domain.Speaker{Participant: "p2", Role: "player"}, lastPosted(t, e).Speaker)
	for _, forged := range []map[string]any{
		{"subtype": "rpg.roll", "speaker": map[string]any{"participant": "p3", "role": "player"}},
		{"subtype": "rpg.roll", "posted_by": "the app"},
	} {
		rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/agents/s1-table/messages", map[string]any{"kind": "client_event", "payload": forged}, bearer(p2))
		assert.Equal(t, http.StatusBadRequest, rec.Code, "a client never names who spoke or posted: %v", forged)
	}
}

// A client call addressed to one participant (a per-call addressee, model.md
// §7.3c) is answered on Arbor's own route by that participant, or by a
// service delegated for them; another participant is refused by the core.
func TestAnswerCallPerCallAddressee(t *testing.T) {
	e := newEnv(t)
	seedRoots(t, e)
	h := e.handler()
	rw := []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
	house := e.token(t, "house", domain.AudienceService, rw...)
	p3 := e.token(t, "cust-2", domain.AudienceCustomer, rw...)
	holdOnTable(t, e,
		domain.HeldCall{CallID: "c1", Tool: "player_roll", Reason: domain.HoldClient, To: &domain.CallAddressee{Participant: "p2"}},
		domain.HeldCall{CallID: "c2", Tool: "player_roll", Reason: domain.HoldClient, To: &domain.CallAddressee{Participant: "p3"}},
	)
	roll := map[string]any{"result": map[string]any{"total": 9}}

	rec := do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/agents/s1-table/calls/c1", roll, bearer(p3))
	assert.Equal(t, http.StatusForbidden, rec.Code, "c1 waits on p2: %s", rec.Body.String())
	rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/agents/s1-table/calls/c1", roll, bearer(house), onBehalfOf("cust-2"))
	assert.Equal(t, http.StatusForbidden, rec.Code, "acting as one who is not the addressee: %s", rec.Body.String())

	rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/agents/s1-table/calls/c1", roll, bearer(house), onBehalfOf("cust-1"))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"total":9},"by":"cust-1","posted_by":"house"}`, lastPayload(t, e))

	rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/agents/s1-table/calls/c2", roll, bearer(p3))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"c2","kind":"result","result":{"total":9},"by":"cust-2"}`, lastPayload(t, e))
}

// The as parameter was removed (delegation is a header now), and a client
// that still sends it must hear so rather than post as itself (live RPG
// third run: `?as=<Ben>` from Ana was recorded as Ana, no error): any
// request carrying as on a route that honoured it is 400 req.invalid.params,
// naming the header; nothing is posted.
func TestTheRemovedAsParameterIsRefused(t *testing.T) {
	e := newEnv(t)
	seedRoots(t, e)
	h := e.handler()
	rw := []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
	house := e.token(t, "house", domain.AudienceService, rw...)
	p3 := e.token(t, "cust-2", domain.AudienceCustomer, rw...)
	before, err := e.coord.PeekDue(ctx, "s1-table", e.clock.Now())
	require.NoError(t, err)

	served := false
	e.deps.Modules = moduleRoutesFn(func(string, string, string) (httpapi.ModuleRoute, []string, bool) {
		return httpapi.ModuleRoute{Needs: domain.ModuleNeedsSession, Action: "counter.read", Serve: func(http.ResponseWriter, *http.Request, domain.ModuleAccess) error {
			served = true
			return nil
		}}, nil, true
	})
	h = e.handler()

	for _, c := range []struct{ method, path, token string }{
		// every route refuses it, not only a session's (review of 9703aa0,
		// findings 17, 18): the caller's own read, and a module's route
		{http.MethodGet, "/v1/me?as=cust-1", p3},
		{http.MethodGet, "/v1/apps/care/m/counter/value?session=s1&as=cust-1", house},
		{http.MethodPost, "/v1/apps/rpg/sessions/s1/roots/table/messages?as=cust-1", house},
		{http.MethodPost, "/v1/apps/rpg/sessions/s1/roots/table/messages?as=cust-1", p3},
		{http.MethodPost, "/v1/apps/rpg/sessions/s1/agents/s1-table/messages?as=", p3},
		{http.MethodGet, "/v1/apps/rpg/sessions/s1?as=cust-1", p3},
		{http.MethodGet, "/v1/apps/rpg/sessions/s1/outbox?as=cust-1", p3},
	} {
		rec := do(t, h, c.method, c.path, map[string]any{"payload": map[string]any{"text": "as Ben"}}, bearer(c.token))
		require.Equal(t, http.StatusBadRequest, rec.Code, "%s %s: %s", c.method, c.path, rec.Body.String())
		var body struct {
			Code    string `json:"code"`
			Reason  string `json:"reason"`
			Details []struct {
				Field string `json:"field"`
			} `json:"details"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "req.invalid.params", body.Code)
		assert.Contains(t, body.Reason, "removed")
		assert.Contains(t, body.Reason, "X-Arbor-On-Behalf-Of")
		require.Len(t, body.Details, 1)
		assert.Equal(t, "as", body.Details[0].Field)
	}
	after, err := e.coord.PeekDue(ctx, "s1-table", e.clock.Now())
	require.NoError(t, err)
	assert.Len(t, after, len(before), "nothing was posted")
	assert.False(t, served, "the module never saw it")

	rec := do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/roots/table/messages", map[string]any{"payload": map[string]any{"text": "as Ben"}}, bearer(house), onBehalfOf("cust-1"))
	assert.Equal(t, http.StatusAccepted, rec.Code, "the header is the way: %s", rec.Body.String())
}

// moduleRoutesFn answers every module route with one route.
type moduleRoutesFn func(module, method, path string) (httpapi.ModuleRoute, []string, bool)

func (f moduleRoutesFn) ModuleRoute(module, method, path string) (httpapi.ModuleRoute, []string, bool) {
	return f(module, method, path)
}
