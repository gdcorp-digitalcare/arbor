// Package telemetrytest holds the contract suites of the telemetry read
// side (docs/2026-11-10-design-telemetry-read.md): RunTraces for every
// telemetry.TraceReader, RunSeries for every telemetry.SeriesReader, each
// run against the in-memory implementation and the fleet's (on the memory
// ephemeral store and on Redis). A behavior difference between them is a
// bug in the abstraction.
package telemetrytest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"

	"github.com/loaapp/arbor/telemetry"
)

// TraceStore is one fresh, empty trace store for a test: its read and
// write sides, a switch that takes it down (true) and back (false), one
// that fails its next read, one that fails the write of the next erased
// mark (and nothing else), and the clock the store's erased marks are
// measured by, advanced by Advance.
type TraceStore struct {
	Reader       telemetry.TraceReader
	Writer       telemetry.TraceWriter
	Down         func(down bool)
	FailNext     func()
	FailNextMark func()
	Advance      func(d time.Duration)
	// MarkLife is how long the store's erased mark lives; zero is
	// telemetry.EraseMarkLifeFor(0), the default retention's.
	MarkLife time.Duration
}

// markLife is s's MarkLife, the default where it gives none.
func (s TraceStore) markLife() time.Duration {
	if s.MarkLife > 0 {
		return s.MarkLife
	}
	return telemetry.EraseMarkLifeFor(0)
}

// TraceFactory builds a TraceStore.
type TraceFactory func(t *testing.T) TraceStore

var ctx = context.Background()

// T0 is the suite's clock origin.
func T0() time.Time { return time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC) }

// RunTraces runs the trace read's contract (telemetry.TraceReader's
// comment) against stores built by f.
func RunTraces(t *testing.T, f TraceFactory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, TraceStore){
		"SpansByTraceSessionAndAgent":             spansByTraceSessionAndAgent,
		"ATraceWrittenInBatchesReadsWhole":        traceInBatches,
		"LogsByTraceSessionAndAgent":              logsByTraceSessionAndAgent,
		"SessionLogsPageByCursor":                 sessionLogsPage,
		"SessionLogsFollowArrivalNotTime":         sessionLogsArrival,
		"DownFailsEveryCallAndKeepsWhatWas":       traceStoreDown,
		"OneReadFails":                            traceOneReadFails,
		"EraseSessionLeavesNothingOfIt":           eraseSession,
		"DownFailsTheEraseAndKeepsWhatWas":        eraseSessionDown,
		"LateTelemetryOfAnErasedSessionIsDropped": lateWritesDropped,
		"AnotherSessionLosesNothingToTheMark":     markSparesOthers,
		"TheMarkLapsesAndWritesAreStoredAgain":    markLapses,
		"AMarkThatCannotBeWrittenFailsTheErase":   markFailureFailsErase,
		"ARecordLaterThanTheExportsIsDropped":     markOutlivesTheExports,
		"EveryLiveMarkIsKept":                     everyLiveMarkKept,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

func attrs(kv ...string) map[attribute.Key]string {
	out := map[attribute.Key]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		out[attribute.Key(kv[i])] = kv[i+1]
	}
	return out
}

// Spans of two sessions: s1's turn of a1 (a root and a step), s1's turn of
// a2, s2's turn of a9.
func fixtureSpans() []telemetry.Span {
	t0 := T0()
	sid, aid := string(telemetry.KeySessionID), string(telemetry.KeyAgentID)
	return []telemetry.Span{
		{TraceID: "t1", SpanID: "b2", ParentID: "b1", Name: "arbor.turn.step", Start: t0.Add(10 * time.Millisecond), End: t0.Add(20 * time.Millisecond), Status: "Unset",
			Attributes: attrs(sid, "s1", aid, "a1", string(telemetry.KeyTurnStep), "1")},
		{TraceID: "t1", SpanID: "b1", Name: "arbor.turn", Start: t0, End: t0.Add(30 * time.Millisecond), Status: "Error", StatusMessage: "it broke",
			Attributes: attrs(sid, "s1", aid, "a1", string(telemetry.KeyTurnEpoch), "1", string(telemetry.KeyNodeID), "n1")},
		{TraceID: "t2", SpanID: "c1", Name: "arbor.turn", Start: t0.Add(time.Second), End: t0.Add(2 * time.Second), Status: "Unset",
			Attributes: attrs(sid, "s1", aid, "a2")},
		{TraceID: "t3", SpanID: "d1", Name: "arbor.turn", Start: t0.Add(time.Second), End: t0.Add(2 * time.Second), Status: "Unset",
			Attributes: attrs(sid, "s2", aid, "a9")},
	}
}

