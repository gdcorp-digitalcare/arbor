// Package storetest is the schedules module's Store contract: one suite,
// run against the in-memory store and the SQLite and Postgres ones. A
// behavior difference between them is a bug in the contract.
package storetest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/schedules"
)

// T0 is the scenarios' clock.
var T0 = time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)

// Run runs every scenario on a fresh store from open.
func Run(t *testing.T, open func(t *testing.T) schedules.Store) {
	for name, fn := range map[string]func(*testing.T, schedules.Store){
		"Arm":          testArm,
		"Disarm":       testDisarm,
		"Runs":         testRuns,
		"Claim":        testClaim,
		"Record":       testRecord,
		"RecordLost":   testRecordLost,
		"Keep":         testKeep,
		"Advance":      testAdvance,
		"Pause":        testPause,
		"ClearSession": testClearSession,
		"SessionSweep": testSessionSweep,
		"NotFound":     testNotFound,
		"Cancelled":    testCancelled,
		"Concurrent":   testConcurrent,

		"InstantsReadBackToTheMicrosecond": testInstantsReadBackToTheMicrosecond,
		"ClaimAtTheMicrosecond":            testClaimAtTheMicrosecond,
	} {
		t.Run(name, func(t *testing.T) { fn(t, open(t)) })
	}
}

func arm(t *testing.T, s schedules.Store, app, name, spec string, next time.Time) schedules.Run {
	t.Helper()
	r, err := s.Arm(context.Background(), app, name, spec, next, T0)
	require.NoError(t, err)
	return r
}

func one(t *testing.T, s schedules.Store, app, name string) schedules.Run {
	t.Helper()
	rs, err := s.Runs(context.Background(), app)
	require.NoError(t, err)
	for _, r := range rs {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no run %s/%s", app, name)
	return schedules.Run{}
}

func claim(t *testing.T, s schedules.Store, app, name string, tick time.Time, node string, until, now time.Time) bool {
	t.Helper()
	ok, err := s.Claim(context.Background(), app, name, tick, node, until, now)
	require.NoError(t, err)
	return ok
}

func testArm(t *testing.T, s schedules.Store) {
	ctx := context.Background()
	next := T0.Add(time.Hour)
	got := arm(t, s, "brief", "morning", "0 10 * * *", next)
	want := schedules.Run{App: "brief", Name: "morning", Spec: "0 10 * * *", NextAt: next, CreatedAt: T0, UpdatedAt: T0}
	assert.Equal(t, want, got)
	assert.Equal(t, want, one(t, s, "brief", "morning"), "every field round-trips")

	// the same spec keeps the run as it is, its tick included
	again, err := s.Arm(ctx, "brief", "morning", "0 10 * * *", T0.Add(5*time.Hour), T0.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, want, again)

	// a failed tick, then a spec that changes: the run moves, its attempts cleared
	require.True(t, claim(t, s, "brief", "morning", next, "n1", next.Add(time.Minute), next))
	require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "morning", Tick: next, At: next, Outcome: domain.ScheduleFailed, Error: "busy"},
		time.Time{}, next.Add(time.Minute), 0))
	moved, err := s.Arm(ctx, "brief", "morning", "every 30m", T0.Add(2*time.Hour), T0.Add(2*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, "every 30m", moved.Spec)
	assert.Equal(t, T0.Add(2*time.Hour), moved.NextAt)
	assert.Zero(t, moved.Attempts)
	assert.True(t, moved.RetryAt.IsZero())
	assert.Equal(t, domain.ScheduleFailed, moved.LastOutcome, "the last firing stays")
	assert.Equal(t, T0, moved.CreatedAt)
	assert.Equal(t, T0.Add(2*time.Minute), moved.UpdatedAt)
}

func testDisarm(t *testing.T, s schedules.Store) {
	ctx := context.Background()
	none, err := s.Arm(ctx, "brief", "ghost", "", time.Time{}, T0)
	require.NoError(t, err)
	assert.Equal(t, schedules.Run{}, none, "disarming a run the store does not have")
	rs, err := s.Runs(ctx, "brief")
	require.NoError(t, err)
	assert.Empty(t, rs, "and it stays absent")

	arm(t, s, "brief", "morning", "0 10 * * *", T0.Add(time.Hour))
	off, err := s.Arm(ctx, "brief", "morning", "", time.Time{}, T0.Add(time.Minute))
	require.NoError(t, err)
	assert.Empty(t, off.Spec)
	assert.True(t, off.NextAt.IsZero())
	assert.Equal(t, off, one(t, s, "brief", "morning"))

	// armed again with the spec it had: a fresh tick, not the old one
	back, err := s.Arm(ctx, "brief", "morning", "0 10 * * *", T0.Add(25*time.Hour), T0.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, T0.Add(25*time.Hour), back.NextAt)
}

