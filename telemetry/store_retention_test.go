package telemetry

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
)

// The memory store's bound, by session and for the node (storebuckets.go):
// what the shared suite (telemetrytest.RunBound) cannot say because it is the
// memory store's own unit and indexes.

var (
	rctx = context.Background()
	rt0  = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
)

func rattrs(session, agent string) map[attribute.Key]string {
	m := map[attribute.Key]string{}
	if session != "" {
		m[KeySessionID] = session
	}
	if agent != "" {
		m[KeyAgentID] = agent
	}
	return m
}

// turn writes one trace of n spans for session (with agent) at ordinal i.
func turn(t testing.TB, s *Store, session, agent string, i, n int, attrs map[attribute.Key]string) {
	t.Helper()
	spans := make([]Span, n)
	for j := range spans {
		spans[j] = Span{TraceID: fmt.Sprintf("%s-%06d", session, i), SpanID: fmt.Sprintf("%d", j), Name: "arbor.turn.step", Start: rt0.Add(time.Duration(i*100+j) * time.Millisecond), Attributes: attrs}
	}
	require.NoError(t, s.WriteSpans(rctx, spans))
}

func tracesOf(t testing.TB, s *Store, q TraceQuery) map[string]int {
	t.Helper()
	got, err := s.TraceSpans(rctx, q)
	require.NoError(t, err)
	out := map[string]int{}
	for _, sp := range got {
		out[sp.TraceID]++
	}
	return out
}

// checkIndexes fails when an index names what the buckets do not hold or
// the buckets hold what an index does not name, and when a count is wrong.
func checkIndexes(t testing.TB, s *Store) {
	t.Helper()
	s.mu.RLock()
	defer s.mu.RUnlock()
	m := &s.mem
	traces, spans, logs, nodeSpans, nodeLogs := 0, 0, 0, 0, 0
	agents := map[string]map[string]int{}
	note := func(b *bucket, attrs map[attribute.Key]string) {
		if a := attrs[KeyAgentID]; a != "" {
			if agents[a] == nil {
				agents[a] = map[string]int{}
			}
			agents[a][b.id]++
		}
	}
	for _, b := range m.all() {
		bs, bl := 0, len(b.loose)
		for _, l := range b.loose {
			note(b, l.Attributes)
		}
		for e := b.traces.Front(); e != nil; e = e.Next() {
			te := e.Value.(*traceEntry)
			require.Same(t, b, te.home, "a trace's home is the bucket that queues it")
			require.Equal(t, len(te.spans), len(te.seqs))
			if te.id != "" {
				traces++
				require.Same(t, te, m.traceIdx[te.id], "the trace %s is indexed", te.id)
			}
			bs += len(te.spans)
			bl += len(te.logs)
			for _, sp := range te.spans {
				note(b, sp.Attributes)
			}
			for _, l := range te.logs {
				note(b, l.Attributes)
			}
		}
		require.Equal(t, bs, b.spans, "bucket %q span count", b.id)
		require.Equal(t, bl, b.logs, "bucket %q record count", b.id)
		if !b.sessionless() {
			require.Same(t, b, m.sessions[b.id])
			require.NotNil(t, b.lru)
			require.True(t, b.traces.Len() > 0 || len(b.loose) > 0, "an empty session bucket %q is gone", b.id)
			nodeSpans += bs
			nodeLogs += bl
		}
		spans += bs
		logs += bl
	}
	require.Equal(t, traces, len(m.traceIdx), "the trace index names exactly the held traces")
	require.Equal(t, len(m.sessions), m.lru.Len())
	require.Equal(t, nodeSpans, m.nodeSpans)
	require.Equal(t, nodeLogs, m.nodeLogs)
	nodeBytes := 0
	for _, b := range m.all() {
		bb := 0
		for e := b.traces.Front(); e != nil; e = e.Next() {
			for _, sp := range e.Value.(*traceEntry).spans {
				bb += spanBytes(sp)
			}
		}
		require.Equal(t, bb, b.bytes, "bucket %q bytes", b.id)
		if !b.sessionless() {
			nodeBytes += bb
		}
	}
	require.Equal(t, nodeBytes, m.nodeBytes)
	require.Equal(t, agents, m.agents, "the agent index is the held spans and records by agent and bucket")
	_ = spans
	_ = logs
}

