package httpapi_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A tail heals itself from the durable outbox (docs/read-write.md §10),
// through the real handler: a tail opened with a cursor is sent every
// durable entry after it, once and in order, whatever happened to the
// stream (trimmed past a connected reader, expired while the client was
// away, gone with a restart); the node's window is told each heal
// (tail_healed), and a gap frame (tail_gap) only when the store cannot
// supply. A tail opened with no cursor is from now, as before.

// nodeEvents records what the edge hands the node's event window
// (Deps.NodeEvent).
type nodeEvents struct {
	mu     sync.Mutex
	events []domain.NodeEvent
}

func (r *nodeEvents) emit(kind string, fields map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, domain.NodeEvent{Kind: kind, Fields: fields})
}

func (r *nodeEvents) of(kind string) []domain.NodeEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []domain.NodeEvent
	for _, e := range r.events {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// heldReads is the memory ephemeral store with a test's hand on the tail:
// an armed hold keeps the next ReadStreams from returning until released,
// as a reader blocked on a slow client keeps its next read from starting;
// and it counts the StreamInfo calls the tail makes.
type heldReads struct {
	*memory.EphemeralStore
	mu       sync.Mutex
	hold     chan struct{} // armed: the next read's return waits for it
	held     chan struct{} // told when a read is held
	infos    int
	expiries int // StreamExpiry calls, on any key
	watched  domain.Key
}

func (h *heldReads) holdNext() chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hold = make(chan struct{})
	return h.hold
}

func (h *heldReads) ReadStreams(ctx context.Context, reads []domain.StreamRead, limit int, block bool, now time.Time) ([]domain.StreamBatch, error) {
	b, err := h.EphemeralStore.ReadStreams(ctx, reads, limit, block, now)
	h.mu.Lock()
	hold := h.hold
	h.hold = nil
	h.mu.Unlock()
	if hold != nil {
		h.held <- struct{}{}
		select {
		case <-hold:
		case <-ctx.Done():
		}
	}
	return b, err
}

func (h *heldReads) StreamInfo(ctx context.Context, key domain.Key, now time.Time) (domain.StreamInfo, error) {
	if key == h.watched {
		h.mu.Lock()
		h.infos++
		h.mu.Unlock()
	}
	return h.EphemeralStore.StreamInfo(ctx, key, now)
}

func (h *heldReads) StreamExpiry(ctx context.Context, key domain.Key, now time.Time) (time.Time, error) {
	h.mu.Lock()
	h.expiries++
	h.mu.Unlock()
	return h.EphemeralStore.StreamExpiry(ctx, key, now)
}

func (h *heldReads) expiryCalls() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.expiries
}

func (h *heldReads) infoCalls() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.infos
}

func recv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

// backlogSpy is the coordination store with the heal's reads counted
// (StreamBacklog with Delivered) and the next one holdable.
type backlogSpy struct {
	*memory.CoordinationStore
	mu     sync.Mutex
	reads  int
	holdAt int           // the heal read to hold (1 the first; 0 none)
	hold   chan struct{} // closed: the held read goes on
	held   chan struct{} // told when it is held
}

func (s *backlogSpy) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	if q.Delivered {
		s.mu.Lock()
		s.reads++
		held := s.reads == s.holdAt
		s.mu.Unlock()
		if held {
			s.held <- struct{}{}
			<-s.hold
		}
	}
	return s.CoordinationStore.StreamBacklog(ctx, q)
}

func (s *backlogSpy) healReads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

// healEnv is sseEnv with the node's events recorded, the store's heal
// reads counted (spy) and the tail's stream reads holdable (held).
type healEnv struct {
	*env
	srv  *httptest.Server
	tok  string
	rec  *nodeEvents
	spy  *backlogSpy
	held *heldReads
	n    int
}

const healTTL = time.Hour