func testRuns(t *testing.T, s schedules.Store) {
	ctx := context.Background()
	arm(t, s, "zeta", "a", "every 5m", T0)
	arm(t, s, "brief", "night", "every 5m", T0)
	arm(t, s, "brief", "morning", "every 5m", T0)
	all, err := s.Runs(ctx, "")
	require.NoError(t, err)
	var keys []string
	for _, r := range all {
		keys = append(keys, r.App+"/"+r.Name)
	}
	assert.Equal(t, []string{"brief/morning", "brief/night", "zeta/a"}, keys, "by (app, name)")
	brief, err := s.Runs(ctx, "brief")
	require.NoError(t, err)
	assert.Len(t, brief, 2)
	none, err := s.Runs(ctx, "nope")
	require.NoError(t, err)
	assert.Empty(t, none)
}

func testClaim(t *testing.T, s schedules.Store) {
	tick := T0.Add(time.Hour)
	arm(t, s, "brief", "morning", "0 10 * * *", tick)
	lease := tick.Add(30 * time.Second)
	assert.True(t, claim(t, s, "brief", "morning", tick, "n1", lease, tick), "a due tick nobody holds")
	r := one(t, s, "brief", "morning")
	assert.Equal(t, "n1", r.Owner)
	assert.Equal(t, lease, r.LeaseUntil)
	assert.True(t, claim(t, s, "brief", "morning", tick, "n1", lease.Add(time.Second), tick.Add(time.Second)), "its owner renews it")
	assert.False(t, claim(t, s, "brief", "morning", tick, "n2", lease, tick.Add(10*time.Second)), "another node, while the lease runs")
	assert.Equal(t, "n1", one(t, s, "brief", "morning").Owner)
	assert.True(t, claim(t, s, "brief", "morning", tick, "n2", lease.Add(time.Minute), lease.Add(2*time.Second)), "another node, once it ran out")
	assert.Equal(t, "n2", one(t, s, "brief", "morning").Owner)
	assert.False(t, claim(t, s, "brief", "morning", tick.Add(-time.Hour), "n2", lease, tick), "a tick the run is no longer at")
}

func testRecord(t *testing.T, s schedules.Store) {
	ctx := context.Background()
	tick := T0.Add(time.Hour)
	arm(t, s, "brief", "morning", "0 10 * * *", tick)

	// a failure keeps the tick: attempts up, the retry set, the lease let go
	require.True(t, claim(t, s, "brief", "morning", tick, "n1", tick.Add(time.Minute), tick))
	at := tick.Add(time.Second)
	retry := tick.Add(5 * time.Second)
	require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "morning", Tick: tick, At: at, Outcome: domain.ScheduleFailed, Error: "unavailable"},
		time.Time{}, retry, 0))
	r := one(t, s, "brief", "morning")
	assert.Equal(t, tick, r.NextAt)
	assert.Equal(t, 1, r.Attempts)
	assert.Equal(t, retry, r.RetryAt)
	assert.Equal(t, retry, r.DueAt())
	assert.Empty(t, r.Owner)
	assert.True(t, r.LeaseUntil.IsZero())
	assert.Equal(t, tick, r.LastTick)
	assert.Equal(t, at, r.LastAt)
	assert.Equal(t, domain.ScheduleFailed, r.LastOutcome)
	assert.Equal(t, "unavailable", r.LastError)

	// the retry fires: the run moves to the next tick, its attempts cleared
	require.True(t, claim(t, s, "brief", "morning", tick, "n2", retry.Add(time.Minute), retry))
	next := tick.Add(24 * time.Hour)
	require.NoError(t, s.Record(ctx, "n2", schedules.Firing{App: "brief", Name: "morning", Tick: tick, At: retry, Outcome: domain.ScheduleFired, Session: "s1", Opened: true},
		next, time.Time{}, 0))
	r = one(t, s, "brief", "morning")
	assert.Equal(t, next, r.NextAt)
	assert.Zero(t, r.Attempts)
	assert.True(t, r.RetryAt.IsZero())
	assert.Equal(t, domain.ScheduleFired, r.LastOutcome)
	assert.Equal(t, "s1", r.LastSession)
	assert.Empty(t, r.LastError)
	assert.Empty(t, r.Owner)
	assert.Equal(t, retry, r.UpdatedAt)

	fs, err := s.Firings(ctx, "brief", "morning", 0)
	require.NoError(t, err)
	require.Len(t, fs, 2)
	assert.Equal(t, schedules.Firing{App: "brief", Name: "morning", Tick: tick, At: retry, Outcome: domain.ScheduleFired, Session: "s1", Opened: true}, fs[0], "newest first")
	assert.Equal(t, schedules.Firing{App: "brief", Name: "morning", Tick: tick, At: at, Outcome: domain.ScheduleFailed, Error: "unavailable"}, fs[1])
	last, err := s.Firings(ctx, "brief", "morning", 1)
	require.NoError(t, err)
	assert.Len(t, last, 1)
	none, err := s.Firings(ctx, "brief", "other", 0)
	require.NoError(t, err)
	assert.Empty(t, none)
}