// The node's ceiling holds over a million spans of a thousand sessions, and
// the indexes hold nothing the buckets do not.
func TestStoreHoldsItsCeilingOverAMillionSpans(t *testing.T) {
	s := NewStore(0).SetClock(func() time.Time { return rt0 })
	const sessions, turns, perTurn = 1000, 100, 10 // 1,000,000 spans
	attrs := make([]map[attribute.Key]string, sessions)
	for i := range attrs {
		attrs[i] = rattrs(fmt.Sprintf("s%04d", i), fmt.Sprintf("a%04d", i))
	}
	for i := 0; i < turns; i++ {
		for j := 0; j < sessions; j++ {
			turn(t, s, fmt.Sprintf("s%04d", j), fmt.Sprintf("a%04d", j), i, perTurn, attrs[j])
		}
		spans, _ := s.Held()
		require.LessOrEqual(t, spans, MemoryNodeSpans, "turn %d", i)
		if i%20 == 0 {
			checkIndexes(t, s)
		}
	}
	spans, _ := s.Held()
	assert.Greater(t, spans, MemoryNodeSpans-perTurn, "it holds what the ceiling allows")
	checkIndexes(t, s)
	// the newest session read back its newest trace whole
	got := tracesOf(t, s, TraceQuery{SessionID: "s0999"})
	assert.Equal(t, perTurn, got[fmt.Sprintf("s0999-%06d", turns-1)])
	assert.LessOrEqual(t, len(s.mem.traceIdx), MemoryNodeSpans/perTurn+MemorySessionlessSpans, "the trace index is bounded with the spans")
}

// A busy session never takes the newest traces of another's: under the
// ceiling it stops at its own cap, and over it the idle session written
// longest ago loses its oldest trace first.
func TestBusySessionCannotEvictAnothersNewestTraces(t *testing.T) {
	s := NewStore(20_000)
	idle := []string{"i1", "i2", "i3", "i4", "i5", "i6", "i7", "i8"}
	for _, id := range idle { // 8 x 2,000 = 16,000 spans, i1 written first
		for i := 0; i < 100; i++ {
			turn(t, s, id, "a-"+id, i, 20, rattrs(id, "a-"+id))
		}
	}
	for i := 0; i < 1000; i++ { // a busy session: stops at 2,000, the node at 18,000
		turn(t, s, "busy1", "ab1", i, 20, rattrs("busy1", "ab1"))
	}
	spans, _ := s.Held()
	require.Equal(t, 18_000, spans)
	for _, id := range idle {
		assert.Len(t, tracesOf(t, s, TraceQuery{SessionID: id}), 100, "%s lost nothing under the ceiling", id)
	}
	assert.Len(t, tracesOf(t, s, TraceQuery{SessionID: "busy1"}), 100)
	// two more busy sessions take the node past 20,000: the idle ones pay, the
	// least recently written first and its oldest trace first
	for i := 0; i < 100; i++ {
		turn(t, s, "busy2", "ab2", i, 20, rattrs("busy2", "ab2"))
	}
	for i := 0; i < 10; i++ { // 200 spans over the ceiling
		turn(t, s, "busy3", "ab3", i, 20, rattrs("busy3", "ab3"))
	}
	spans, _ = s.Held()
	assert.LessOrEqual(t, spans, 20_000)
	for _, b := range []string{"busy1", "busy2", "busy3"} {
		got := tracesOf(t, s, TraceQuery{SessionID: b})
		newest, want := 99, 100
		switch b {
		case "busy1":
			newest = 999
		case "busy3":
			newest, want = 9, 10
		}
		assert.Len(t, got, want, "%s keeps all its newest traces", b)
		assert.Equal(t, 20, got[fmt.Sprintf("%s-%06d", b, newest)])
	}
	i1 := tracesOf(t, s, TraceQuery{SessionID: "i1"})
	assert.Len(t, i1, 90, "the least recently written session lost its ten oldest traces, the 200 spans the node was over by")
	assert.Zero(t, i1["i1-000009"])
	assert.Equal(t, 20, i1["i1-000010"])
	assert.Equal(t, 20, i1["i1-000099"], "and kept its newest")
	for _, id := range idle[3:] {
		assert.Len(t, tracesOf(t, s, TraceQuery{SessionID: id}), 100, "%s was written later and lost nothing", id)
	}
	checkIndexes(t, s)
}