func spanIDs(spans []telemetry.Span) []string {
	out := []string{}
	for _, s := range spans {
		out = append(out, s.SpanID)
	}
	return out
}

func spansByTraceSessionAndAgent(t *testing.T, s TraceStore) {
	require.NoError(t, s.Writer.WriteSpans(ctx, fixtureSpans()))

	got, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{TraceID: "t1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"b1", "b2"}, spanIDs(got), "oldest first by start")
	want := fixtureSpans()[1]
	assert.Equal(t, want.Name, got[0].Name)
	assert.Equal(t, want.Status, got[0].Status)
	assert.Equal(t, want.StatusMessage, got[0].StatusMessage)
	assert.True(t, want.Start.Equal(got[0].Start) && want.End.Equal(got[0].End), "the times as written")
	assert.Equal(t, want.Attributes, got[0].Attributes, "every attribute as written")
	assert.Equal(t, "b1", got[1].ParentID)

	got, err = s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"b1", "b2", "c1"}, spanIDs(got), "every span of the session, across its traces")

	got, err = s.Reader.TraceSpans(ctx, telemetry.TraceQuery{AgentID: "a2"})
	require.NoError(t, err)
	assert.Equal(t, []string{"c1"}, spanIDs(got))

	got, err = s.Reader.TraceSpans(ctx, telemetry.TraceQuery{TraceID: "t1", SessionID: "s2"})
	require.NoError(t, err)
	assert.Empty(t, got, "every field set must match")

	got, err = s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1", AgentID: "a1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"b1", "b2"}, spanIDs(got))

	got, err = s.Reader.TraceSpans(ctx, telemetry.TraceQuery{})
	require.NoError(t, err)
	assert.Empty(t, got, "an empty query names nothing")

	got, err = s.Reader.TraceSpans(ctx, telemetry.TraceQuery{TraceID: "nope"})
	require.NoError(t, err)
	assert.Empty(t, got)
}