// A node that lost its tick (its lease ran out, another fired it) logs
// what it did and changes the run nothing.
func testRecordLost(t *testing.T, s schedules.Store) {
	ctx := context.Background()
	tick := T0.Add(time.Hour)
	arm(t, s, "brief", "morning", "0 10 * * *", tick)
	require.True(t, claim(t, s, "brief", "morning", tick, "n1", tick.Add(time.Second), tick))
	require.True(t, claim(t, s, "brief", "morning", tick, "n2", tick.Add(time.Minute), tick.Add(2*time.Second)))
	require.NoError(t, s.Record(ctx, "n2", schedules.Firing{App: "brief", Name: "morning", Tick: tick, At: tick.Add(3 * time.Second), Outcome: domain.ScheduleFired, Session: "s2"},
		tick.Add(24*time.Hour), time.Time{}, 0))
	require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "morning", Tick: tick, At: tick.Add(4 * time.Second), Outcome: domain.ScheduleFired, Session: "s1"},
		tick.Add(48*time.Hour), time.Time{}, 0))
	r := one(t, s, "brief", "morning")
	assert.Equal(t, tick.Add(24*time.Hour), r.NextAt, "n2's record stands")
	assert.Equal(t, "s2", r.LastSession)
	fs, err := s.Firings(ctx, "brief", "morning", 0)
	require.NoError(t, err)
	assert.Len(t, fs, 2, "both firings are logged: both were made")
}

func testKeep(t *testing.T, s schedules.Store) {
	ctx := context.Background()
	tick := T0
	arm(t, s, "brief", "tick", "every 1m", tick)
	arm(t, s, "brief", "other", "every 1m", tick)
	for i := 0; i < 5; i++ {
		require.True(t, claim(t, s, "brief", "tick", tick, "n1", tick.Add(time.Minute), tick))
		next := tick.Add(time.Minute)
		require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "tick", Tick: tick, At: tick, Outcome: domain.ScheduleSkipped, Session: "s"}, next, time.Time{}, 3))
		tick = next
	}
	require.True(t, claim(t, s, "brief", "other", T0, "n1", T0.Add(time.Minute), T0))
	require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "other", Tick: T0, At: T0, Outcome: domain.ScheduleFired}, T0.Add(time.Minute), time.Time{}, 3))
	fs, err := s.Firings(ctx, "brief", "tick", 0)
	require.NoError(t, err)
	require.Len(t, fs, 3, "the newest three")
	assert.Equal(t, T0.Add(4*time.Minute), fs[0].Tick)
	assert.Equal(t, T0.Add(2*time.Minute), fs[2].Tick)
	other, err := s.Firings(ctx, "brief", "other", 0)
	require.NoError(t, err)
	assert.Len(t, other, 1, "another schedule's log is its own")
}

