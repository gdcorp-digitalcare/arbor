package fleet_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/telemetry/fleet"
	"github.com/loaapp/arbor/telemetry/telemetrytest"
)

func memoryTraces(t *testing.T) telemetrytest.TraceStore {
	eph := memory.NewEphemeralStore()
	clock := memory.NewClock(telemetrytest.T0())
	s := fleet.NewTraces(eph, clock, 0)
	return telemetrytest.TraceStore{Reader: s, Writer: s, Down: eph.Unavailable,
		FailNext:     func() { eph.FailNext("ReadStreams", nil) },
		FailNextMark: func() { eph.FailNext("HashSet", nil) },
		Advance:      clock.Advance}
}

// The fleet's trace store on the memory ephemeral store; the same suite
// runs on Redis in the integration build (traces_redis_test.go).
func TestTraces_Contract(t *testing.T) {
	telemetrytest.RunTraces(t, memoryTraces)
	telemetrytest.RunTraceFilter(t, memoryTraces)
	telemetrytest.RunBound(t, memoryTraces, telemetrytest.Bound{Traces: fleet.MaxIndexEntries, SpansPerTrace: 2, Logs: fleet.MaxLogEntries, ForgetsByAge: true})
}

// A session's index keeps MaxIndexEntries traces and a trace trimmed off it
// is deleted with it (the same suite runs on Redis in the integration build).
func TestTraces_SessionIndexTrim(t *testing.T) {
	telemetrytest.RunSessionIndexTrim(t, memoryTraces, fleet.MaxIndexEntries)
}

// What is trimmed off a session's index is deleted: the trace streams the
// session holds are the index's, and an agent's index trims without deleting.
func TestTraces_TrimmedTracesLeaveNoStream(t *testing.T) {
	ctx := context.Background()
	eph := memory.NewEphemeralStore()
	clock := memory.NewClock(telemetrytest.T0())
	s := fleet.NewTraces(eph, clock, 0)
	const extra = 5
	for i := 0; i < fleet.MaxIndexEntries+extra; i++ {
		id := fmt.Sprintf("t%05d", i)
		require.NoError(t, s.WriteSpans(ctx, []telemetry.Span{{TraceID: id, SpanID: "b", Name: "arbor.turn", Start: telemetrytest.T0(),
			Attributes: map[attribute.Key]string{telemetry.KeySessionID: "s1", telemetry.KeyAgentID: "ag1"}}}))
	}
	streams := 0
	for i := 0; i < fleet.MaxIndexEntries+extra; i++ {
		info, err := eph.StreamInfo(ctx, fleet.TraceKey(fmt.Sprintf("t%05d", i)), clock.Now())
		require.NoError(t, err)
		if i < extra {
			assert.Zero(t, info.Length, "trace %d", i)
		}
		if info.Length > 0 {
			streams++
		}
	}
	assert.Equal(t, fleet.MaxIndexEntries, streams)
	info, err := eph.StreamInfo(ctx, fleet.SessionTracesKey("s1"), clock.Now())
	require.NoError(t, err)
	assert.Equal(t, fleet.MaxIndexEntries, info.Length)
}

// A store that is down says so as the ephemeral store does: unavailable,
// retryable.
func TestTraces_DownIsUnavailable(t *testing.T) {
	eph := memory.NewEphemeralStore()
	s := fleet.NewTraces(eph, memory.NewClock(telemetrytest.T0()), 0)
	eph.Unavailable(true)
	_, err := s.TraceSpans(context.Background(), telemetry.TraceQuery{TraceID: "t1"})
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
}

