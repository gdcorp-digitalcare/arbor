package telemetry

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
)

// The memory store's byte ceiling (storebuckets.go): beside the span count,
// the bytes of the held spans' attributes (keys and values) of sessions are
// bounded, evicting as the count does.

const bytesCeiling = 1 << 20

func bigSpan(trace, id, session string, size int) Span {
	a := rattrs(session, "agent-"+session)
	a[KeyGenAIInputMessages] = strings.Repeat("x", size)
	return Span{TraceID: trace, SpanID: id, Name: "arbor.llm.generate", Start: rt0, Attributes: a}
}

// recount is the bytes of every attribute the store holds, counted afresh:
// of the sessions' spans, and of all.
func recount(s *Store) (node, all int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, b := range s.mem.all() {
		for e := b.traces.Front(); e != nil; e = e.Next() {
			for _, sp := range e.Value.(*traceEntry).spans {
				n := 0
				for k, v := range sp.Attributes {
					n += len(k) + len(v)
				}
				all += n
				if !b.sessionless() {
					node += n
				}
			}
		}
	}
	return node, all
}

func TestStoreByteCeilingEvictsOldestFirstAndKeepsIndexesWhole(t *testing.T) {
	s := NewStore(0).SetClock(func() time.Time { return rt0 }).SetMaxBytes(bytesCeiling)
	const sessions, writes, spansPer, size = 5, 120, 3, 40_000 // 120 KB a trace; the ceiling holds about 8
	written := map[string][]string{}
	for i := 0; i < writes; i++ {
		sid := fmt.Sprintf("s%d", i%sessions)
		tid := fmt.Sprintf("%s-%03d", sid, i)
		for j := 0; j < spansPer; j++ {
			require.NoError(t, s.WriteSpans(rctx, []Span{bigSpan(tid, fmt.Sprint(j), sid, size)}))
			node, _ := recount(s)
			require.LessOrEqual(t, s.mem.nodeBytes, bytesCeiling, "write %d.%d", i, j)
			require.Equal(t, node, s.mem.nodeBytes, "the accounted bytes are what the store holds, write %d.%d", i, j)
		}
		written[sid] = append(written[sid], tid)
	}
	checkIndexes(t, s)
	spans, _ := s.Held()
	require.Greater(t, spans, 0)
	require.Less(t, spans, writes*spansPer/2, "the bytes, not the count, bound it")
	// what a session holds is the newest of what it wrote, never a gap
	for sid, ids := range written {
		got := tracesOf(t, s, TraceQuery{SessionID: sid})
		held := 0
		for _, id := range ids {
			if got[id] > 0 {
				held++
			} else {
				require.Zero(t, held, "%s: %s was evicted after an older trace was kept", sid, id)
			}
		}
		for id := range got {
			assert.Contains(t, ids, id)
		}
	}
	// the newest write is held
	assert.Equal(t, spansPer, tracesOf(t, s, TraceQuery{SessionID: "s4"})[fmt.Sprintf("s4-%03d", writes-1)])
}

func TestStoreOneSessionByteCeilingDropsOldestTraceFirst(t *testing.T) {
	s := NewStore(0).SetMaxBytes(bytesCeiling)
	for i := 0; i < 40; i++ {
		tid := fmt.Sprintf("t%03d", i)
		require.NoError(t, s.WriteSpans(rctx, []Span{bigSpan(tid, "a", "s", 100_000), bigSpan(tid, "b", "s", 100_000)}))
		require.LessOrEqual(t, s.mem.nodeBytes, bytesCeiling)
	}
	got := tracesOf(t, s, TraceQuery{SessionID: "s"})
	require.Len(t, got, 5, "five traces of 200 KB fit 1 MiB")
	for i := 35; i < 40; i++ {
		assert.Equal(t, 2, got[fmt.Sprintf("t%03d", i)])
	}
	checkIndexes(t, s)
}