func testAdvance(t *testing.T, s schedules.Store) {
	ctx := context.Background()
	tick := T0.Add(time.Hour)
	arm(t, s, "brief", "morning", "0 10 * * *", tick)
	require.True(t, claim(t, s, "brief", "morning", tick, "n1", tick.Add(time.Minute), tick))
	require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "morning", Tick: tick, At: tick, Outcome: domain.ScheduleFailed, Error: "x"}, time.Time{}, tick.Add(time.Second), 0))
	next := tick.Add(24 * time.Hour)
	require.NoError(t, s.Advance(ctx, "brief", "morning", tick, next, tick.Add(time.Minute)))
	r := one(t, s, "brief", "morning")
	assert.Equal(t, next, r.NextAt)
	assert.Zero(t, r.Attempts)
	assert.True(t, r.RetryAt.IsZero())
	assert.Equal(t, tick.Add(time.Minute), r.UpdatedAt)
	assert.Equal(t, domain.ScheduleFailed, r.LastOutcome, "no firing: the last one stays")

	require.NoError(t, s.Advance(ctx, "brief", "morning", tick, next.Add(time.Hour), tick.Add(2*time.Minute)))
	assert.Equal(t, next, one(t, s, "brief", "morning").NextAt, "a run at another tick is unchanged")
	fs, err := s.Firings(ctx, "brief", "morning", 0)
	require.NoError(t, err)
	assert.Len(t, fs, 1, "an advance logs nothing")
}

func testNotFound(t *testing.T, s schedules.Store) {
	ctx := context.Background()
	_, err := s.Claim(ctx, "brief", "nope", T0, "n1", T0, T0)
	assert.True(t, domain.HasCode(err, schedules.CodeRunNotFound), "claim: %v", err)
	err = s.Advance(ctx, "brief", "nope", T0, T0, T0)
	assert.True(t, domain.HasCode(err, schedules.CodeRunNotFound), "advance: %v", err)
}

func testCancelled(t *testing.T, s schedules.Store) {
	arm(t, s, "brief", "morning", "every 5m", T0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	unavailable := func(err error) bool { return domain.HasCode(err, "unavailable") }
	_, err := s.Arm(ctx, "brief", "x", "every 5m", T0, T0)
	assert.True(t, unavailable(err), "arm: %v", err)
	_, err = s.Runs(ctx, "")
	assert.True(t, unavailable(err), "runs: %v", err)
	_, err = s.Claim(ctx, "brief", "morning", T0, "n1", T0, T0)
	assert.True(t, unavailable(err), "claim: %v", err)
	assert.True(t, unavailable(s.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "morning", Tick: T0, At: T0, Outcome: domain.ScheduleFired}, T0, time.Time{}, 0)), "record")
	assert.True(t, unavailable(s.Advance(ctx, "brief", "morning", T0, T0, T0)), "advance")
	_, err = s.Firings(ctx, "brief", "morning", 0)
	assert.True(t, unavailable(err), "firings: %v", err)
	_, err = s.Pause(ctx, "brief", "morning", schedules.PausedPartitionErased, T0)
	assert.True(t, unavailable(err), "pause: %v", err)
	_, err = s.Resume(ctx, "brief", "morning", T0)
	assert.True(t, unavailable(err), "resume: %v", err)
}

// Eight nodes claiming one tick at once: exactly one holds it.
func testConcurrent(t *testing.T, s schedules.Store) {
	tick := T0.Add(time.Hour)
	arm(t, s, "brief", "morning", "0 10 * * *", tick)
	var wg sync.WaitGroup
	won := make([]bool, 8)
	errs := make([]error, 8)
	for i := range won {
		wg.Add(1)
		go func() {
			defer wg.Done()
			won[i], errs[i] = s.Claim(context.Background(), "brief", "morning", tick, string(rune('a'+i)), tick.Add(time.Minute), tick)
		}()
	}
	wg.Wait()
	n := 0
	for i := range won {
		require.NoError(t, errs[i])
		if won[i] {
			n++
		}
	}
	assert.Equal(t, 1, n, "one node fires a tick")
}