func newHealEnv(t *testing.T, opts ...func(*healEnv)) *healEnv {
	t.Helper()
	e := newEnv(t)
	h := &healEnv{env: e, rec: &nodeEvents{}}
	e.deps.NodeEvent = h.rec.emit
	h.spy = &backlogSpy{CoordinationStore: e.coord, held: make(chan struct{}, 1), hold: make(chan struct{})}
	h.held = &heldReads{EphemeralStore: e.eph, held: make(chan struct{}, 1), watched: domain.OutboxStreamKey("s1", "s1-a1")}
	e.deps.Tail = usecase.Tail{Coord: h.spy, Ephemeral: h.held, Clock: e.clock}
	e.seedSession(t, "s1", grant("alice", domain.ActionTail))
	for _, o := range opts {
		o(h)
	}
	h.srv = httptest.NewServer(e.handler())
	t.Cleanup(h.srv.Close)
	h.tok = e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)
	return h
}

// replies commits n replies of the root to everyone, each a step of its
// own, numbered on (r1, r2, ...), and is their positions: rows in the
// store, on no stream until a pump.
func (h *healEnv) replies(t *testing.T, n int) []int64 {
	t.Helper()
	var out []int64
	for i := 0; i < n; i++ {
		h.n++
		out = append(out, h.reply(t, `{"text":"r`+strconv.Itoa(h.n)+`"}`, ""))
	}
	return out
}

func (h *healEnv) reply(t *testing.T, payload, trace string) int64 {
	t.Helper()
	now := h.clock.Now()
	c, ok, err := h.coord.ClaimAgent(ctx, "s1-a1", "node-a", time.Minute, now)
	require.NoError(t, err)
	require.True(t, ok)
	send := domain.OutboxSend(domain.OutboxEvent{AgentID: "s1-a1", Epoch: c.Agent.Epoch, Kind: "reply", Payload: json.RawMessage(payload), TraceContext: trace})
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "s1-a1", Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Send: []domain.Send{send}, Done: true}}, now))
	require.NoError(t, h.coord.ReleaseLease(ctx, "s1-a1", c.Agent.Epoch))
	rows, err := h.coord.StreamBacklog(ctx, domain.StreamQuery{Session: "s1", Stream: "s1-a1", Delivered: true})
	require.NoError(t, err)
	return rows[len(rows)-1].Pos
}

// pump appends the backlog to the root's stream as the node's pump does
// (domain.StreamFields, then the mark), the stream bounded at maxLen.
func (h *healEnv) pump(t *testing.T, maxLen int) {
	t.Helper()
	backlog, err := h.coord.StreamBacklog(ctx, domain.StreamQuery{Session: "s1"})
	require.NoError(t, err)
	for _, e := range backlog {
		id := domain.StreamEntryID(e.Pos)
		_, err := h.eph.AppendStream(ctx, domain.OutboxStreamKey("s1", e.Stream), &id, domain.StreamFields(e), domain.AppendOpts{MaxLen: maxLen, TTL: healTTL}, h.clock.Now())
		require.NoError(t, err)
		require.NoError(t, h.coord.MarkDelivered(ctx, e.Binding, e.Pos, h.clock.Now()))
	}
}

func (h *healEnv) drop(t *testing.T) {
	t.Helper()
	require.NoError(t, h.eph.Del(ctx, domain.OutboxStreamKey("s1", "s1-a1")))
}

func (h *healEnv) open(t *testing.T, cursor string) *sseClient {
	t.Helper()
	path := "/v1/apps/demo/sessions/s1/agents/s1-a1/events"
	if cursor != "" {
		path += "?cursor=" + cursor
	}
	c := openSSE(t, h.srv, path, h.tok)
	require.Equal(t, http.StatusOK, c.resp.StatusCode)
	return c
}

// replyAt is the frame of reply rN at pos.
func replyAt(pos int64, n int) string {
	return "event: reply\nid: " + domain.StreamEntryID(pos).String() + "\ndata: {\"text\":\"r" + strconv.Itoa(n) + "\"}"
}

// nextFrames is the client's next n frames, the keep-alive's pings aside.
func nextFrames(t *testing.T, c *sseClient, n int) []string {
	t.Helper()
	var out []string
	for len(out) < n {
		if f := c.next(t); f != ": ping" {
			out = append(out, f)
		}
	}
	return out
}

func healedFields(cursor int64, count int, cause string) map[string]string {
	return map[string]string{"session.id": "s1", "agent.id": "s1-a1", "cursor": domain.StreamEntryID(cursor).String(),
		"count": strconv.Itoa(count), "cause": cause}
}

