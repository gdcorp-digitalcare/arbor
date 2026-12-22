package telemetrytest

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

// Bound is what a trace store keeps of one session, the one place the two
// implementations differ in unit (docs/bugs.md, the memory trace store row):
// the memory store bounds a session by spans (and by records) and drops its
// oldest whole trace, the fleet's bounds a session's index by traces
// (MaxIndexEntries) and its records by entries. The suite writes traces of
// SpansPerTrace spans so that both hold Traces of them, and asserts only
// what both hold: the newest whole traces, in order, and nothing of a
// trace half.
type Bound struct {
	Traces        int // the traces a session keeps, of SpansPerTrace spans each
	SpansPerTrace int
	Logs          int // the records a session keeps (one record a trace)
	// ForgetsByAge is the one other named difference: the fleet's store
	// forgets a session idle for the retention (its keys expire), the
	// memory store forgets by the node's ceiling only and keeps an idle
	// session until the room is needed.
	ForgetsByAge bool
}

// RunBound runs the per-session bound against stores built by f: what a
// session reads back after it wrote far more than it keeps is its newest
// whole traces, a busy session never takes another's, an agent's read and a
// trace's agree with what is kept, a cursor at a record that is gone pages
// on from the oldest kept, and a session idle for the retention is gone on a
// store that forgets by age (Bound.ForgetsByAge) and kept on one that does not.
func RunBound(t *testing.T, f TraceFactory, b Bound) {
	t.Helper()
	sid, aid := string(telemetry.KeySessionID), string(telemetry.KeyAgentID)
	write := func(t *testing.T, s TraceStore, session, agent string, from, to int) {
		t.Helper()
		for i := from; i < to; i++ {
			var spans []telemetry.Span
			for j := 0; j < b.SpansPerTrace; j++ {
				spans = append(spans, telemetry.Span{TraceID: fmt.Sprintf("%s-t%05d", session, i), SpanID: fmt.Sprintf("%s-t%05d-%d", session, i, j), Name: "arbor.turn.step",
					Start: T0().Add(time.Duration(i*10+j) * time.Millisecond), End: T0().Add(time.Duration(i*10+j+1) * time.Millisecond),
					Attributes: attrs(sid, session, aid, agent)})
			}
			require.NoError(t, s.Writer.WriteSpans(ctx, spans))
		}
	}
	// traces of a session read back, by trace id in the order of the spans
	held := func(t *testing.T, s TraceStore, q telemetry.TraceQuery) map[string]int {
		t.Helper()
		got, err := s.Reader.TraceSpans(ctx, q)
		require.NoError(t, err)
		out := map[string]int{}
		for _, sp := range got {
			out[sp.TraceID]++
		}
		return out
	}
	id := func(session string, i int) string { return fmt.Sprintf("%s-t%05d", session, i) }

	t.Run("ASessionReadsBackItsNewestWholeTraces", func(t *testing.T) {
		s := f(t)
		n := b.Traces * 3
		write(t, s, "s1", "a1", 0, n)
		got := held(t, s, telemetry.TraceQuery{SessionID: "s1"})
		assert.Len(t, got, b.Traces, "a session keeps its bound of traces")
		for i := 0; i < n; i++ {
			if i < n-b.Traces {
				assert.Zero(t, got[id("s1", i)], "trace %d is the oldest and gone", i)
			} else {
				assert.Equal(t, b.SpansPerTrace, got[id("s1", i)], "trace %d is kept whole, never half", i)
			}
		}
		spans, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
		require.NoError(t, err)
		for i := 1; i < len(spans); i++ {
			assert.False(t, spans[i].Start.Before(spans[i-1].Start), "oldest first by start")
		}
	})
	t.Run("ABusySessionCannotEvictAnothersNewestTraces", func(t *testing.T) {
		s := f(t)
		write(t, s, "quiet", "aq", 0, 5)
		write(t, s, "busy", "ab", 0, b.Traces*4)
		got := held(t, s, telemetry.TraceQuery{SessionID: "quiet"})
		assert.Len(t, got, 5, "the quiet session's traces are all there")
		for i := 0; i < 5; i++ {
			assert.Equal(t, b.SpansPerTrace, got[id("quiet", i)])
		}
		assert.Len(t, held(t, s, telemetry.TraceQuery{SessionID: "busy"}), b.Traces)
	})
	t.Run("AnAgentsAndATracesReadsAgreeWithWhatIsKept", func(t *testing.T) {
		s := f(t)
		n := b.Traces + 40
		write(t, s, "s1", "a1", 0, n)
		write(t, s, "s2", "a2", 0, 3)
		byAgent := held(t, s, telemetry.TraceQuery{AgentID: "a1"})
		assert.Equal(t, held(t, s, telemetry.TraceQuery{SessionID: "s1"}), byAgent, "an agent reads what its session keeps")
		assert.Len(t, held(t, s, telemetry.TraceQuery{AgentID: "a2"}), 3)
		assert.Empty(t, held(t, s, telemetry.TraceQuery{TraceID: id("s1", 0)}), "an evicted trace reads nothing")
		assert.Equal(t, b.SpansPerTrace, held(t, s, telemetry.TraceQuery{TraceID: id("s1", n-1)})[id("s1", n-1)])
	})
	t.Run("EraseAfterEvictionLeavesNothingOfTheSession", func(t *testing.T) {
		s := f(t)
		write(t, s, "s1", "a1", 0, b.Traces+20)
		write(t, s, "s2", "a2", 0, 3)
		require.NoError(t, s.Writer.EraseSession(ctx, "s1", nil))
		assert.Empty(t, held(t, s, telemetry.TraceQuery{SessionID: "s1"}))
		assert.Empty(t, held(t, s, telemetry.TraceQuery{AgentID: "a1"}))
		assert.Len(t, held(t, s, telemetry.TraceQuery{SessionID: "s2"}), 3)
	})
	t.Run("ACursorAtARecordThatIsGonePagesOnFromTheOldestKept", func(t *testing.T) {
		s := f(t)
		put := func(from, to int) {
			for i := from; i < to; i++ {
				require.NoError(t, s.Writer.WriteLogs(ctx, []telemetry.Log{{TraceID: fmt.Sprintf("l%05d", i), SpanID: "x", Time: T0().Add(time.Duration(i) * time.Millisecond),
					Severity: "INFO", Body: fmt.Sprintf("r%05d", i), Attributes: attrs(sid, "s1")}}))
			}
		}
		put(0, 1)
		first, err := s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s1"})
		require.NoError(t, err)
		require.Len(t, first, 1)
		n := b.Logs + 50
		put(1, n)
		var bodies []string
		after := first[0].ID
		for {
			page, err := s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s1", After: after, Limit: 100})
			require.NoError(t, err, "a cursor at an evicted record is no error")
			if len(page) == 0 {
				break
			}
			for _, l := range page {
				bodies = append(bodies, l.Body)
			}
			after = page[len(page)-1].ID
		}
		require.Len(t, bodies, b.Logs, "the session keeps its bound of records")
		for i, body := range bodies {
			assert.Equal(t, fmt.Sprintf("r%05d", n-b.Logs+i), body, "the oldest kept first, none twice, none skipped")
		}
	})
	t.Run("ASessionIdleForTheRetention", func(t *testing.T) {
		s := f(t)
		write(t, s, "idle", "ai", 0, 3)
		s.Advance(telemetry.DefaultTraceRetention / 2)
		write(t, s, "live", "al", 0, 3)
		s.Advance(telemetry.DefaultTraceRetention/2 + time.Minute)
		write(t, s, "live", "al", 3, 4)
		if b.ForgetsByAge {
			assert.Empty(t, held(t, s, telemetry.TraceQuery{SessionID: "idle"}), "idle for the retention: forgotten")
		} else {
			assert.Len(t, held(t, s, telemetry.TraceQuery{SessionID: "idle"}), 3, "forgotten by the ceiling only: kept while the room lasts")
		}
		assert.Len(t, held(t, s, telemetry.TraceQuery{SessionID: "live"}), 4, "written since: kept")
	})
}
