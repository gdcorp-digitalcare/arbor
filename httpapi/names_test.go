package httpapi_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// An agent's name, summary and task status (model.md §7.3a) reach the wire,
// the last two read from its projection, never its state (domain.Shown);
// an agent without them carries none of the keys.
func TestAgentJSONCarriesNameSummaryAndTaskStatus(t *testing.T) {
	e := newEnv(t)
	at := t0.Add(2 * time.Minute)
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{
			Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0, Grants: []domain.Grant{grant("alice", domain.ActionRead)}},
			Agents: []domain.Agent{
				{ID: "a1", SessionID: "s1", ParentID: "a0", DefinitionURN: "demo:researcher:1", Status: domain.AgentRunning, CreatedAt: t0,
					Name: "dns-ttl", Projection: domain.ProjectAgent(domain.UpdateAgentState(nil, func(s *domain.AgentState) {
						s.Summary, s.Status = "Explain TTL for a small shop", &domain.TaskStatus{Text: "reported", At: at, By: domain.TaskStatusByPlatform}
					}))},
				{ID: "a2", SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentRunning, CreatedAt: t0},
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
	assert.JSONEq(t, `"dns-ttl"`, string(body.Agents[0]["name"]))
	assert.JSONEq(t, `"Explain TTL for a small shop"`, string(body.Agents[0]["summary"]))
	assert.JSONEq(t, `{"text":"reported","at":"2026-09-13T12:02:00Z","by":"platform"}`, string(body.Agents[0]["task_status"]))
	for _, k := range []string{"name", "summary", "task_status"} {
		assert.NotContains(t, body.Agents[1], k)
	}
}

// A follower gets the agent frame again when its task status changes, with
// the status on it.
func TestReadLedgerFollowsTaskStatus(t *testing.T) {
	e, _ := ledgerEnv(t)
	e.deps.LedgerPoll = 5 * time.Millisecond
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
	ag, err := e.coord.GetAgent(ctx, "s1-a1")
	require.NoError(t, err)
	require.NoError(t, e.coord.ReleaseLease(ctx, "s1-a1", ag.Epoch))
	c, ok, err := e.coord.ClaimAgent(ctx, "s1-a1", "node-a", time.Minute, t0.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, ok)

	sse := openSSE(t, srv, "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms", tok)
	require.Equal(t, http.StatusOK, sse.resp.StatusCode)
	for !strings.Contains(sse.next(t), `"entry":"step"`) {
	}

	st := domain.TaskStatus{Text: "reading RFC 2308", At: t0.Add(time.Minute), By: domain.TaskStatusByAgent}
	state := domain.UpdateAgentState(c.Agent.State, func(a *domain.AgentState) { a.Status = &st })
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: "s1-a1", Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`),
		State: state, Projection: domain.ProjectAgent(state), Send: []domain.Send{domain.StatusSend("s1-a1", st)}}}, t0.Add(time.Minute)))
	for i := 0; ; i++ {
		require.Less(t, i, 10, "no agent frame with the task status")
		f := sse.next(t)
		if strings.Contains(f, "event: agent") {
			assert.Contains(t, f, `"task_status":{"text":"reading RFC 2308"`)
			break
		}
	}
}
