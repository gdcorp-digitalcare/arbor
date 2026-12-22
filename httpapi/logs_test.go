package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

type readLogsFn func(context.Context, domain.LogQuery) (usecase.ReadLogsResult, error)

func (f readLogsFn) Do(ctx context.Context, _ domain.Caller, q domain.LogQuery) (usecase.ReadLogsResult, error) {
	return f(ctx, q)
}

// GET /v1/apps/{app}/sessions/{id}/logs renders the lines newest last and the cursor
// to read on from.
func TestReadLogsWireShape(t *testing.T) {
	e := newEnv(t)
	var got domain.LogQuery
	e.deps.ReadLogs = readLogsFn(func(_ context.Context, q domain.LogQuery) (usecase.ReadLogsResult, error) {
		got = q
		return usecase.ReadLogsResult{Logs: []domain.LogLine{
			{ID: "1757764800000000000-0", At: t0, Level: "info", Msg: "turned", AgentID: "a1", Epoch: 2, Step: 1,
				TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", SpanID: "00f067aa0ba902b7", Source: "script", Attrs: map[string]string{"n": "1"}},
			{ID: "1757764800000000000-1", At: t0, Level: "warn", Msg: "slow", Source: "runtime"},
		}, Next: "1757764800000000000-1"}, nil
	})
	tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsReadAll)

	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/logs?agent=a1&level=info&after=5-0&limit=20", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, domain.LogQuery{SessionID: "s1", AgentID: "a1", MinLevel: "info", After: "5-0", Limit: 20}, got)
	assert.JSONEq(t, `{"logs": [
		{"id": "1757764800000000000-0", "at": "2026-09-13T12:00:00Z", "level": "info", "msg": "turned", "agent_id": "a1", "epoch": 2, "step": 1,
		 "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736", "span_id": "00f067aa0ba902b7", "source": "script", "attrs": {"n": "1"}},
		{"id": "1757764800000000000-1", "at": "2026-09-13T12:00:00Z", "level": "warn", "msg": "slow", "source": "runtime", "attrs": {}}
	], "next": "1757764800000000000-1"}`, rec.Body.String())

	// shape errors at the edge; sessions:read required; unwired is 503
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/logs?limit=many", nil, bearer(tok)), http.StatusBadRequest)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/logs?follow=maybe", nil, bearer(tok)), http.StatusBadRequest)
	none := e.token(t, "alice", domain.AudienceCustomer)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/logs", nil, bearer(none)), http.StatusForbidden)
	e.deps.ReadLogs = nil
	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/logs", nil, bearer(tok)), http.StatusServiceUnavailable)
	assert.Equal(t, "unavailable.logs", env.Code)
}

func TestLogsRouteIsListed(t *testing.T) {
	var found *httpapi.Route
	for _, r := range httpapi.Routes() {
		if r.Name == "logs.read" {
			found = &r
		}
	}
	require.NotNil(t, found, "the UI allowlist reads Routes(): /v1/apps/demo/sessions/${id}/logs")
	assert.Equal(t, httpapi.Route{Method: http.MethodGet, Pattern: "/v1/apps/{app}/sessions/{id}/logs", Name: "logs.read", Access: httpapi.Access{Class: httpapi.Participants, Scope: domain.ScopeSessionsRead, Actions: []domain.Action{domain.ActionLedgerRead}}}, *found)
}

// memLogs is a growing list of lines, read by cursor (lines' IDs sort).
type memLogs struct {
	mu    sync.Mutex
	lines []domain.LogLine
}

func (m *memLogs) add(l domain.LogLine) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lines = append(m.lines, l)
}

func (m *memLogs) QueryLogs(_ context.Context, q domain.LogQuery) ([]domain.LogLine, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.LogLine
	for _, l := range m.lines {
		if l.ID > q.After {
			out = append(out, l)
		}
	}
	return out, nil
}

// With follow=true the lines stream as log frames, the first read and then
// whatever the poll finds; the read rule is the session's.
func TestReadLogsFollows(t *testing.T) {
	e := newEnv(t)
	e.seedSession(t, "s1", grant("alice", domain.ActionRead))
	logs := &memLogs{}
	logs.add(domain.LogLine{ID: "a", At: t0, Level: "info", Msg: "first", Source: "script"})
	e.deps.ReadLogs = usecase.ReadLogs{Logs: logs}
	e.deps.LogPoll = 10 * time.Millisecond
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)

	bob := e.token(t, "bob", domain.AudienceCustomer, domain.ScopeSessionsRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/logs", nil, bearer(bob))
	assert.Equal(t, http.StatusForbidden, rec.Code, "no read grant")

	// alice holds the read grant, but logs are the journal (model.md §4
	// "What a participant reads"): an operator's read
	alice := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/logs", nil, bearer(alice))
	assert.Equal(t, http.StatusForbidden, rec.Code, "a reader who is no operator")

	tok := e.token(t, "olga", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsReadAll)
	c := openSSE(t, srv, "/v1/apps/demo/sessions/s1/logs?follow=true", tok)
	require.Equal(t, http.StatusOK, c.resp.StatusCode)
	assert.Equal(t, "text/event-stream", c.resp.Header.Get("Content-Type"))
	assert.Equal(t, `event: log
id: a
data: {"id":"a","at":"2026-09-13T12:00:00Z","level":"info","msg":"first","source":"script","attrs":{}}`, c.next(t))

	logs.add(domain.LogLine{ID: "b", At: t0, Level: "warn", Msg: "second", AgentID: "s1-a1", Source: "loop"})
	f := c.next(t)
	assert.Contains(t, f, "event: log\nid: b\n")
	assert.Contains(t, f, `"msg":"second"`)
	// the poll does not send a line twice: a later line is the next frame
	// (a sentinel, not a pause)
	logs.add(domain.LogLine{ID: "c", At: t0, Level: "info", Msg: "third", Source: "loop"})
	assert.Contains(t, c.next(t), "event: log\nid: c\n")
}