// W9: a connected reader blocked on a slow client falls more than the
// stream's bound behind; when it reads again the next entry's prev shows
// the hole, which is healed from the store: every durable entry, once, in
// order. One tail_healed (cause hole).
func TestATrimPastAConnectedSlowReaderIsHealed(t *testing.T) {
	h := newHealEnv(t)
	ps := h.replies(t, 2)
	h.pump(t, 2)
	release := h.held.holdNext()
	c := h.open(t, "")
	recv(t, h.held.held, "the first read held")
	more := h.replies(t, 4)
	h.pump(t, 2) // the stream is r5, r6: r3 and r4 are trimmed past the reader
	close(release)
	want := []string{replyAt(ps[0], 1), replyAt(ps[1], 2)}
	for i, p := range more {
		want = append(want, replyAt(p, i+3))
	}
	assert.Equal(t, want, nextFrames(t, c, 6))
	healed := h.rec.of(domain.NodeEventTailHealed)
	require.Len(t, healed, 1)
	assert.Equal(t, healedFields(ps[1], 2, domain.TailHealHole), healed[0].Fields)
	assert.Empty(t, h.rec.of(domain.NodeEventTailGap))

	last := h.replies(t, 1)
	h.pump(t, 2)
	assert.Equal(t, replyAt(last[0], 7), c.next(t), "the next entry once: nothing was sent twice")
	assert.Len(t, h.rec.of(domain.NodeEventTailHealed), 1)
}

// W10: the stream expired while the client was away; its reconnect with
// its cursor is sent the entries after it from the store, then the new
// stream's. One tail_healed (cause empty).
func TestAReconnectAfterTheStreamExpiredIsHealed(t *testing.T) {
	h := newHealEnv(t)
	ps := h.replies(t, 3)
	h.pump(t, 0)
	h.clock.Advance(2 * healTTL)
	h.tok = h.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead) // a fresh token: the first is past its hour too
	c := h.open(t, domain.StreamEntryID(ps[0]).String())
	assert.Equal(t, []string{replyAt(ps[1], 2), replyAt(ps[2], 3)}, nextFrames(t, c, 2))
	healed := h.rec.of(domain.NodeEventTailHealed)
	require.Len(t, healed, 1)
	assert.Equal(t, healedFields(ps[0], 2, domain.TailHealEmpty), healed[0].Fields)

	more := h.replies(t, 1)
	h.pump(t, 0)
	assert.Equal(t, replyAt(more[0], 4), c.next(t), "then the stream's")
}

// W11: a single node restarted and its streams are gone (the memory
// ephemeral store's); a reconnect with a cursor is sent what it had not
// read, from the store, then the stream's.
func TestAReconnectAfterARestartIsHealed(t *testing.T) {
	h := newHealEnv(t)
	ps := h.replies(t, 4)
	h.pump(t, 0)
	h.drop(t)
	c := h.open(t, domain.StreamEntryID(ps[1]).String())
	assert.Equal(t, []string{replyAt(ps[2], 3), replyAt(ps[3], 4)}, nextFrames(t, c, 2))
	more := h.replies(t, 2)
	h.pump(t, 0)
	assert.Equal(t, []string{replyAt(more[0], 5), replyAt(more[1], 6)}, nextFrames(t, c, 2))
	require.Len(t, h.rec.of(domain.NodeEventTailHealed), 1)
}

// A tail opened with a cursor below its stream's first entry is healed up
// to that entry, then reads the stream: no gap frame now, and the node's
// window is told the heal (cause behind), not a gap. A cursor inside the
// stream heals nothing.
func TestATailOpenedBelowItsStreamIsHealedNotSentAGap(t *testing.T) {
	h := newHealEnv(t)
	ps := h.replies(t, 4)
	h.pump(t, 2) // the stream holds r3, r4
	c := h.open(t, domain.StreamEntryID(ps[0]).String())
	assert.Equal(t, []string{replyAt(ps[1], 2), replyAt(ps[2], 3), replyAt(ps[3], 4)}, nextFrames(t, c, 3))
	healed := h.rec.of(domain.NodeEventTailHealed)
	require.Len(t, healed, 1)
	assert.Equal(t, healedFields(ps[0], 1, domain.TailHealBehind), healed[0].Fields)
	assert.Empty(t, h.rec.of(domain.NodeEventTailGap))

	inside := h.open(t, domain.StreamEntryID(ps[2]).String())
	assert.Equal(t, replyAt(ps[3], 4), inside.next(t))
	assert.Len(t, h.rec.of(domain.NodeEventTailHealed), 1, "a cursor inside the stream heals nothing")
}