// A turn longer than the session's cap keeps its newest spans and is not
// dropped whole; once another trace follows, the long one goes whole.
func TestATraceLongerThanTheCapKeepsItsNewestSpans(t *testing.T) {
	s := NewStore(0)
	turn(t, s, "s1", "a1", 0, 3*MemorySessionSpans, rattrs("s1", "a1"))
	got, err := s.TraceSpans(rctx, TraceQuery{TraceID: "s1-000000"})
	require.NoError(t, err)
	assert.Len(t, got, MemorySessionSpans)
	assert.Equal(t, fmt.Sprintf("%d", MemorySessionSpans*3-1), got[len(got)-1].SpanID, "the newest span is kept")
	turn(t, s, "s1", "a1", 1, 10, rattrs("s1", "a1"))
	tr := tracesOf(t, s, TraceQuery{SessionID: "s1"})
	assert.Equal(t, 10, tr["s1-000001"])
	assert.Zero(t, tr["s1-000000"], "the next trace pushes the older one out whole, never the next's spans")
	assert.Len(t, tr, 1)
	checkIndexes(t, s)
}

// What carries no session id is a bucket of its own: bounded, and neither
// evicting a session's traces nor evicted by one.
func TestTheSessionlessBucketIsItsOwn(t *testing.T) {
	s := NewStore(0)
	turn(t, s, "s1", "a1", 0, 50, rattrs("s1", "a1"))
	for i := 0; i < MemorySessionlessSpans+700; i++ { // HTTP request spans, a trace each
		require.NoError(t, s.WriteSpans(rctx, []Span{{TraceID: fmt.Sprintf("http-%06d", i), SpanID: "r", Name: SpanHTTPPrefix + "ledger.read", Start: rt0, Attributes: nil}}))
	}
	for i := 0; i < MemorySessionlessLogs+300; i++ { // lines of no trace and no session
		require.NoError(t, s.WriteLogs(rctx, []Log{{Time: rt0, Severity: "INFO", Body: fmt.Sprintf("boot %d", i)}}))
	}
	spans, logs := s.Held()
	assert.Equal(t, 50+MemorySessionlessSpans, spans)
	assert.Equal(t, MemorySessionlessLogs, logs)
	assert.Equal(t, 50, tracesOf(t, s, TraceQuery{SessionID: "s1"})["s1-000000"], "a flood of sessionless spans took nothing of the session")
	got, _ := s.TraceSpans(rctx, TraceQuery{TraceID: fmt.Sprintf("http-%06d", MemorySessionlessSpans+699)})
	assert.Len(t, got, 1, "the newest sessionless span is kept")
	got, _ = s.TraceSpans(rctx, TraceQuery{TraceID: "http-000000"})
	assert.Empty(t, got, "the oldest is not")
	// and the other way: sessions flooding take nothing of the bucket
	for i := 0; i < 400; i++ {
		turn(t, s, fmt.Sprintf("flood%d", i%40), "af", i, 200, rattrs(fmt.Sprintf("flood%d", i%40), "af"))
	}
	spans, logs = s.Held()
	assert.GreaterOrEqual(t, spans, MemorySessionlessSpans+MemoryNodeSpans-200)
	got, _ = s.TraceSpans(rctx, TraceQuery{TraceID: fmt.Sprintf("http-%06d", MemorySessionlessSpans+699)})
	assert.Len(t, got, 1, "a flood of sessions left the sessionless bucket alone")
	checkIndexes(t, s)
}