// A span larger than the whole ceiling is dropped at the write; it evicts
// nothing and the store takes the next span.
func TestStoreSpanLargerThanTheByteCeilingIsDroppedAtTheWrite(t *testing.T) {
	s := NewStore(0).SetMaxBytes(bytesCeiling)
	require.NoError(t, s.WriteSpans(rctx, []Span{bigSpan("keep", "a", "s", 100_000)}))
	require.NoError(t, s.WriteSpans(rctx, []Span{bigSpan("huge", "a", "s", 2*bytesCeiling)}))
	assert.Equal(t, 1, tracesOf(t, s, TraceQuery{SessionID: "s"})["keep"], "the held span is untouched")
	assert.Zero(t, tracesOf(t, s, TraceQuery{SessionID: "s"})["huge"])
	require.NoError(t, s.WriteSpans(rctx, []Span{bigSpan("next", "a", "s", 100_000)}))
	assert.Equal(t, 1, tracesOf(t, s, TraceQuery{SessionID: "s"})["next"])
	checkIndexes(t, s)
	// with nothing else held
	e := NewStore(0).SetMaxBytes(bytesCeiling)
	require.NoError(t, e.WriteSpans(rctx, []Span{bigSpan("huge", "a", "s", 2*bytesCeiling)}))
	spans, _ := e.Held()
	assert.Zero(t, spans)
	assert.Zero(t, e.mem.nodeBytes)
	checkIndexes(t, e)
}

// The default mode's spans never meet the ceiling: a store filled to its
// count ceiling with metadata-sized spans evicts nothing by bytes.
func TestStoreMetadataSpansAtTheCountCeilingEvictNothingByBytes(t *testing.T) {
	s := NewStore(0).SetClock(func() time.Time { return rt0 })
	const sessions, perTurn = 100, 10
	attrs := make([]map[attribute.Key]string, sessions)
	for i := range attrs {
		attrs[i] = rattrs(fmt.Sprintf("s%03d", i), fmt.Sprintf("a%03d", i))
		attrs[i]["gen_ai.request.model"] = strings.Repeat("m", 600) // a metadata span's attributes weigh well under 1 KiB
	}
	held := func() int { n, _ := s.Held(); return n }
	for i := 0; held() <= MemoryNodeSpans-perTurn; i++ {
		j := i % sessions
		turn(t, s, fmt.Sprintf("s%03d", j), fmt.Sprintf("a%03d", j), i, perTurn, attrs[j])
	}
	require.Greater(t, held(), MemoryNodeSpans-perTurn, "filled to the count ceiling, and evicting by count")
	assert.Less(t, s.mem.nodeBytes, MemoryNodeBytes, "the count binds first")
	node, _ := recount(s)
	assert.Equal(t, node, s.mem.nodeBytes)
	checkIndexes(t, s)
}

// The accounted bytes stay the held bytes through rehoming, an erase and
// eviction together.
func TestStoreByteAccountingSurvivesRehomeAndErase(t *testing.T) {
	s := NewStore(0).SetClock(func() time.Time { return rt0 }).SetMaxBytes(bytesCeiling)
	require.NoError(t, s.WriteSpans(rctx, []Span{bigSpan("t0", "a", "", 50_000)}))
	node, all := recount(s)
	require.Zero(t, node)
	require.Greater(t, all, 50_000)
	require.NoError(t, s.WriteSpans(rctx, []Span{bigSpan("t0", "b", "s0", 50_000)})) // t0 meets a session: it moves
	node, _ = recount(s)
	require.Equal(t, node, s.mem.nodeBytes)
	require.Greater(t, node, 100_000)
	for i := 0; i < 30; i++ {
		require.NoError(t, s.WriteSpans(rctx, []Span{bigSpan(fmt.Sprintf("u%d", i), "a", fmt.Sprintf("s%d", i%4), 70_000)}))
		node, _ = recount(s)
		require.Equal(t, node, s.mem.nodeBytes)
	}
	require.NoError(t, s.EraseSession(rctx, "s1", nil))
	node, _ = recount(s)
	require.Equal(t, node, s.mem.nodeBytes)
	checkIndexes(t, s)
}