func traceInBatches(t *testing.T, s TraceStore) {
	spans := fixtureSpans()
	require.NoError(t, s.Writer.WriteSpans(ctx, spans[:1])) // the child ends first
	require.NoError(t, s.Writer.WriteSpans(ctx, spans[1:2]))
	require.NoError(t, s.Writer.WriteSpans(ctx, spans[1:2][:0]))
	got, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"b1", "b2"}, spanIDs(got), "one trace, two batches: each span once")
	got, err = s.Reader.TraceSpans(ctx, telemetry.TraceQuery{AgentID: "a1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"b1", "b2"}, spanIDs(got))
}

func fixtureLogs() []telemetry.Log {
	t0 := T0()
	sid, aid := string(telemetry.KeySessionID), string(telemetry.KeyAgentID)
	return []telemetry.Log{
		{TraceID: "t1", SpanID: "b1", Time: t0, Severity: "DEBUG", Body: "one", Attributes: attrs(sid, "s1", aid, "a1")},
		{TraceID: "t1", SpanID: "b2", Time: t0.Add(time.Millisecond), Severity: "INFO", Body: "two",
			Attributes: attrs(sid, "s1", aid, "a1", string(telemetry.KeyTurnEpoch), "3", string(telemetry.KeyLogSource), "script", "k", "v")},
		{TraceID: "t3", SpanID: "d1", Time: t0.Add(2 * time.Millisecond), Severity: "INFO", Body: "other session", Attributes: attrs(sid, "s2", aid, "a9")},
		{Time: t0.Add(3 * time.Millisecond), Severity: "WARN", Body: "three", Attributes: attrs(sid, "s1", aid, "a2")}, // outside any trace
		{TraceID: "t1", SpanID: "b1", Time: t0.Add(4 * time.Millisecond), Severity: "ERROR", Body: "four", Attributes: attrs(sid, "s1", aid, "a1")},
	}
}

func logBodies(ls []telemetry.Log) []string {
	out := []string{}
	for _, l := range ls {
		out = append(out, l.Body)
	}
	return out
}

func sessionBodies(ls []telemetry.SessionLog) []string {
	out := []string{}
	for _, l := range ls {
		out = append(out, l.Body)
	}
	return out
}

func logsByTraceSessionAndAgent(t *testing.T, s TraceStore) {
	require.NoError(t, s.Writer.WriteLogs(ctx, fixtureLogs()))
	got, err := s.Reader.TraceLogs(ctx, telemetry.TraceQuery{TraceID: "t1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"one", "two", "four"}, logBodies(got), "in arrival order")
	two := got[1]
	assert.Equal(t, "b2", two.SpanID)
	assert.Equal(t, fixtureLogs()[1].Attributes, two.Attributes, "every attribute as written")
	assert.True(t, fixtureLogs()[1].Time.Equal(two.Time))
	assert.Equal(t, "INFO", two.Severity)

	got, err = s.Reader.TraceLogs(ctx, telemetry.TraceQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"one", "two", "three", "four"}, logBodies(got), "a session's records, a line outside any trace among them")

	got, err = s.Reader.TraceLogs(ctx, telemetry.TraceQuery{AgentID: "a2"})
	require.NoError(t, err)
	assert.Equal(t, []string{"three"}, logBodies(got))

	got, err = s.Reader.TraceLogs(ctx, telemetry.TraceQuery{})
	require.NoError(t, err)
	assert.Empty(t, got)
}

func sessionLogsPage(t *testing.T, s TraceStore) {
	require.NoError(t, s.Writer.WriteLogs(ctx, fixtureLogs()))
	all, err := s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"one", "two", "three", "four"}, sessionBodies(all), "newest last")
	assert.Equal(t, []string{"debug", "info", "warn", "error"}, []string{all[0].Level, all[1].Level, all[2].Level, all[3].Level})
	for _, l := range all {
		assert.NotEmpty(t, l.ID, "every record has its cursor")
	}

	page := func(q telemetry.SessionLogQuery) []string {
		t.Helper()
		q.SessionID = "s1"
		got, err := s.Reader.SessionLogs(ctx, q)
		require.NoError(t, err)
		return sessionBodies(got)
	}
	assert.Equal(t, []string{"one", "two", "four"}, page(telemetry.SessionLogQuery{AgentID: "a1"}))
	assert.Equal(t, []string{"three", "four"}, page(telemetry.SessionLogQuery{MinLevel: "warn"}))
	assert.Equal(t, []string{"three", "four"}, page(telemetry.SessionLogQuery{Limit: 2}), "no cursor: the newest limit")
	assert.Equal(t, []string{"three", "four"}, page(telemetry.SessionLogQuery{After: all[1].ID}))
	assert.Equal(t, []string{"three"}, page(telemetry.SessionLogQuery{After: all[1].ID, Limit: 1}), "after a cursor: the oldest limit")
	assert.Empty(t, page(telemetry.SessionLogQuery{After: all[3].ID}), "nothing after the newest")

	_, err = s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s1", After: "nope"})
	assert.True(t, errors.Is(err, telemetry.ErrLogCursor), "a malformed cursor: %v", err)

	none, err := s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s-none"})
	require.NoError(t, err)
	assert.Empty(t, none)
}