// What the store keeps expires with the retention the node's flag sets,
// counted from the last write of each key.
func TestTraces_Retention(t *testing.T) {
	ctx := context.Background()
	eph := memory.NewEphemeralStore()
	clock := memory.NewClock(telemetrytest.T0())
	s := fleet.NewTraces(eph, clock, time.Hour)
	sp := telemetry.Span{TraceID: "t1", SpanID: "b1", Name: "arbor.turn", Start: telemetrytest.T0(),
		Attributes: map[attribute.Key]string{telemetry.KeySessionID: "s1"}}
	require.NoError(t, s.WriteSpans(ctx, []telemetry.Span{sp}))
	clock.Advance(59 * time.Minute)
	got, err := s.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Len(t, got, 1, "within the retention")
	clock.Advance(2 * time.Minute)
	got, err = s.TraceSpans(ctx, telemetry.TraceQuery{TraceID: "t1"})
	require.NoError(t, err)
	assert.Empty(t, got, "past it")
	assert.Equal(t, fleet.DefaultTraceRetention, 6*time.Hour)
}

// A span of no session and no agent (a health probe's request) is not
// shared: the fleet keeps what a session's reader asks for.
func TestTraces_KeepsOnlyASessionsOrAnAgentsSpans(t *testing.T) {
	ctx := context.Background()
	eph := memory.NewEphemeralStore()
	s := fleet.NewTraces(eph, memory.NewClock(telemetrytest.T0()), 0)
	require.NoError(t, s.WriteSpans(ctx, []telemetry.Span{{TraceID: "t9", SpanID: "h1", Name: "arbor.http.healthz", Attributes: map[attribute.Key]string{}}}))
	got, err := s.TraceSpans(ctx, telemetry.TraceQuery{TraceID: "t9"})
	require.NoError(t, err)
	assert.Empty(t, got)
}

// A trace is bounded: past MaxTraceEntries its oldest entries go.
func TestTraces_ATraceIsSizeBounded(t *testing.T) {
	ctx := context.Background()
	eph := memory.NewEphemeralStore()
	s := fleet.NewTraces(eph, memory.NewClock(telemetrytest.T0()), 0)
	var spans []telemetry.Span
	for i := 0; i < fleet.MaxTraceEntries+5; i++ {
		spans = append(spans, telemetry.Span{TraceID: "t1", SpanID: string(rune('a'+i%26)) + time.Duration(i).String(), Name: "arbor.tool.call",
			Start: telemetrytest.T0().Add(time.Duration(i) * time.Millisecond), Attributes: map[attribute.Key]string{telemetry.KeySessionID: "s1"}})
	}
	require.NoError(t, s.WriteSpans(ctx, spans))
	got, err := s.TraceSpans(ctx, telemetry.TraceQuery{TraceID: "t1"})
	require.NoError(t, err)
	assert.Len(t, got, fleet.MaxTraceEntries)
	assert.Equal(t, spans[5].SpanID, got[0].SpanID, "the oldest went")
}

// The keys: a trace under its own hash tag, a session's index and logs in
// the session's slot (where its streams are), an agent's under its own.
func TestTraces_KeyShapes(t *testing.T) {
	assert.Equal(t, domain.Key{Session: "trace:t1", Name: "entries"}, fleet.TraceKey("t1"))
	assert.Equal(t, domain.Key{Session: "s1", Name: "telemetry:traces"}, fleet.SessionTracesKey("s1"))
	assert.Equal(t, domain.Key{Session: "s1", Name: "telemetry:logs"}, fleet.SessionLogsKey("s1"))
	assert.Equal(t, domain.Key{Session: "agent:a1", Name: "traces"}, fleet.AgentTracesKey("a1"))
	assert.Equal(t, domain.Key{Session: "agent:a1", Name: "logs"}, fleet.AgentLogsKey("a1"))
}