// RunDown runs the scenario of a store that cannot be reached, on every
// store: open gives a fresh store and what takes it down (the memory
// store's Unavailable, a closed database, a closed pool). A store that is
// down answers every call unavailable and retryable, never internal: the
// caller may try again, and the edge answers 503, not 500.
func RunDown(t *testing.T, open func(t *testing.T) (s schedules.Store, down func())) {
	t.Run("DownIsUnavailable", func(t *testing.T) {
		s, down := open(t)
		ctx := context.Background()
		arm(t, s, "brief", "morning", "every 5m", T0)
		down()
		unavailable := func(op string, err error) {
			t.Helper()
			assert.True(t, domain.HasCode(err, "unavailable"), "%s: %v", op, err)
			assert.True(t, domain.IsRetryable(err), "%s is retryable: %v", op, err)
		}
		_, err := s.Arm(ctx, "brief", "other", "every 5m", T0, T0)
		unavailable("Arm", err)
		_, err = s.Runs(ctx, "")
		unavailable("Runs", err)
		_, err = s.Claim(ctx, "brief", "morning", T0, "n1", T0, T0)
		unavailable("Claim", err)
		unavailable("Record", s.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "morning", Tick: T0, At: T0, Outcome: domain.ScheduleFired}, T0, time.Time{}, 0))
		unavailable("Advance", s.Advance(ctx, "brief", "morning", T0, T0, T0))
		_, err = s.Firings(ctx, "brief", "morning", 0)
		unavailable("Firings", err)
		_, err = s.SessionsAfter(ctx, schedules.FiringSessions, "", 10)
		unavailable("SessionsAfter", err)
		_, err = s.SessionRows(ctx, "s1")
		unavailable("SessionRows", err)
	})
}

// An instant with a sub-microsecond part is read back to the microsecond,
// the finest time Postgres keeps, by every store, and the claim, a
// compare-and-set on the run's tick, lands on that tick given as it was
// written or as it was read. The part is below half a microsecond, so
// cutting and rounding agree.
func testInstantsReadBackToTheMicrosecond(t *testing.T, s schedules.Store) {
	tick := T0.Add(time.Hour + 1234*time.Microsecond + 400*time.Nanosecond)
	cut := T0.Add(time.Hour + 1234*time.Microsecond)
	arm(t, s, "brief", "morning", "every 5m", tick)
	r := one(t, s, "brief", "morning")
	assert.Equal(t, cut, r.NextAt, "next_at")

	lease := tick.Add(30*time.Second + 300*time.Nanosecond)
	assert.True(t, claim(t, s, "brief", "morning", tick, "n1", lease, tick), "the tick as written")
	r = one(t, s, "brief", "morning")
	assert.Equal(t, cut.Add(30*time.Second), r.LeaseUntil, "lease_until")
	assert.True(t, claim(t, s, "brief", "morning", r.NextAt, "n1", lease, tick), "the tick as read")

	at := tick.Add(time.Second)
	require.NoError(t, s.Record(context.Background(), "n1", schedules.Firing{App: "brief", Name: "morning", Tick: tick, At: at, Outcome: domain.ScheduleFailed, Error: "busy"},
		time.Time{}, tick.Add(5*time.Second), 0))
	r = one(t, s, "brief", "morning")
	assert.Equal(t, cut.Add(5*time.Second), r.RetryAt, "retry_at")
	assert.Equal(t, cut, r.LastTick, "last_tick")
	assert.Equal(t, cut.Add(time.Second), r.LastAt, "last_at")
	fs, err := s.Firings(context.Background(), "brief", "morning", 0)
	require.NoError(t, err)
	require.Len(t, fs, 1)
	assert.Equal(t, cut, fs[0].Tick, "firing tick")
	assert.Equal(t, cut.Add(time.Second), fs[0].At, "firing at")
}

// testClaimAtTheMicrosecond: a run whose next tick has a sub-microsecond part
// is kept at the microsecond, and the claim, a compare-and-set on that tick,
// lands on the tick given as it was written (the scheduler's own, with its
// nanoseconds) and as it was read back (what the Postgres column holds), a
// moment past it as well, and never on another tick.
func testClaimAtTheMicrosecond(t *testing.T, s schedules.Store) {
	tick := T0.Add(time.Hour + 1234*time.Microsecond + 400*time.Nanosecond)
	lease := tick.Add(time.Minute)

	arm(t, s, "brief", "written", "every 5m", tick)
	assert.False(t, claim(t, s, "brief", "written", tick.Add(time.Microsecond), "n1", lease, tick), "another tick")
	assert.True(t, claim(t, s, "brief", "written", tick, "n1", lease, tick), "the tick as written")

	arm(t, s, "brief", "read", "every 5m", tick)
	read := one(t, s, "brief", "read").NextAt
	assert.True(t, claim(t, s, "brief", "read", read, "n1", lease, tick), "the tick as read back")

	arm(t, s, "brief", "past", "every 5m", tick)
	assert.True(t, claim(t, s, "brief", "past", tick.Add(300*time.Nanosecond), "n1", lease, tick), "the tick with another sub-microsecond part")
}