// The gap frame is the last resort: an entry's prev names rows the store
// no longer holds (the session was archived while it was followed, its
// rows gone from the kernel's tables). The tail is sent the gap frame,
// then the entry; the window is told the heal and the gap (the cursor it
// stopped at, the stream's entry after the hole).
func TestAGapFrameOnlyWhenTheStoreCannotSupply(t *testing.T) {
	h := newHealEnv(t)
	ps := h.replies(t, 2)
	h.pump(t, 0)
	release := h.held.holdNext()
	c := h.open(t, domain.StreamEntryID(ps[0]).String())
	recv(t, h.held.held, "the first read held")
	// while the reader is away: r4 trims r3 off the stream, and the
	// session closes and is archived
	more := h.replies(t, 2)
	h.pump(t, 1)
	_, err := h.coord.KillSubtree(ctx, "s1-a1", h.clock.Now())
	require.NoError(t, err)
	snap, err := domain.SessionSnapshotOf(ctx, h.coord, domain.SnapshotQuery{SessionIDs: []string{"s1"}})
	require.NoError(t, err)
	require.NoError(t, h.coord.ArchiveSession(ctx, "s1", domain.SessionArchive{Ref: "art", Size: 1, Head: snap.Head, At: h.clock.Now()}))
	close(release)

	first := domain.StreamEntryID(more[1]).String()
	assert.Equal(t, []string{replyAt(ps[1], 2), "event: gap\ndata: {\"first\":\"" + first + "\"}", replyAt(more[1], 4)}, nextFrames(t, c, 3))
	healed := h.rec.of(domain.NodeEventTailHealed)
	require.Len(t, healed, 1)
	assert.Equal(t, healedFields(ps[1], 0, domain.TailHealHole), healed[0].Fields)
	gaps := h.rec.of(domain.NodeEventTailGap)
	require.Len(t, gaps, 1)
	assert.Equal(t, map[string]string{"session.id": "s1", "agent.id": "s1-a1", "cursor": domain.StreamEntryID(ps[1]).String(), "stream_first": first}, gaps[0].Fields)
}

// A heal longer than one page sends each page before it reads the next,
// one store read a page, and the keep-alive goes on between pages: with
// the second page's read held, the client is pinged.
func TestAHealLongerThanAPageIsPagedAndPinged(t *testing.T) {
	h := newHealEnv(t, func(h *healEnv) {
		h.deps.PingInterval = time.Millisecond
		h.spy.holdAt = 2
	})
	first := h.replies(t, 1)
	n := 2*usecase.TailHealPage + 7
	ps := h.replies(t, n)
	h.pump(t, 0)
	h.drop(t)

	c := h.open(t, domain.StreamEntryID(first[0]).String())
	got := nextFrames(t, c, usecase.TailHealPage)
	recv(t, h.spy.held, "the second page's read held")
	for c.next(t) != ": ping" {
	}
	close(h.spy.hold)
	got = append(got, nextFrames(t, c, usecase.TailHealPage+7)...)
	var want []string
	for i, p := range ps {
		want = append(want, replyAt(p, i+2))
	}
	assert.Equal(t, want, got, "in order, once")
	assert.Equal(t, 3, h.spy.healReads(), "the store read once a page")
	healed := h.rec.of(domain.NodeEventTailHealed)
	require.Len(t, healed, 1)
	assert.Equal(t, healedFields(first[0], n, domain.TailHealEmpty), healed[0].Fields)
}