// An erase a failed delete stopped part way is finished by the next one:
// the session's index, which names what to delete, goes last.
func TestTraces_AnEraseStoppedPartWayIsFinishedByTheNext(t *testing.T) {
	ctx := context.Background()
	eph := memory.NewEphemeralStore()
	s := fleet.NewTraces(eph, memory.NewClock(telemetrytest.T0()), 0)
	sid, aid := telemetry.KeySessionID, telemetry.KeyAgentID
	require.NoError(t, s.WriteSpans(ctx, []telemetry.Span{
		{TraceID: "t1", SpanID: "b1", Name: "arbor.turn", Start: telemetrytest.T0(), Attributes: map[attribute.Key]string{sid: "s1", aid: "a1"}},
		{TraceID: "t2", SpanID: "c1", Name: "arbor.turn", Start: telemetrytest.T0(), Attributes: map[attribute.Key]string{sid: "s1", aid: "a1"}},
	}))
	second := 0
	eph.FailWhen("Del", func(k domain.Key) bool { second++; return second == 2 }, nil)
	require.Error(t, s.EraseSession(ctx, "s1", nil))
	got, err := s.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Len(t, got, 1, "one trace went before the failure, the index still names the other")
	require.NoError(t, s.EraseSession(ctx, "s1", nil))
	got, err = s.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = s.TraceSpans(ctx, telemetry.TraceQuery{AgentID: "a1"})
	require.NoError(t, err)
	assert.Empty(t, got, "the agent's index went too")
}

// The fleet's store keeps a span's structure, not the exchange's content:
// the content attributes (telemetry.ContentAttributes) are dropped at its
// write unless the node keeps them (--trace-store-content).
func TestTraces_DropsExchangeContentUnlessKept(t *testing.T) {
	ctx := context.Background()
	sp := telemetry.Span{TraceID: "t1", SpanID: "b1", Name: "arbor.loop.call", Start: telemetrytest.T0(), Attributes: map[attribute.Key]string{
		telemetry.KeySessionID: "s1", telemetry.KeyGenAIRequestModel: "m",
		telemetry.KeyGenAIInputMessages: `[{"role":"user"}]`, telemetry.KeyGenAIOutputMessages: `[]`, telemetry.KeyLangfuseInput: `[]`}}
	lg := telemetry.Log{TraceID: "t1", SpanID: "b1", Time: telemetrytest.T0(), Body: "x", Attributes: map[attribute.Key]string{
		telemetry.KeySessionID: "s1", telemetry.KeyLLMRetractedText: "withdrawn"}}
	for _, keep := range []bool{false, true} {
		eph := memory.NewEphemeralStore()
		s := fleet.NewTraces(eph, memory.NewClock(telemetrytest.T0()), 0).KeepContent(keep)
		require.NoError(t, s.WriteSpans(ctx, []telemetry.Span{sp}))
		require.NoError(t, s.WriteLogs(ctx, []telemetry.Log{lg}))
		spans, err := s.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
		require.NoError(t, err)
		require.Len(t, spans, 1)
		logs, err := s.TraceLogs(ctx, telemetry.TraceQuery{SessionID: "s1"})
		require.NoError(t, err)
		require.Len(t, logs, 1)
		assert.Equal(t, "m", spans[0].Attr(telemetry.KeyGenAIRequestModel), "the structure stays")
		if keep {
			assert.Equal(t, sp.Attributes, spans[0].Attributes, "kept: every attribute as written")
			assert.Equal(t, "withdrawn", logs[0].Attr(telemetry.KeyLLMRetractedText))
			continue
		}
		for _, k := range telemetry.ContentAttributes() {
			assert.NotContains(t, spans[0].Attributes, k)
			assert.NotContains(t, logs[0].Attributes, k)
		}
	}
}

// countingEph counts the calls a store makes on the ephemeral store, by
// method.
type countingEph struct {
	domain.EphemeralStore
	calls map[string]int
}

func (c *countingEph) AppendStream(ctx context.Context, k domain.Key, id *domain.StreamID, f map[string]string, o domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	c.calls["AppendStream"]++
	return c.EphemeralStore.AppendStream(ctx, k, id, f, o, now)
}

