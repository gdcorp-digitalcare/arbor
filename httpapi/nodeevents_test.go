package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type readNodeEventsFn func(context.Context, usecase.ReadNodeEventsQuery) (usecase.ReadNodeEventsResult, error)

func (f readNodeEventsFn) Do(ctx context.Context, q usecase.ReadNodeEventsQuery) (usecase.ReadNodeEventsResult, error) {
	return f(ctx, q)
}

// GET /v1/admin/nodes/{id}/events renders the node's window: the node, the
// events oldest first (id, at, kind, fields), and the cursor for the next read.
func TestReadNodeEventsWireShape(t *testing.T) {
	e := newEnv(t)
	var got usecase.ReadNodeEventsQuery
	e.deps.ReadNodeEvents = readNodeEventsFn(func(_ context.Context, q usecase.ReadNodeEventsQuery) (usecase.ReadNodeEventsResult, error) {
		got = q
		return usecase.ReadNodeEventsResult{Events: []usecase.NodeEventEntry{
			{ID: domain.StreamID{Major: 1000, Minor: 0}, NodeEvent: domain.NodeEvent{At: t0, Node: "node-a", Kind: domain.NodeEventPoll,
				Fields: map[string]string{"due": "1", "claimed": "1", "skipped": "0", "held": "0"}}},
			{ID: domain.StreamID{Major: 1000, Minor: 1}, NodeEvent: domain.NodeEvent{At: t0.Add(time.Millisecond), Node: "node-a", Kind: domain.NodeEventStart}},
		}, Next: "1000-1"}, nil
	})
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/nodes/node-a/events?after=999-0&limit=20", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.ReadNodeEventsQuery{Node: "node-a", After: "999-0", Limit: 20}, got)
	assert.JSONEq(t, `{"node": "node-a", "events": [
		{"id": "1000-0", "at": "2026-09-13T12:00:00Z", "kind": "poll", "fields": {"due": "1", "claimed": "1", "skipped": "0", "held": "0"}},
		{"id": "1000-1", "at": "2026-09-13T12:00:00.001Z", "kind": "node_start", "fields": {}}
	], "next": "1000-1"}`, rec.Body.String())

	// ?window names the window; the use case validates the name
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/nodes/node-a/events?window=notices", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.ReadNodeEventsQuery{Node: "node-a", Window: domain.NodeWindowNotices}, got)

	// shape errors at the edge; admin:read required; unwired is 503
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/nodes/node-a/events?limit=many", nil, bearer(tok)), http.StatusBadRequest)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/nodes/node-a/events?follow=maybe", nil, bearer(tok)), http.StatusBadRequest)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/nodes/node-a/events", nil), http.StatusUnauthorized)
	e.deps.ReadNodeEvents = nil
	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/nodes/node-a/events", nil, bearer(tok)), http.StatusServiceUnavailable)
	assert.Equal(t, "unavailable.node_events", env.Code)
}

// ?window=notices reads the notices' window, and an unknown window is
// refused as invalid params naming the field.
func TestReadNodeEventsReadsTheNoticesWindow(t *testing.T) {
	e := newEnv(t)
	e.deps.ReadNodeEvents = usecase.ReadNodeEvents{Streams: e.eph, Clock: e.clock}
	ev := domain.NodeEvent{At: e.clock.Now(), Node: "node-a", Kind: domain.NodeEventNotice, Fields: map[string]string{"agent.id": "a1", "outcome": "resident", "state": "in_turn"}}
	id, err := e.eph.AppendStream(ctx, domain.NodeNoticesKey("node-a"), nil, ev.StreamFields(), domain.AppendOpts{MaxLen: 500, TTL: time.Hour}, e.clock.Now())
	require.NoError(t, err)
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/nodes/node-a/events?window=notices", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"node": "node-a", "events": [
		{"id": "`+id.String()+`", "at": "2026-09-13T12:00:00Z", "kind": "notice", "fields": {"agent.id": "a1", "outcome": "resident", "state": "in_turn"}}
	], "next": "`+id.String()+`"}`, rec.Body.String())

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/nodes/node-a/events", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"node": "node-a", "events": [], "next": "0-0"}`, rec.Body.String(), "the events' window holds no notice")

	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/nodes/node-a/events?window=everything", nil, bearer(tok)), http.StatusBadRequest)
	assert.Equal(t, domain.CodeInvalidParams, env.Code)
}

// With follow=true the window streams as node_event frames: the newest 50
// first, then each event as it lands.
func TestReadNodeEventsFollows(t *testing.T) {
	e := newEnv(t)
	e.deps.ReadNodeEvents = usecase.ReadNodeEvents{Streams: e.eph, Clock: e.clock}
	add := func(kind string, fields map[string]string) domain.StreamID {
		ev := domain.NodeEvent{At: e.clock.Now(), Node: "node-a", Kind: kind, Fields: fields}
		id, err := e.eph.AppendStream(ctx, domain.NodeEventsKey("node-a"), nil, ev.StreamFields(), domain.AppendOpts{MaxLen: 500, TTL: time.Hour}, e.clock.Now())
		require.NoError(t, err)
		return id
	}
	for range 60 {
		add(domain.NodeEventPoll, map[string]string{"idle_ticks": "10"})
	}
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead)
	c := openSSE(t, srv, "/v1/admin/nodes/node-a/events?follow=true", tok)
	require.Equal(t, http.StatusOK, c.resp.StatusCode)
	assert.Equal(t, "text/event-stream", c.resp.Header.Get("Content-Type"))
	for i := range 50 {
		f := c.next(t)
		assert.Contains(t, f, "event: node_event\nid: ", "frame %d", i)
		assert.Contains(t, f, `"kind":"poll"`)
	}

	id := add(domain.NodeEventClaim, map[string]string{"agent.id": "a1"})
	assert.Equal(t, "event: node_event\nid: "+id.String()+"\ndata: {\"id\":\""+id.String()+"\",\"at\":\"2026-09-13T12:00:00Z\",\"kind\":\"claim\",\"fields\":{\"agent.id\":\"a1\"}}", c.next(t))

	// A follower with a cursor starts after it.
	c2 := openSSE(t, srv, "/v1/admin/nodes/node-a/events?follow=true&after="+id.String(), tok)
	id2 := add(domain.NodeEventHibernate, map[string]string{"agent.id": "a1"})
	f := c2.next(t)
	assert.Contains(t, f, "id: "+id2.String())
	assert.Contains(t, f, `"kind":"hibernate"`)
}