func sessionLogsArrival(t *testing.T, s TraceStore) {
	t0 := T0()
	sid := string(telemetry.KeySessionID)
	require.NoError(t, s.Writer.WriteLogs(ctx, []telemetry.Log{{Time: t0.Add(time.Second), Severity: "INFO", Body: "first written", Attributes: attrs(sid, "s1")}}))
	first, err := s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s1"})
	require.NoError(t, err)
	require.Len(t, first, 1)
	require.NoError(t, s.Writer.WriteLogs(ctx, []telemetry.Log{{Time: t0, Severity: "INFO", Body: "stamped earlier, written later", Attributes: attrs(sid, "s1")}}))
	after, err := s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s1", After: first[0].ID})
	require.NoError(t, err)
	assert.Equal(t, []string{"stamped earlier, written later"}, sessionBodies(after), "a follower sees what arrived after its cursor")
}

func traceStoreDown(t *testing.T, s TraceStore) {
	require.NoError(t, s.Writer.WriteSpans(ctx, fixtureSpans()[:2]))
	require.NoError(t, s.Writer.WriteLogs(ctx, fixtureLogs()[:1]))
	s.Down(true)
	_, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{TraceID: "t1"})
	assert.Error(t, err, "TraceSpans")
	_, err = s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
	assert.Error(t, err, "TraceSpans by session")
	_, err = s.Reader.TraceLogs(ctx, telemetry.TraceQuery{TraceID: "t1"})
	assert.Error(t, err, "TraceLogs")
	_, err = s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s1"})
	assert.Error(t, err, "SessionLogs")
	assert.Error(t, s.Writer.WriteSpans(ctx, fixtureSpans()[2:3]), "WriteSpans")
	assert.Error(t, s.Writer.WriteLogs(ctx, fixtureLogs()[1:2]), "WriteLogs")
	s.Down(false)

	got, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"b1", "b2"}, spanIDs(got), "what was there is there; nothing written while down")
	logs, err := s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"one"}, sessionBodies(logs))
}

func traceOneReadFails(t *testing.T, s TraceStore) {
	require.NoError(t, s.Writer.WriteSpans(ctx, fixtureSpans()))
	s.FailNext()
	_, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{TraceID: "t1"})
	assert.Error(t, err)
	got, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{TraceID: "t1"})
	require.NoError(t, err, "one shot")
	assert.Equal(t, []string{"b1", "b2"}, spanIDs(got))
}

// eraseFixture is the fixtures and a span of a1 outside any session (an
// agent's own trace), so an erase must reach the session's agents too.
func eraseFixture(t *testing.T, s TraceStore) {
	t.Helper()
	spans := append(fixtureSpans(), telemetry.Span{TraceID: "t4", SpanID: "e1", Name: "arbor.turn", Start: T0().Add(3 * time.Second), End: T0().Add(4 * time.Second),
		Status: "Unset", Attributes: attrs(string(telemetry.KeyAgentID), "a1")})
	require.NoError(t, s.Writer.WriteSpans(ctx, spans))
	require.NoError(t, s.Writer.WriteLogs(ctx, fixtureLogs()))
}

// assertSessionGone checks nothing of s1 reads: by its traces, the session
// or its agents (a2 was not named to the erase: the store finds it).
func assertSessionGone(t *testing.T, s TraceStore) {
	t.Helper()
	for _, q := range []telemetry.TraceQuery{{SessionID: "s1"}, {TraceID: "t1"}, {TraceID: "t2"}, {TraceID: "t4"}, {AgentID: "a1"}, {AgentID: "a2"}} {
		spans, err := s.Reader.TraceSpans(ctx, q)
		require.NoError(t, err)
		assert.Empty(t, spans, "spans of %+v", q)
		logs, err := s.Reader.TraceLogs(ctx, q)
		require.NoError(t, err)
		assert.Empty(t, logs, "records of %+v", q)
	}
	logs, err := s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Empty(t, logs, "the session's records")
}