func (c *countingEph) HashSet(ctx context.Context, k domain.Key, field, v string, ttl time.Duration, now time.Time) error {
	c.calls["HashSet"]++
	return c.EphemeralStore.HashSet(ctx, k, field, v, ttl, now)
}

func (c *countingEph) HashDel(ctx context.Context, k domain.Key, field string, now time.Time) error {
	c.calls["HashDel"]++
	return c.EphemeralStore.HashDel(ctx, k, field, now)
}

func (c *countingEph) HashGet(ctx context.Context, k domain.Key, field string, now time.Time) (string, bool, error) {
	c.calls["HashGet"]++
	return c.EphemeralStore.HashGet(ctx, k, field, now)
}

func (c *countingEph) HashGetAll(ctx context.Context, k domain.Key, now time.Time) (map[string]string, error) {
	c.calls["HashGetAll"]++
	return c.EphemeralStore.HashGetAll(ctx, k, now)
}

func sessionSpan(id, session, agent string) telemetry.Span {
	a := map[attribute.Key]string{}
	if session != "" {
		a[telemetry.KeySessionID] = session
	}
	if agent != "" {
		a[telemetry.KeyAgentID] = agent
	}
	return telemetry.Span{TraceID: "t-" + id, SpanID: id, Name: "arbor.turn", Start: telemetrytest.T0(), Attributes: a}
}

// The mark's check costs a write one HashGet per distinct session the batch
// names (never a read of every mark), none for a batch that names no
// session; every other call is the same as before the mark.
func TestTraces_TheMarkCheckIsOneReadPerDistinctSession(t *testing.T) {
	ctx := context.Background()
	eph := &countingEph{EphemeralStore: memory.NewEphemeralStore(), calls: map[string]int{}}
	s := fleet.NewTraces(eph, memory.NewClock(telemetrytest.T0()), 0)
	spans := func(in ...telemetry.Span) map[string]int {
		eph.calls = map[string]int{}
		require.NoError(t, s.WriteSpans(ctx, in))
		return eph.calls
	}
	logs := func(in ...telemetry.Log) map[string]int {
		eph.calls = map[string]int{}
		require.NoError(t, s.WriteLogs(ctx, in))
		return eph.calls
	}
	logOf := func(session string) telemetry.Log {
		return telemetry.Log{Body: "x", Attributes: map[attribute.Key]string{telemetry.KeySessionID: session}}
	}
	assert.Equal(t, map[string]int{"AppendStream": 2, "HashGet": 1}, spans(sessionSpan("a", "s1", "")), "k=1: the span, its session index, one read")
	got := spans(sessionSpan("b", "s1", ""), sessionSpan("c", "s2", ""), sessionSpan("d", "s3", ""))
	assert.Equal(t, 3, got["HashGet"], "k=3: three reads")
	assert.Zero(t, got["HashGetAll"])
	got = spans(sessionSpan("e", "s1", ""), sessionSpan("f", "s1", ""), sessionSpan("g", "s1", ""))
	assert.Equal(t, 1, got["HashGet"], "many spans of one session: one read")
	assert.Equal(t, map[string]int{"AppendStream": 2}, spans(sessionSpan("h", "", "ag1")), "an agent's span with no session reads nothing")
	assert.Empty(t, spans(), "an empty batch reads nothing")
	assert.Equal(t, map[string]int{"AppendStream": 1, "HashGet": 1}, logs(logOf("s1")), "k=1, a record")
	assert.Equal(t, map[string]int{"AppendStream": 3, "HashGet": 3}, logs(logOf("s1"), logOf("s2"), logOf("s3")), "k=3, records")
	assert.Equal(t, 1, logs(logOf("s1"), logOf("s1"))["HashGet"], "two records of one session: one read")
}

