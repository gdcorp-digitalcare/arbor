package storetest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/schedules"
)

// A purged session leaves the schedule's history: its firings and runs
// stay with tick, time and outcome, the session id and the error text
// go; another session's firings are untouched; made again it changes
// nothing.
func testClearSession(t *testing.T, s schedules.Store) {
	ctx := context.Background()
	tick := T0.Add(time.Hour)
	arm(t, s, "brief", "morning", "0 10 * * *", tick)
	require.True(t, claim(t, s, "brief", "morning", tick, "n1", tick.Add(time.Minute), tick))
	f1 := schedules.Firing{App: "brief", Name: "morning", Tick: tick, At: tick, Outcome: domain.ScheduleFired, Session: "s9", Opened: true, Error: "reached s9: the customer's card 4111"}
	require.NoError(t, s.Record(ctx, "n1", f1, tick.Add(24*time.Hour), time.Time{}, 0))
	next := tick.Add(24 * time.Hour)
	require.True(t, claim(t, s, "brief", "morning", next, "n1", next.Add(time.Minute), next))
	f2 := schedules.Firing{App: "brief", Name: "morning", Tick: next, At: next, Outcome: domain.ScheduleFired, Session: "s1", Opened: true}
	require.NoError(t, s.Record(ctx, "n1", f2, next.Add(24*time.Hour), time.Time{}, 0))
	arm(t, s, "brief", "evening", "0 18 * * *", tick)
	require.True(t, claim(t, s, "brief", "evening", tick, "n1", tick.Add(time.Minute), tick))
	require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "evening", Tick: tick, At: tick, Outcome: domain.ScheduleFailed, Session: "s9", Error: "s9 refused"},
		time.Time{}, tick.Add(time.Minute), 0))

	n, err := s.ClearSession(ctx, "s9")
	require.NoError(t, err)
	assert.Positive(t, n)
	fs, err := s.Firings(ctx, "brief", "morning", 0)
	require.NoError(t, err)
	require.Len(t, fs, 2, "the firings stay")
	assert.Equal(t, "s1", fs[0].Session, "another session's, newest first")
	assert.Equal(t, domain.ScheduleFired, fs[1].Outcome, "the outcome stays")
	assert.Equal(t, tick, fs[1].Tick)
	assert.Empty(t, fs[1].Session, "the purged session's link goes")
	assert.Empty(t, fs[1].Error, "and the text that named it")
	assert.True(t, fs[1].Opened, "what the firing did stays")
	fs, err = s.Firings(ctx, "brief", "evening", 0)
	require.NoError(t, err)
	require.Len(t, fs, 1)
	assert.Empty(t, fs[0].Session)
	assert.Empty(t, fs[0].Error)
	r := one(t, s, "brief", "evening")
	assert.Empty(t, r.LastSession, "the run's last firing too")
	assert.Empty(t, r.LastError)
	assert.Equal(t, domain.ScheduleFailed, r.LastOutcome)
	assert.Equal(t, "s1", one(t, s, "brief", "morning").LastSession, "a run whose last firing is another session's stays")

	n, err = s.ClearSession(ctx, "s9")
	require.NoError(t, err)
	assert.Zero(t, n, "idempotent")
	n, err = s.ClearSession(ctx, "")
	require.NoError(t, err)
	assert.Zero(t, n, "no session names none")
}

// The consistency checker's reads: the distinct sessions the firings and the
// runs name, in session order past a cursor (a cleared session is named by
// none), and how many rows name one session.
func testSessionSweep(t *testing.T, s schedules.Store) {
	ctx := context.Background()
	tick := T0.Add(time.Hour)
	arm(t, s, "brief", "morning", "0 10 * * *", tick)
	for i, sess := range []string{"s2", "s1", "s2"} {
		at := tick.Add(time.Duration(i) * 24 * time.Hour)
		require.True(t, claim(t, s, "brief", "morning", at, "n1", at.Add(time.Minute), at))
		require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "morning", Tick: at, At: at, Outcome: domain.ScheduleFired, Session: sess, Opened: true},
			at.Add(24*time.Hour), time.Time{}, 0))
	}
	arm(t, s, "brief", "evening", "0 18 * * *", tick)
	require.True(t, claim(t, s, "brief", "evening", tick, "n1", tick.Add(time.Minute), tick))
	require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "evening", Tick: tick, At: tick, Outcome: domain.ScheduleFailed}, time.Time{}, tick.Add(time.Minute), 0))

	page := func(source, after string, n int) []string {
		t.Helper()
		got, err := s.SessionsAfter(ctx, source, after, n)
		require.NoError(t, err)
		return got
	}
	assert.Equal(t, []string{"s1", "s2"}, page(schedules.FiringSessions, "", 10), "a session once, the failed firing's none")
	assert.Equal(t, []string{"s2"}, page(schedules.FiringSessions, "s1", 10))
	assert.Equal(t, []string{"s1"}, page(schedules.FiringSessions, "", 1))
	assert.Equal(t, []string{"s2"}, page(schedules.RunSessions, "", 10), "the run's last firing")
	assert.Empty(t, page(schedules.RunSessions, "s2", 10))
	n, err := s.SessionRows(ctx, "s2")
	require.NoError(t, err)
	assert.Equal(t, 3, n, "two firings and the run")
	n, err = s.SessionRows(ctx, "nobody")
	require.NoError(t, err)
	assert.Zero(t, n)

	_, err = s.ClearSession(ctx, "s2")
	require.NoError(t, err)
	assert.Equal(t, []string{"s1"}, page(schedules.FiringSessions, "", 10), "a purge clears the session from the sweep")
	assert.Empty(t, page(schedules.RunSessions, "", 10))
	n, err = s.SessionRows(ctx, "s2")
	require.NoError(t, err)
	assert.Zero(t, n)
}