func assertOtherSessionKept(t *testing.T, s TraceStore) {
	t.Helper()
	spans, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s2"})
	require.NoError(t, err)
	assert.Equal(t, []string{"d1"}, spanIDs(spans), "another session's spans stay")
	logs, err := s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s2"})
	require.NoError(t, err)
	assert.Equal(t, []string{"other session"}, sessionBodies(logs), "and its records")
}

// A purge's erase: the session's spans and records, by its traces, its
// session and every agent of it, go; another session's stay; a second
// erase is no error.
func eraseSession(t *testing.T, s TraceStore) {
	eraseFixture(t, s)
	require.NoError(t, s.Writer.EraseSession(ctx, "s1", []string{"a1"}))
	assertSessionGone(t, s)
	assertOtherSessionKept(t, s)
	require.NoError(t, s.Writer.EraseSession(ctx, "s1", []string{"a1"}), "a second erase")
	require.NoError(t, s.Writer.EraseSession(ctx, "s-none", nil), "a session the store never held")
}

// A store that is down fails the erase and keeps what it held; once it is
// back the erase finishes.
func eraseSessionDown(t *testing.T, s TraceStore) {
	eraseFixture(t, s)
	s.Down(true)
	assert.Error(t, s.Writer.EraseSession(ctx, "s1", []string{"a1"}))
	s.Down(false)
	spans, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"b1", "b2", "c1"}, spanIDs(spans), "nothing erased while down")
	require.NoError(t, s.Writer.EraseSession(ctx, "s1", []string{"a1"}))
	assertSessionGone(t, s)
	assertOtherSessionKept(t, s)
}

// lateSpan and lateLog are what a turn emits after its session's purge
// erased the store: the turn's last record and its span's end trail the
// commit the purge saw (telemetry.EraseMarkLife).
func lateSpan() telemetry.Span {
	return telemetry.Span{TraceID: "t1", SpanID: "late1", Name: "arbor.turn", Start: T0().Add(5 * time.Second), End: T0().Add(6 * time.Second),
		Status: "Unset", Attributes: attrs(string(telemetry.KeySessionID), "s1", string(telemetry.KeyAgentID), "a1")}
}

func lateLog() telemetry.Log {
	return telemetry.Log{TraceID: "t1", SpanID: "late1", Time: T0().Add(5 * time.Second), Severity: "INFO", Body: "turn final",
		Attributes: attrs(string(telemetry.KeySessionID), "s1", string(telemetry.KeyAgentID), "a1")}
}

// A span and a record of an erased session that arrive after the erase
// are dropped: not read by the session, by their trace, by their agent,
// nor in the session's records.
func lateWritesDropped(t *testing.T, s TraceStore) {
	eraseFixture(t, s)
	require.NoError(t, s.Writer.EraseSession(ctx, "s1", []string{"a1"}))
	require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{lateSpan()}), "a dropped write is no error")
	require.NoError(t, s.Writer.WriteLogs(ctx, []telemetry.Log{lateLog()}))
	assertSessionGone(t, s)
	assertOtherSessionKept(t, s)
}

// A session that was not erased loses nothing when another is erased, and
// a batch that carries the erased one's late telemetry beside its own
// keeps its own.
func markSparesOthers(t *testing.T, s TraceStore) {
	eraseFixture(t, s)
	require.NoError(t, s.Writer.EraseSession(ctx, "s1", []string{"a1"}))
	sid, aid := string(telemetry.KeySessionID), string(telemetry.KeyAgentID)
	other := telemetry.Span{TraceID: "t3", SpanID: "d2", Name: "arbor.turn.step", Start: T0().Add(3 * time.Second), End: T0().Add(4 * time.Second),
		Status: "Unset", Attributes: attrs(sid, "s2", aid, "a9")}
	otherLog := telemetry.Log{TraceID: "t3", SpanID: "d2", Time: T0().Add(3 * time.Second), Severity: "INFO", Body: "other late",
		Attributes: attrs(sid, "s2", aid, "a9")}
	require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{lateSpan(), other}))
	require.NoError(t, s.Writer.WriteLogs(ctx, []telemetry.Log{lateLog(), otherLog}))
	assertSessionGone(t, s)
	spans, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s2"})
	require.NoError(t, err)
	assert.Equal(t, []string{"d1", "d2"}, spanIDs(spans), "the other session's span of the same batch is stored")
	logs, err := s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s2"})
	require.NoError(t, err)
	assert.Equal(t, []string{"other session", "other late"}, sessionBodies(logs))
}