// An erase is one command on the ephemeral store: N erases are N HashSet
// and no read.
func TestTraces_AnEraseIsOneHashSet(t *testing.T) {
	ctx := context.Background()
	eph := &countingEph{EphemeralStore: memory.NewEphemeralStore(), calls: map[string]int{}}
	s := fleet.NewTraces(eph, memory.NewClock(telemetrytest.T0()), 0)
	const n = 50
	for i := 0; i < n; i++ {
		require.NoError(t, s.EraseSession(ctx, fmt.Sprintf("s%d", i), nil))
	}
	assert.Equal(t, map[string]int{"HashSet": n}, eph.calls, "an erase of a session the store never held reads and deletes nothing")
}

// A session's mark is a key of its own in its slot and survives the
// erase's own deletes, which remove the session's other keys.
func TestTraces_TheMarkSurvivesTheErase(t *testing.T) {
	ctx := context.Background()
	eph := memory.NewEphemeralStore()
	clock := memory.NewClock(telemetrytest.T0())
	s := fleet.NewTraces(eph, clock, 0)
	require.NoError(t, s.WriteSpans(ctx, []telemetry.Span{sessionSpan("a", "s1", "ag1")}))
	require.NoError(t, s.WriteLogs(ctx, []telemetry.Log{{TraceID: "t-a", Body: "x", Attributes: map[attribute.Key]string{telemetry.KeySessionID: "s1"}}}))
	require.NoError(t, s.EraseSession(ctx, "s1", nil))
	marks, err := eph.HashGetAll(ctx, fleet.ErasedKey("s1"), clock.Now())
	require.NoError(t, err)
	assert.Len(t, marks, 1, "the mark exists")
	for _, k := range []domain.Key{fleet.SessionTracesKey("s1"), fleet.SessionLogsKey("s1"), fleet.TraceKey("t-a"), fleet.AgentTracesKey("ag1"), fleet.AgentLogsKey("ag1")} {
		info, err := eph.StreamInfo(ctx, k, clock.Now())
		require.NoError(t, err)
		assert.Zero(t, info.Length, "%v is gone", k)
	}
}

// A lapsed mark a write finds is deleted with one HashDel; a live one stays.
// The lapse is the stored end against the store's clock (the memory
// ephemeral store's own expiry follows the same clock).
func TestTraces_AWriteDeletesALapsedMarkItFinds(t *testing.T) {
	ctx := context.Background()
	eph := &countingEph{EphemeralStore: memory.NewEphemeralStore(), calls: map[string]int{}}
	clock := memory.NewClock(telemetrytest.T0())
	s := fleet.NewTraces(eph, clock, 0)
	require.NoError(t, s.EraseSession(ctx, "old", nil))
	clock.Advance(telemetry.EraseMarkLifeFor(0) - time.Minute)
	require.NoError(t, s.EraseSession(ctx, "young", nil))
	// a mark whose key outlived its end (a store whose expiry is coarser than the clock)
	require.NoError(t, eph.HashSet(ctx, fleet.ErasedKey("stale"), "end", "1", time.Hour, clock.Now()))
	clock.Advance(2 * time.Minute)
	eph.calls = map[string]int{}
	require.NoError(t, s.WriteSpans(ctx, []telemetry.Span{sessionSpan("a", "stale", ""), sessionSpan("b", "young", ""), sessionSpan("c", "old", "")}))
	assert.Equal(t, 3, eph.calls["HashGet"])
	assert.Equal(t, 1, eph.calls["HashDel"], "the stale field is deleted; the expired key reads absent; the live one stays")
	_, ok, err := eph.HashGet(ctx, fleet.ErasedKey("stale"), "end", clock.Now())
	require.NoError(t, err)
	assert.False(t, ok)
	_, ok, err = eph.HashGet(ctx, fleet.ErasedKey("young"), "end", clock.Now())
	require.NoError(t, err)
	assert.True(t, ok, "a live mark stays")
	got, err := s.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "young"})
	require.NoError(t, err)
	assert.Empty(t, got, "and still drops the write")
	got, err = s.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "old"})
	require.NoError(t, err)
	assert.Len(t, got, 1, "an expired mark stores again")
}
