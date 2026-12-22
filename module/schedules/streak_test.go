package schedules_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/schedules"
)

// A failing streak is counted back through a schedule's log, newest
// first: the failed firings in a row, the first of them and the newest
// with its error; a firing that went through ends it.
func TestFailingStreak(t *testing.T) {
	fs := []schedules.Firing{
		{Outcome: domain.ScheduleFailed, At: t0.Add(3 * time.Hour), Error: "503"},
		{Outcome: domain.ScheduleFailed, At: t0.Add(2 * time.Hour), Error: "502"},
		{Outcome: domain.ScheduleFired, At: t0.Add(time.Hour)},
		{Outcome: domain.ScheduleFailed, At: t0},
	}
	n, since, last, lastErr := schedules.FailingStreak(fs)
	assert.Equal(t, 2, n)
	assert.Equal(t, t0.Add(2*time.Hour), since)
	assert.Equal(t, t0.Add(3*time.Hour), last)
	assert.Equal(t, "503", lastErr)
	n, _, _, _ = schedules.FailingStreak(fs[2:])
	assert.Zero(t, n, "the newest went through: no streak")
}

// Failing lists every app's schedules whose newest firing failed, with
// their streaks, from the store's runs and logs.
func TestModuleFailing(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, name := range []string{"digest", "sweep"} {
		_, err := f.store.Arm(ctx, "brief", name, "every 1h", t0, t0)
		require.NoError(t, err)
	}
	fail := func(name string, at time.Time, outcome, msg string) {
		ok, err := f.store.Claim(ctx, "brief", name, t0, "n1", at.Add(time.Minute), at)
		require.NoError(t, err)
		require.True(t, ok)
		next, retry := time.Time{}, at.Add(time.Minute)
		if outcome != domain.ScheduleFailed {
			next, retry = t0.Add(time.Hour), time.Time{}
		}
		require.NoError(t, f.store.Record(ctx, "n1", schedules.Firing{App: "brief", Name: name, Tick: t0, At: at, Outcome: outcome, Error: msg}, next, retry, 10))
	}
	fail("digest", t0, domain.ScheduleFailed, "boom")
	fail("digest", t0.Add(time.Minute), domain.ScheduleFailed, "boom again")
	fail("sweep", t0, domain.ScheduleFired, "")
	got, err := f.m.Failing(ctx)
	require.NoError(t, err)
	assert.Equal(t, []schedules.Streak{{App: "brief", Name: "digest", Count: 2, Since: t0, LastAt: t0.Add(time.Minute), LastError: "boom again", Attempts: 2}}, got)
}
