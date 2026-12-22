package telemetry_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

func TestQueryLogs_BySessionAgentLevelAndCursor(t *testing.T) {
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	log := tel.Logger()
	ses := func(s, a string) *slog.Logger {
		return log.With(slog.String(string(telemetry.KeySessionID), s), slog.String(string(telemetry.KeyAgentID), a))
	}
	ctx, span := tel.Tracer("test").Start(context.Background(), "arbor.turn.run")
	ses("s1", "a1").DebugContext(ctx, "one")
	ses("s1", "a1").InfoContext(ctx, "two", slog.Int64(string(telemetry.KeyTurnEpoch), 3), slog.Int(string(telemetry.KeyTurnStep), 2),
		slog.String(string(telemetry.KeyLogSource), telemetry.LogSourceScript), slog.String("k", "v"))
	ses("s2", "a9").InfoContext(ctx, "other session")
	ses("s1", "a2").WarnContext(ctx, "three")
	ses("s1", "a1").ErrorContext(ctx, "four")
	span.End()

	all := tel.Store().QueryLogs(telemetry.LogQuery{SessionID: "s1"})
	require.Len(t, all, 4)
	msgs := func(rs []telemetry.LogRecord) []string {
		out := make([]string, len(rs))
		for i, r := range rs {
			out[i] = r.Body
		}
		return out
	}
	assert.Equal(t, []string{"one", "two", "three", "four"}, msgs(all), "newest last")
	assert.Equal(t, []string{"debug", "info", "warn", "error"}, []string{all[0].Level, all[1].Level, all[2].Level, all[3].Level})
	two := all[1]
	assert.Equal(t, "3", two.Attr(telemetry.KeyTurnEpoch))
	assert.Equal(t, "2", two.Attr(telemetry.KeyTurnStep))
	assert.Equal(t, telemetry.LogSourceScript, two.Attr(telemetry.KeyLogSource))
	assert.Equal(t, span.SpanContext().TraceID().String(), two.TraceID)
	assert.Equal(t, span.SpanContext().SpanID().String(), two.SpanID)

	assert.Equal(t, []string{"one", "two", "four"}, msgs(tel.Store().QueryLogs(telemetry.LogQuery{SessionID: "s1", AgentID: "a1"})))
	assert.Equal(t, []string{"three", "four"}, msgs(tel.Store().QueryLogs(telemetry.LogQuery{SessionID: "s1", MinLevel: "warn"})))
	assert.Equal(t, []string{"three", "four"}, msgs(tel.Store().QueryLogs(telemetry.LogQuery{SessionID: "s1", Limit: 2})), "no cursor: the newest limit")

	// Pages forward from a cursor; a cursor survives its string form.
	c, err := telemetry.ParseLogCursor(all[1].Cursor.String())
	require.NoError(t, err)
	assert.Equal(t, all[1].Cursor, c)
	assert.Equal(t, []string{"three", "four"}, msgs(tel.Store().QueryLogs(telemetry.LogQuery{SessionID: "s1", After: c})))
	assert.Equal(t, []string{"three"}, msgs(tel.Store().QueryLogs(telemetry.LogQuery{SessionID: "s1", After: c, Limit: 1})), "after a cursor: the oldest limit")
	assert.Empty(t, tel.Store().QueryLogs(telemetry.LogQuery{SessionID: "s1", After: all[3].Cursor}))
	for i := 1; i < len(all); i++ {
		assert.True(t, all[i-1].Cursor.Before(all[i].Cursor))
	}

	_, err = telemetry.ParseLogCursor("nope")
	assert.Error(t, err)
	assert.Equal(t, "", telemetry.NormalizeLevel("verbose"))
	assert.Equal(t, "warn", telemetry.NormalizeLevel("WARN+2"))

	_, err = telemetry.ParseLogCursor("not-a-number")
	assert.Error(t, err)
}

// The race the sequence exists for: a record stamped later but exported
// first still sorts, and cursors, before one stamped earlier but exported
// after it, so a follower polling after the first export's cursor still
// sees the second (docs/tasks.md §2 "the in-memory log store keeps no
// arrival sequence ... can miss a line stamped earlier but stored later").
func TestQueryLogs_ArrivalSequenceSurvivesOutOfOrderTimestamps(t *testing.T) {
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	store := tel.Store()
	ctx := context.Background()
	handler := tel.Logger().Handler()

	later := time.Now().UTC()
	earlier := later.Add(-time.Minute)
	emit := func(at time.Time, msg string) {
		r := slog.NewRecord(at, slog.LevelInfo, msg, 0)
		r.AddAttrs(slog.String(string(telemetry.KeySessionID), "s1"))
		require.NoError(t, handler.Handle(ctx, r))
	}

	// First export, stamped later; the follower polls and remembers its
	// cursor before the second (earlier-stamped) record even exists.
	emit(later, "first exported, later timestamp")
	require.NoError(t, tel.ForceFlush(ctx))
	first := store.QueryLogs(telemetry.LogQuery{SessionID: "s1"})
	require.Len(t, first, 1)
	assert.Equal(t, "first exported, later timestamp", first[0].Body)

	// Second export, stamped earlier than the first: under the old
	// (Time, per-timestamp ordinal) cursor, this would sort before the
	// first record's cursor and never be seen by a follower polling after
	// it (docs/tasks.md §2). Arrival order (Seq) does not have that hole.
	emit(earlier, "second exported, earlier timestamp")
	require.NoError(t, tel.ForceFlush(ctx))

	after := store.QueryLogs(telemetry.LogQuery{SessionID: "s1", After: first[0].Cursor})
	require.Len(t, after, 1, "the follower must still see the second export")
	assert.Equal(t, "second exported, earlier timestamp", after[0].Body)
	assert.True(t, after[0].Time.Before(first[0].Time), "its own timestamp is indeed the earlier one")
	assert.True(t, first[0].Cursor.Before(after[0].Cursor), "but it cursors after, by arrival")
}
