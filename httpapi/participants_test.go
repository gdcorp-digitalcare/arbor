package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

const participantsManifest = `{"app": "demo", "roots": ["root"], "session": {"roles": {"customer": {"max": 1, "principal": true}, "staff": {"max": 2, "join": "invite"}, "observer": {"max": 2}}, "exposed": ["root"]},
  "agents": {"root": {"modules": {}, "participants": ["customer", "staff"]}}}`

// seedParticipants wires the participant use cases over the env's store and
// seeds session s1 of demo v1, whose anonymous creator is p1.
func seedParticipants(t *testing.T, e *env) {
	t.Helper()
	ids := memory.NewIDGen("m")
	e.deps.JoinParticipant = usecase.JoinParticipant{Coord: e.coord, Clock: e.clock, IDs: ids}
	e.deps.LeaveParticipant = usecase.LeaveParticipant{Coord: e.coord, Clock: e.clock, IDs: ids}
	e.deps.IdentifyParticipant = usecase.IdentifyParticipant{Coord: e.coord, Clock: e.clock, IDs: ids}
	e.deps.ListParticipants = usecase.ListParticipants{}
	e.deps.GetSession = usecase.GetSession{Coord: e.coord}
	// a session token carries no scopes; the node's authorizer gives them
	e.deps.Authorizer = scopesFn(func(domain.Identity) []string {
		return []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
	})
	params, err := json.Marshal(domain.SessionParams{Roles: map[string][]domain.Admit{
		"customer": []domain.Admit{domain.AdmitAudience(domain.AudienceAnonymous)}, "staff": []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)}, "observer": []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)}}})
	require.NoError(t, err)
	ses := domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "demo", Release: "1.0.0", Manifest: json.RawMessage(participantsManifest), Params: params},
		Status:     domain.SessionRunning,
		CreatedAt:  t0,
		Grants: []domain.Grant{
			{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "customer"}, Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: "s1-a1"},
			{Principal: domain.Principal{Kind: domain.PrincipalAudience, Value: "service"}, Actions: []domain.Action{domain.ActionGrant}},
		},
		Participants: []domain.Participant{{ID: "p1", Role: "customer", Subject: domain.SessionTokenSubject("s1"), Audience: domain.AudienceAnonymous, JoinedAt: t0}},
	}
	agent := domain.Agent{ID: "s1-a1", Name: "root", SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentRunning, CreatedAt: t0}
	require.NoError(t, e.coord.CreateSession(ctx, ses, []domain.Agent{agent}, nil, nil))
}

func participantOf(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var out struct {
		Participant map[string]any `json:"participant"`
	}
	require.NoError(t, json.Unmarshal(body, &out))
	return out.Participant
}

func TestParticipantsRoutes(t *testing.T) {
	e := newEnv(t)
	seedParticipants(t, e)
	h := e.handler()
	rw := []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
	sessionTok, err := e.iss.MintSessionToken(ctx, "s1")
	require.NoError(t, err)
	emp := e.token(t, "emp-1", domain.AudienceEmployee, rw...)
	svc := e.token(t, "svc-1", domain.AudienceService, rw...)
	cust := e.token(t, "cust-1", domain.AudienceCustomer, rw...)
	stranger := e.token(t, "cust-2", domain.AudienceCustomer, rw...)

	// The creator lists the session's participants.
	rec := do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/participants", nil, bearer(sessionTok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"participants": [{"id": "p1", "role": "customer", "subject": "session:s1", "audience": "anonymous", "joined_at": "2026-09-13T12:00:00Z"}]}`, rec.Body.String())
	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/participants", nil, bearer(stranger))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// Self-join as observer; the role and name come from the body.
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/participants", map[string]any{"role": "observer", "name": "Olive"}, bearer(emp))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"participant": {"id": "p2", "role": "observer", "subject": "emp-1", "audience": "employee", "name": "Olive", "joined_at": "2026-09-13T12:00:00Z"}}`, rec.Body.String())

	// Invite: a session.grant holder names the subject.
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/participants", map[string]any{"role": "staff", "subject": "s-1"}, bearer(emp))
	assert.Equal(t, http.StatusForbidden, rec.Code, "an observer may not invite")
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/participants", map[string]any{"role": "staff", "subject": "s-1", "audience": "employee"}, bearer(svc))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "p3", participantOf(t, rec.Body.Bytes())["id"])
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/participants", map[string]any{"role": "staff", "subject": "s-1"}, bearer(svc))
	require.Equal(t, http.StatusCreated, rec.Code, "the retry of a join that landed is answered: "+rec.Body.String())
	assert.JSONEq(t, `{"participant": {"id": "p3", "role": "staff", "subject": "s-1", "audience": "employee", "joined_at": "2026-09-13T12:00:00Z"}, "repeated": true}`, rec.Body.String())
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/participants", map[string]any{"role": "observer", "subject": "s-1", "audience": "employee"}, bearer(svc))
	assert.Equal(t, http.StatusConflict, rec.Code, "already present in another role")
	assert.Equal(t, domain.CodeParticipantPresent, decodeErr(t, rec, http.StatusConflict).Code)
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/participants", map[string]any{"role": 7}, bearer(svc))
	assert.Equal(t, http.StatusBadRequest, rec.Code, "shape is checked at the edge")

	// Leave.
	rec = do(t, h, http.MethodDelete, "/v1/apps/demo/sessions/s1/participants/p3", nil, bearer(svc))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "2026-09-13T12:00:00Z", participantOf(t, rec.Body.Bytes())["left_at"])
	rec = do(t, h, http.MethodDelete, "/v1/apps/demo/sessions/s1/participants/p2", nil, bearer(cust))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// Identify: the signed-in customer proves the session token.
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/participants/p1/identify", nil, bearer(cust))
	assert.Equal(t, http.StatusForbidden, rec.Code, "no session token, no proof")
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/participants/p1/identify", nil, bearer(cust), header("X-Arbor-Session-Token", "garbage"))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/participants/p1/identify", nil, bearer(cust), header("X-Arbor-Session-Token", emp))
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "a user token is no session token")
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/participants/p1/identify", nil, bearer(cust), header("X-Arbor-Session-Token", sessionTok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	p := participantOf(t, rec.Body.Bytes())
	assert.Equal(t, "cust-1", p["subject"])
	assert.Equal(t, "customer", p["audience"])
	rec = do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/participants/p1/identify", map[string]any{"subject": "cust-9", "audience": "customer"}, bearer(svc))
	assert.Equal(t, domain.CodeSessionPrincipal, decodeErr(t, rec, http.StatusConflict).Code)

	// The session JSON carries the participants.
	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(cust))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got struct {
		Session struct {
			Participants []map[string]any `json:"participants"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Len(t, got.Session.Participants, 3)
	assert.Equal(t, "cust-1", got.Session.Participants[0]["subject"])
	assert.NotNil(t, got.Session.Participants[2]["left_at"])

	// The rows keep each identity's scopes (model.md §4.1); the wire never shows them.
	ses, err := e.coord.GetSession(ctx, "s1")
	require.NoError(t, err)
	assert.NotEmpty(t, ses.Participants[1].Scopes, "the self-join recorded the employee's scopes")
	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/participants", nil, bearer(cust))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "scopes")
	for _, p := range got.Session.Participants {
		assert.NotContains(t, p, "scopes")
	}
}

func TestParticipantsRoutesUnwired(t *testing.T) {
	e := newEnv(t)
	e.seedSession(t, "s1")
	// an operator, whom the route admits, reaches the unwired use case
	tok := e.token(t, "emp-1", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsReadAll)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/participants", nil, bearer(tok))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
}