// A trace first written with no session that meets a span with one moves to
// that session: records are written before their span ends.
func TestATraceMeetingItsSessionMovesToIt(t *testing.T) {
	s := NewStore(0)
	require.NoError(t, s.WriteLogs(rctx, []Log{{TraceID: "t1", Time: rt0, Body: "early", Attributes: rattrs("", "a1")}}))
	require.NoError(t, s.WriteSpans(rctx, []Span{{TraceID: "t1", SpanID: "b", Name: "arbor.turn", Start: rt0, Attributes: rattrs("s1", "a1")}}))
	checkIndexes(t, s)
	assert.Equal(t, 1, tracesOf(t, s, TraceQuery{SessionID: "s1"})["t1"])
	assert.Equal(t, 1, tracesOf(t, s, TraceQuery{AgentID: "a1"})["t1"])
	assert.Equal(t, 1, s.mem.sessions["s1"].traces.Len())
	assert.Zero(t, s.mem.sessionless.traces.Len())
}

// A session nobody writes to is kept, however long it is idle, until the
// node's ceiling needs the room: last night's session is there in the morning.
func TestAnIdleSessionIsKeptUntilTheCeilingNeedsTheRoom(t *testing.T) {
	now := rt0
	s := NewStore(0).SetClock(func() time.Time { return now })
	turn(t, s, "last-night", "an", 0, 30, rattrs("last-night", "an"))
	now = now.Add(48 * time.Hour)
	turn(t, s, "today", "at", 0, 30, rattrs("today", "at"))
	assert.Equal(t, 30, tracesOf(t, s, TraceQuery{SessionID: "last-night"})["last-night-000000"])
	// the ceiling takes the idle one first when it needs the room
	small := NewStore(100)
	turn(t, small, "old", "ao", 0, 60, rattrs("old", "ao"))
	turn(t, small, "new", "an", 0, 60, rattrs("new", "an"))
	assert.Empty(t, tracesOf(t, small, TraceQuery{SessionID: "old"}))
	assert.Equal(t, 60, tracesOf(t, small, TraceQuery{SessionID: "new"})["new-000000"])
}

// A trace still being written is not the first to go: the queue is by last
// write, so a long turn that started early outlives a finished one past the
// cap, and reads back whole.
func TestATraceStillBeingWrittenIsTheLastToGo(t *testing.T) {
	s := NewStore(0)
	attrs := rattrs("s1", "a1")
	span := func(trace string, i int) Span {
		return Span{TraceID: trace, SpanID: fmt.Sprintf("%s-%d", trace, i), Name: "arbor.turn.step", Start: rt0.Add(time.Duration(i) * time.Millisecond), Attributes: attrs}
	}
	write := func(trace string, from, to int) {
		var spans []Span
		for i := from; i < to; i++ {
			spans = append(spans, span(trace, i))
		}
		require.NoError(t, s.WriteSpans(rctx, spans))
	}
	write("long", 0, 100)     // the long turn starts first
	write("finished", 0, 900) // a short one starts after it and ends
	write("long", 100, 1000)  // the long one is still writing: 1,900 spans in all
	write("long", 1000, 1200) // past the cap of 2,000 (2,100): the finished one goes, whole
	got := tracesOf(t, s, TraceQuery{SessionID: "s1"})
	assert.Equal(t, map[string]int{"long": 1200}, got, "the finished trace went whole; the active one reads back whole, no half trace")
	write("long", 1200, 1300)
	assert.Equal(t, 1300, tracesOf(t, s, TraceQuery{SessionID: "s1"})["long"])
	// the reads keep their order: by start, then span id
	spans, err := s.TraceSpans(rctx, TraceQuery{SessionID: "s1"})
	require.NoError(t, err)
	for i := 1; i < len(spans); i++ {
		require.False(t, spans[i].Start.Before(spans[i-1].Start))
	}
	checkIndexes(t, s)
}

