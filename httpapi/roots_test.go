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

const rootsManifest = `{"app": "rpg", "session": {"roles": {"dm": {"max": 1, "principal": true}, "player": {"max": 4}}, "exposed": ["table", "whisper"]}, "roots": ["table", "whisper"],
  "agents": {"table": {"modules": {}, "participants": ["player", "dm"]},
             "whisper": {"modules": {}, "participants": ["player"], "instance": "participant"}}}`

// seedRoots wires the route-mode use cases over the env's store and seeds
// session s1 of rpg v1: the dm p1 (emp-1) and players p2 (cust-1) and p3
// (cust-2), the grants CreateSession would derive.
func seedRoots(t *testing.T, e *env) {
	t.Helper()
	ids := memory.NewIDGen("r")
	e.deps.PostMessage = usecase.PostMessage{Coord: e.coord, Clock: e.clock, IDs: ids}
	e.deps.Roots = usecase.Roots{Coord: e.coord, Clock: e.clock, IDs: ids}
	e.deps.GetSession = usecase.GetSession{Coord: e.coord}
	role := func(r string) domain.Principal { return domain.Principal{Kind: domain.PrincipalRole, Value: r} }
	pt := []domain.Action{domain.ActionPost, domain.ActionTail}
	ses := domain.Session{
		ID: "s1",
		Definition: domain.Definition{App: "rpg", Release: "1.0.0", Manifest: json.RawMessage(rootsManifest),
			Params: json.RawMessage(`{"exposure": {"whisper": {}}}`)}, // the exposed instanced root, as the open pins it
		Status:     domain.SessionRunning,
		CreatedAt:  t0,
		EntryAgent: "s1-table",
		Grants: []domain.Grant{
			{Principal: role("player"), Actions: pt, AgentID: "s1-table"},
			{Principal: role("dm"), Actions: pt, AgentID: "s1-table"},
			{Principal: role("player"), Actions: pt, Definition: "whisper", Instance: domain.InstanceParticipant},
		},
		Participants: []domain.Participant{
			{ID: "p1", Role: "dm", Subject: "emp-1", Audience: domain.AudienceEmployee, JoinedAt: t0},
			{ID: "p2", Role: "player", Subject: "cust-1", Audience: domain.AudienceCustomer, JoinedAt: t0},
			{ID: "p3", Role: "player", Subject: "cust-2", Audience: domain.AudienceCustomer, JoinedAt: t0},
		},
	}
	table := domain.Agent{ID: "s1-table", Name: "table", SessionID: "s1", DefinitionURN: "rpg:table:1", Status: domain.AgentRunning, CreatedAt: t0, MaxLifetimeAt: t0.Add(1e12),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}} // exposed: the session declaration lists it
	require.NoError(t, e.coord.CreateSession(ctx, ses, []domain.Agent{table}, nil, nil))
}

func TestRootsRoutes(t *testing.T) {
	e := newEnv(t)
	seedRoots(t, e)
	h := e.handler()
	rw := []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
	dm := e.token(t, "emp-1", domain.AudienceEmployee, rw...)
	p2 := e.token(t, "cust-1", domain.AudienceCustomer, rw...)
	p3 := e.token(t, "cust-2", domain.AudienceCustomer, rw...)
	msg := map[string]any{"payload": map[string]any{"text": "psst"}}

	rec := do(t, h, http.MethodGet, "/v1/apps/rpg/sessions/s1/roots/whisper", nil, bearer(p2))
	assert.Equal(t, http.StatusNotFound, rec.Code, "no instance until the first post: %s", rec.Body.String())
	assert.Contains(t, rec.Body.String(), "not_found.instance")

	rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/roots/whisper/messages", msg, bearer(p2))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	var posted struct {
		AgentID string `json:"agent_id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &posted))
	require.NotEmpty(t, posted.AgentID)

	rec = do(t, h, http.MethodGet, "/v1/apps/rpg/sessions/s1/roots/whisper", nil, bearer(p2))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var root struct {
		Name     string `json:"name"`
		Instance string `json:"instance"`
		Key      string `json:"key"`
		Agent    struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Definition  string `json:"definition"`
			InstanceKey string `json:"instance_key"`
		} `json:"agent"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &root))
	assert.Equal(t, "whisper", root.Name)
	assert.Equal(t, "participant", root.Instance)
	assert.Equal(t, "p2", root.Key)
	assert.Equal(t, posted.AgentID, root.Agent.ID)
	assert.Equal(t, "whisper[p2]", root.Agent.Name)
	assert.Equal(t, "whisper", root.Agent.Definition)
	assert.Equal(t, "p2", root.Agent.InstanceKey)

	rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/roots/whisper/messages", msg, bearer(p3))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	var other struct {
		AgentID string `json:"agent_id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &other))
	assert.NotEqual(t, posted.AgentID, other.AgentID, "each player reaches its own instance")

	rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/agents/"+other.AgentID+"/messages", msg, bearer(p2))
	assert.Equal(t, http.StatusForbidden, rec.Code, "never another player's instance, even by id")
	rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/roots/whisper/messages", msg, bearer(dm))
	assert.Equal(t, http.StatusForbidden, rec.Code, "the dm's role holds no grant on whisper")
	rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/roots/whisper/messages", msg, bearer(dm), onBehalfOf("cust-1"))
	assert.Equal(t, http.StatusForbidden, rec.Code, "an operator's delegation is a --dev tool")

	// The singleton by name.
	rec = do(t, h, http.MethodPost, "/v1/apps/rpg/sessions/s1/roots/table/messages", msg, bearer(p2))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"agent_id":"s1-table"`)

	// The session read: the caller's instances only, its key, and the
	// rows' definition and key.
	rec = do(t, h, http.MethodGet, "/v1/apps/rpg/sessions/s1", nil, bearer(p2))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var read struct {
		Session struct {
			Roots     map[string]string `json:"roots"`
			Instances map[string][]struct {
				Key     string `json:"key"`
				AgentID string `json:"agent_id"`
				Status  string `json:"status"`
			} `json:"instances"`
			Me struct {
				Instances map[string]string `json:"instances"`
			} `json:"me"`
		} `json:"session"`
		Agents []struct {
			ID          string `json:"id"`
			Definition  string `json:"definition"`
			InstanceKey string `json:"instance_key"`
		} `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &read))
	assert.Equal(t, map[string]string{"table": "s1-table"}, read.Session.Roots)
	require.Len(t, read.Session.Instances["whisper"], 1)
	assert.Equal(t, "p2", read.Session.Instances["whisper"][0].Key)
	assert.Equal(t, posted.AgentID, read.Session.Instances["whisper"][0].AgentID)
	assert.Equal(t, map[string]string{"whisper": "p2"}, read.Session.Me.Instances)
	require.Len(t, read.Agents, 2, "the table and the caller's own whisper")
	for _, a := range read.Agents {
		if a.ID == posted.AgentID {
			assert.Equal(t, "whisper", a.Definition)
			assert.Equal(t, "p2", a.InstanceKey)
		}
	}

	stranger := e.token(t, "cust-9", domain.AudienceCustomer, rw...)
	rec = do(t, h, http.MethodGet, "/v1/apps/rpg/sessions/s1/roots/whisper/events", nil, bearer(stranger))
	assert.Equal(t, http.StatusForbidden, rec.Code, "no read, no tail")
	rec = do(t, h, http.MethodGet, "/v1/apps/rpg/sessions/s1/roots/nope", nil, bearer(p2))
	assert.Equal(t, http.StatusNotFound, rec.Code)
}