// The mark is a guard for telemetry that trails the erase, not a ban: once
// its life has passed (the store's clock advanced, never a sleep) a write
// for the session id is stored again, as a session's id may be written to
// again by an app that reuses it.
func markLapses(t *testing.T, s TraceStore) {
	eraseFixture(t, s)
	require.NoError(t, s.Writer.EraseSession(ctx, "s1", []string{"a1"}))
	s.Advance(s.markLife() - time.Second)
	require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{lateSpan()}))
	got, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Empty(t, got, "within the mark's life")
	s.Advance(2 * time.Second)
	require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{lateSpan()}))
	require.NoError(t, s.Writer.WriteLogs(ctx, []telemetry.Log{lateLog()}))
	got, err = s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"late1"}, spanIDs(got), "past it")
	logs, err := s.Reader.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"turn final"}, sessionBodies(logs))
}

// A record trailing the erase by more than the exports' bound (a node
// stalled past telemetry.EraseMarkLife) is still dropped while a record of
// the session could still be alive: the mark lives the retention beside it
// (telemetry.EraseMarkLifeFor), so a purged session's records never come
// back inside the retention.
func markOutlivesTheExports(t *testing.T, s TraceStore) {
	eraseFixture(t, s)
	require.NoError(t, s.Writer.EraseSession(ctx, "s1", []string{"a1"}))
	s.Advance(telemetry.EraseMarkLife + time.Minute)
	require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{lateSpan()}))
	require.NoError(t, s.Writer.WriteLogs(ctx, []telemetry.Log{lateLog()}))
	assertSessionGone(t, s)
}

// Many purges in a row each keep their mark for its whole life: no bound
// on their number evicts a live one (that would store a purged session's
// late records again).
func everyLiveMarkKept(t *testing.T, s TraceStore) {
	const n = 2000
	for i := range n {
		require.NoError(t, s.Writer.EraseSession(ctx, fmt.Sprintf("p%d", i), nil))
	}
	s.Advance(telemetry.EraseMarkLife + time.Minute)
	sid := string(telemetry.KeySessionID)
	for _, i := range []int{0, n / 2, n - 1} {
		id := fmt.Sprintf("p%d", i)
		require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{{TraceID: "tp" + id, SpanID: "sp" + id, Name: "arbor.turn.step",
			Start: T0(), End: T0().Add(time.Second), Status: "Unset", Attributes: attrs(sid, id)}}))
		got, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: id})
		require.NoError(t, err)
		assert.Empty(t, got, "%s's mark is kept", id)
	}
}

// An erase whose mark could not be written fails (the purge reports its
// traces not erased and says to run again) and deletes nothing; the run
// again erases and marks.
func markFailureFailsErase(t *testing.T, s TraceStore) {
	eraseFixture(t, s)
	s.FailNextMark()
	assert.Error(t, s.Writer.EraseSession(ctx, "s1", []string{"a1"}))
	spans, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{SessionID: "s1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"b1", "b2", "c1"}, spanIDs(spans), "nothing deleted when the mark failed")
	require.NoError(t, s.Writer.EraseSession(ctx, "s1", []string{"a1"}))
	require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{lateSpan()}))
	require.NoError(t, s.Writer.WriteLogs(ctx, []telemetry.Log{lateLog()}))
	assertSessionGone(t, s)
}