// Each indexed read returns exactly what the full scan of the same query
// returns, over a store with sessions, agents, traces of no session,
// records of no trace, a trace that moved and evictions.
func TestIndexedReadsReturnWhatTheFullScanReturns(t *testing.T) {
	s := NewStore(3000)
	for i := 0; i < 40; i++ {
		sid, aid := fmt.Sprintf("s%d", i%7), fmt.Sprintf("a%d", i%5)
		turn(t, s, sid, aid, i, 20+i%9, rattrs(sid, aid))
		require.NoError(t, s.WriteLogs(rctx, []Log{
			{TraceID: fmt.Sprintf("%s-%06d", sid, i), Time: rt0, Body: fmt.Sprintf("traced %d", i), Attributes: rattrs(sid, aid)},
			{Time: rt0, Body: fmt.Sprintf("loose %d", i), Attributes: rattrs(sid, aid)},
			{Time: rt0, Body: fmt.Sprintf("boot %d", i)},
		}))
		require.NoError(t, s.WriteSpans(rctx, []Span{{TraceID: fmt.Sprintf("http-%d", i), SpanID: "r", Name: SpanHTTPPrefix + "x", Start: rt0, Attributes: rattrs("", aid)}}))
	}
	require.NoError(t, s.WriteLogs(rctx, []Log{{TraceID: "moved", Time: rt0, Body: "early", Attributes: rattrs("", "a1")}}))
	require.NoError(t, s.WriteSpans(rctx, []Span{{TraceID: "moved", SpanID: "m", Name: "arbor.turn", Start: rt0, Attributes: rattrs("s2", "a1")}}))
	var queries []Query
	for i := 0; i < 7; i++ {
		sid := fmt.Sprintf("s%d", i)
		queries = append(queries, Query{Facet: KeySessionID, Value: sid}, Query{Facet: KeySessionID, Value: sid, NamePrefix: "arbor.turn"}, Query{Facet: KeySessionID, Value: sid, NamePrefix: "traced"})
		queries = append(queries, Query{TraceID: fmt.Sprintf("%s-%06d", sid, 30+i)})
	}
	for i := 0; i < 5; i++ {
		queries = append(queries, Query{Facet: KeyAgentID, Value: fmt.Sprintf("a%d", i)}, Query{Facet: KeyAgentID, Value: fmt.Sprintf("a%d", i), NamePrefix: "loose"})
	}
	queries = append(queries, Query{TraceID: "moved"}, Query{TraceID: "http-3"}, Query{TraceID: "nope"}, Query{Facet: KeySessionID, Value: "nope"}, Query{Facet: KeyAgentID, Value: "nope"},
		Query{}, Query{NamePrefix: "arbor.http"}, Query{NamePrefix: "boot"}, Query{Facet: KeyNodeID, Value: "n1"}, Query{TraceID: "moved", Facet: KeySessionID, Value: "s2"})
	nonEmpty := 0
	for _, q := range queries {
		assert.Equal(t, s.spans(q, false), s.spans(q, true), "spans of %+v", q)
		assert.Equal(t, s.logs(q, false), s.logs(q, true), "logs of %+v", q)
		if len(s.spans(q, true))+len(s.logs(q, true)) > 0 {
			nonEmpty++
		}
	}
	assert.Greater(t, nonEmpty, 20, "the queries find something")
	checkIndexes(t, s)
}