// A tail opened with no cursor is what it was: on an empty stream nothing
// is sent until the next entry, on a trimmed stream what it holds; the
// store is never read for it and nothing is healed, whatever the store
// holds.
func TestAZeroCursorTailIsUnchanged(t *testing.T) {
	t.Run("an empty stream", func(t *testing.T) {
		h := newHealEnv(t)
		h.replies(t, 3)
		h.pump(t, 0)
		h.drop(t)
		c := h.open(t, "")
		next := h.replies(t, 1)
		h.pump(t, 0)
		assert.Equal(t, replyAt(next[0], 4), c.next(t), "the next entry is the first frame")
		assert.Zero(t, h.spy.healReads())
		assert.Empty(t, h.rec.of(domain.NodeEventTailHealed))
		assert.Zero(t, h.held.infoCalls(), "no look at the stream without a cursor")
	})
	t.Run("a trimmed stream", func(t *testing.T) {
		h := newHealEnv(t)
		ps := h.replies(t, 4)
		h.pump(t, 2) // the stream holds r3, r4
		c := h.open(t, "")
		assert.Equal(t, []string{replyAt(ps[2], 3), replyAt(ps[3], 4)}, nextFrames(t, c, 2), "what the stream holds; no gap, nothing before it")
		next := h.replies(t, 1)
		h.pump(t, 2)
		assert.Equal(t, replyAt(next[0], 5), c.next(t))
		assert.Zero(t, h.spy.healReads())
		assert.Empty(t, h.rec.of(domain.NodeEventTailHealed))
		assert.Empty(t, h.rec.of(domain.NodeEventTailGap))
	})
}

// A healed frame is byte for byte the frame the stream gives for the same
// row.
func TestAHealedFrameIsTheStreamsFrame(t *testing.T) {
	h := newHealEnv(t)
	first := h.replies(t, 1)
	h.reply(t, `{"text":"a \"quoted\"\nline","n":[1,2]}`, "00-abc-def-01")
	h.reply(t, `null`, "")
	h.pump(t, 0)
	streamed := nextFrames(t, h.open(t, domain.StreamEntryID(first[0]).String()), 2)
	require.Empty(t, h.rec.of(domain.NodeEventTailHealed), "read from the stream")
	h.drop(t)
	healed := nextFrames(t, h.open(t, domain.StreamEntryID(first[0]).String()), 2)
	assert.Equal(t, streamed, healed)
	require.Len(t, h.rec.of(domain.NodeEventTailHealed), 1)
}

// The registry's cursor advances through a heal as through stream reads.
func TestTheRegistrysCursorAdvancesThroughAHeal(t *testing.T) {
	follows := httpapi.NewFollows()
	h := newHealEnv(t, func(h *healEnv) { h.deps.Follows = follows })
	ps := h.replies(t, 3)
	h.pump(t, 0)
	h.drop(t)
	c := h.open(t, domain.StreamEntryID(ps[0]).String())
	nextFrames(t, c, 2)
	open := follows.Of("s1")
	require.Len(t, open, 1)
	assert.Equal(t, domain.StreamEntryID(ps[2]).String(), open[0].Cursor)
}

// A tail's open and its reads make the ephemeral calls they made before the
// streams read existed: one StreamInfo at an open with a cursor (none
// without) and the blocking reads, and none while connected (the look on a
// period is gone: each entry's prev shows a hole); never the stream's
// expiry, which the operator's streams read alone asks.
func TestATailNeverReadsTheStreamsExpiry(t *testing.T) {
	h := newHealEnv(t)
	ps := h.replies(t, 1)
	h.pump(t, 0)

	c := h.open(t, "")
	assert.Equal(t, replyAt(ps[0], 1), c.next(t))
	assert.Equal(t, 0, h.held.infoCalls(), "no cursor: no look at the stream")
	c2 := h.open(t, domain.StreamEntryID(ps[0]).String())
	assert.Equal(t, 1, h.held.infoCalls(), "a cursor: one StreamInfo at the open, as before")
	for range 2 {
		h.clock.Advance(5 * time.Second)
		more := h.replies(t, 1)
		h.pump(t, 0)
		assert.Equal(t, replyAt(more[0], h.n), c.next(t))
		assert.Equal(t, replyAt(more[0], h.n), c2.next(t))
	}
	assert.Equal(t, 1, h.held.infoCalls(), "no look while connected")
	assert.Zero(t, h.held.expiryCalls(), "a tail never reads the stream's expiry")
	assert.Zero(t, h.spy.healReads(), "every entry's prev was its cursor: the store was never read")
}