// An erase leaves no index entry behind: the session's bucket and the
// agents' spans in other buckets go, and the indexes name nothing held.
func TestEraseLeavesNoIndexEntry(t *testing.T) {
	s := NewStore(0)
	turn(t, s, "s1", "a1", 0, 4, rattrs("s1", "a1"))
	turn(t, s, "s2", "a2", 0, 4, rattrs("s2", "a2"))
	// an agent of s1 whose span carries another session's id (a fork)
	turn(t, s, "s2", "a2", 1, 2, rattrs("s2", "a1"))
	require.NoError(t, s.WriteLogs(rctx, []Log{{Time: rt0, Body: "loose", Attributes: rattrs("s1", "a1")}}))
	checkIndexes(t, s)
	require.NoError(t, s.EraseSession(rctx, "s1", nil))
	checkIndexes(t, s)
	assert.Empty(t, tracesOf(t, s, TraceQuery{SessionID: "s1"}))
	assert.Empty(t, tracesOf(t, s, TraceQuery{AgentID: "a1"}))
	assert.Equal(t, 4, tracesOf(t, s, TraceQuery{SessionID: "s2"})["s2-000000"])
	assert.Equal(t, 0, tracesOf(t, s, TraceQuery{SessionID: "s2"})["s2-000001"], "the erased agent's spans went from the other session")
	require.NoError(t, s.EraseSession(rctx, "s2", nil))
	checkIndexes(t, s)
	assert.Empty(t, s.mem.traceIdx)
	assert.Empty(t, s.mem.agents)
	assert.Empty(t, s.mem.sessions)
	spans, logs := s.Held()
	assert.Zero(t, spans+logs)
}

// The records of a session by cursor are in arrival order across its
// traces and its lines of no trace, and the bound drops the oldest.
func TestARecordOfNoTraceIsKeptAndTrimmedOldestFirst(t *testing.T) {
	s := NewStore(0)
	for i := 0; i < MemorySessionLogs+10; i++ {
		l := Log{Time: rt0, Body: fmt.Sprintf("r%d", i), Attributes: rattrs("s1", "a1")}
		if i%2 == 0 {
			l.TraceID = fmt.Sprintf("t%d", i)
		}
		require.NoError(t, s.WriteLogs(rctx, []Log{l}))
	}
	got, err := s.SessionLogs(rctx, SessionLogQuery{SessionID: "s1", Limit: MaxLogLimit})
	require.NoError(t, err)
	require.Len(t, got, min(MaxLogLimit, MemorySessionLogs))
	assert.Equal(t, fmt.Sprintf("r%d", MemorySessionLogs+9), got[len(got)-1].Body)
	for i := 1; i < len(got); i++ {
		assert.Less(t, got[i-1].Seq, got[i].Seq)
	}
	checkIndexes(t, s)
}

func BenchmarkWriteSpansAtTheCeiling(b *testing.B) {
	s := NewStore(0).SetClock(func() time.Time { return rt0 })
	attrs := make([]map[attribute.Key]string, 200)
	for i := range attrs {
		attrs[i] = rattrs(fmt.Sprintf("s%03d", i), fmt.Sprintf("a%03d", i))
	}
	ids := make([]string, 1<<16)
	for i := range ids {
		ids[i] = fmt.Sprintf("t%06d", i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	batch := make([]Span, 10)
	for i := 0; i < b.N; i++ {
		j := i % 200
		for k := range batch {
			batch[k] = Span{TraceID: ids[(i/4)%len(ids)], SpanID: "x", Name: "arbor.turn.step", Start: rt0, Attributes: attrs[j]}
		}
		_ = s.WriteSpans(rctx, batch)
	}
}

// fullStore is a store at its node ceiling over 100 sessions.
func fullStore(b *testing.B) *Store {
	s := NewStore(0)
	for i := 0; i < MemoryNodeSpans/20+200; i++ {
		sid := fmt.Sprintf("s%03d", i%100)
		turn(b, s, sid, "a"+sid, i, 20, rattrs(sid, "a"+sid))
	}
	spans, _ := s.Held()
	require.Greater(b, spans, MemoryNodeSpans-40)
	return s
}

func BenchmarkReadByTraceOnAFullStore(b *testing.B) {
	s := fullStore(b)
	q := Query{TraceID: fmt.Sprintf("s%03d-%06d", 99, MemoryNodeSpans/20+99)}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(s.Spans(q)) == 0 {
			b.Fatal("nothing read")
		}
	}
}

func BenchmarkReadBySessionOnAFullStore(b *testing.B) {
	s := fullStore(b)
	q := Query{Facet: KeySessionID, Value: "s050"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(s.Spans(q)) == 0 {
			b.Fatal("nothing read")
		}
	}
}
