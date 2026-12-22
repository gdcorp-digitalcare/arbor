package storetest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/match"
)

// SampleMonitor is a monitor with every field set.
func SampleMonitor(app, id string, at time.Time) quality.Monitor {
	return quality.Monitor{App: app, ID: id, Name: "refunds on the web", Note: "the refund flow, live", On: true,
		Filter:    quality.MonitorFilter{Ingress: "web", Revision: 3, Partition: "acme", Labels: map[string]string{"tier": "gold"}},
		Sample:    quality.Sample{Rate: 0.25, Ceiling: 40},
		Evals:     []string{"asks-first", "calm"},
		Trigger:   quality.Trigger{Kind: quality.TriggerAfter, Duration: domain.Duration(24 * time.Hour)},
		CreatedAt: at, CreatedBy: "ops", UpdatedAt: at.Add(time.Minute)}
}

// SampleFollow is a follow with every field set but its lease.
func SampleFollow(app, session string, at time.Time) quality.Follow {
	return quality.Follow{Session: session, App: app, Revision: 3, Partition: "acme", Ingress: "web", Labels: map[string]string{"tier": "gold"},
		Monitors: []string{"m1", "m2"}, Position: 0, LastAt: at, CreatedAt: at, UpdatedAt: at}
}

// SampleMatch is a match with every field set.
func SampleMatch(app, monitor, eval, session string, from int64, matched time.Time) quality.Match {
	due := matched.Add(24 * time.Hour)
	return quality.Match{App: app, Monitor: monitor, Eval: eval, Version: 2, Session: session, Revision: 3, Ingress: "web",
		Slice: match.Slice{From: from, To: from + 4, Fork: from - 1, Actors: []string{"c"}}, MatchedAt: matched,
		Trigger: quality.Trigger{Kind: quality.TriggerAfter, Duration: domain.Duration(24 * time.Hour)},
		Status:  quality.MatchDue, DueAt: &due, Reason: "after 24h since the match at " + matched.UTC().Format(time.RFC3339)}
}

// A monitor is the app's, written whole, listed by id.
func testMonitorRoundTrip(t *testing.T, s quality.Store) {
	ctx := context.Background()
	m := SampleMonitor("shop", "refunds", T0)
	require.NoError(t, s.PutMonitor(ctx, m))
	require.NoError(t, s.PutMonitor(ctx, SampleMonitor("shop", "calm", T0)))
	require.NoError(t, s.PutMonitor(ctx, SampleMonitor("desk", "refunds", T0)))
	got, err := s.GetMonitor(ctx, "shop", "refunds")
	require.NoError(t, err)
	assert.Equal(t, m.UTC(), got)

	m.On, m.Evals, m.Sample.Ceiling = false, []string{"calm"}, 0
	require.NoError(t, s.PutMonitor(ctx, m), "a put replaces it whole")
	got, err = s.GetMonitor(ctx, "shop", "refunds")
	require.NoError(t, err)
	assert.Equal(t, m.UTC(), got)

	ms, err := s.ListMonitors(ctx, "shop")
	require.NoError(t, err)
	require.Len(t, ms, 2)
	assert.Equal(t, []string{"calm", "refunds"}, []string{ms[0].ID, ms[1].ID}, "by id, the app's only")

	_, err = s.GetMonitor(ctx, "bank", "refunds")
	assert.True(t, domain.HasCode(err, quality.CodeMonitorNotFound), "%v", err)
	require.NoError(t, s.DeleteMonitor(ctx, "shop", "refunds"))
	_, err = s.GetMonitor(ctx, "shop", "refunds")
	assert.True(t, domain.HasCode(err, quality.CodeMonitorNotFound), "%v", err)
	assert.True(t, domain.HasCode(s.DeleteMonitor(ctx, "shop", "refunds"), quality.CodeMonitorNotFound))
	_, err = s.GetMonitor(ctx, "desk", "refunds")
	require.NoError(t, err, "another app's of the same id stays")
}

// A follow is opened once; a node leases it to read it, another node takes
// it only once the lease ran out; the reader writes only what it moves; a
// close is marked whoever holds it; a done follow is leased no more.
func testFollowLease(t *testing.T, s quality.Store) {
	ctx := context.Background()
	f := SampleFollow("shop", "s1", T0)
	require.NoError(t, s.OpenFollow(ctx, f))
	again := f
	again.Monitors = []string{"other"}
	require.NoError(t, s.OpenFollow(ctx, again), "an open told again")
	got, err := s.GetFollow(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, f.UTC(), got, "kept as it was")
	require.NoError(t, s.OpenFollow(ctx, SampleFollow("shop", "s2", T0.Add(time.Second))))

	held, err := s.ClaimFollows(ctx, "n1", T0, T0.Add(time.Minute), 0)
	require.NoError(t, err)
	require.Len(t, held, 2)
	assert.Equal(t, []string{"s1", "s2"}, []string{held[0].Session, held[1].Session}, "oldest first")
	assert.Equal(t, "n1", held[0].Owner)
	assert.True(t, held[0].LeaseUntil.Equal(T0.Add(time.Minute)))

	other, err := s.ClaimFollows(ctx, "n2", T0.Add(30*time.Second), T0.Add(2*time.Minute), 0)
	require.NoError(t, err)
	assert.Empty(t, other, "n1's lease runs")
	mine, err := s.ClaimFollows(ctx, "n1", T0.Add(30*time.Second), T0.Add(2*time.Minute), 1)
	require.NoError(t, err)
	require.Len(t, mine, 1, "the holder renews, at most limit")

	f.Position, f.LastAt, f.Labels, f.UpdatedAt = 9, T0.Add(9*time.Minute), map[string]string{"tier": "gold", "topic": "refund"}, T0.Add(time.Minute)
	assert.True(t, domain.HasCode(s.SaveFollow(ctx, "n2", f), quality.CodeLeaseLost), "only the holder writes")
	found, err := s.CloseFollow(ctx, "s1", T0.Add(time.Minute))
	require.NoError(t, err)
	assert.True(t, found)
	f.Closed = false
	require.NoError(t, s.SaveFollow(ctx, "n1", f))
	got, err = s.GetFollow(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, int64(9), got.Position)
	assert.Equal(t, map[string]string{"tier": "gold", "topic": "refund"}, got.Labels)
	assert.True(t, got.LastAt.Equal(T0.Add(9*time.Minute)))
	assert.True(t, got.Closed, "the close told meanwhile stays")
	assert.Equal(t, []string{"m1", "m2"}, got.Monitors, "the reader moves nothing else")

	later, err := s.ClaimFollows(ctx, "n2", T0.Add(3*time.Minute), T0.Add(4*time.Minute), 0)
	require.NoError(t, err)
	assert.Len(t, later, 2, "once the lease ran out, another node takes them")
	got.Done = true
	assert.True(t, domain.HasCode(s.SaveFollow(ctx, "n1", got), quality.CodeLeaseLost), "n1 lost it")
	require.NoError(t, s.SaveFollow(ctx, "n2", got))
	left, err := s.ClaimFollows(ctx, "n2", T0.Add(3*time.Minute), T0.Add(4*time.Minute), 0)
	require.NoError(t, err)
	require.Len(t, left, 1, "a done follow is leased no more")
	assert.Equal(t, "s2", left[0].Session)

	found, err = s.CloseFollow(ctx, "none", T0)
	require.NoError(t, err)
	assert.False(t, found)
	require.NoError(t, s.DeleteFollow(ctx, "s1"))
	require.NoError(t, s.DeleteFollow(ctx, "s1"), "a delete of none is nothing")
	_, err = s.GetFollow(ctx, "s1")
	assert.True(t, domain.HasCode(err, quality.CodeFollowNotFound), "%v", err)
	assert.True(t, domain.HasCode(s.SaveFollow(ctx, "n2", got), quality.CodeFollowNotFound))
}

// A match is written once by its key; an update writes it whole; a
// listing is newest first, filtered, the app's.
func testMatchRecords(t *testing.T, s quality.Store) {
	ctx := context.Background()
	a := SampleMatch("shop", "m1", "asks-first", "s1", 5, T0)
	ok, err := s.AddMatch(ctx, a)
	require.NoError(t, err)
	assert.True(t, ok)
	dup := a
	dup.Status = quality.MatchGraded
	ok, err = s.AddMatch(ctx, dup)
	require.NoError(t, err)
	assert.False(t, ok, "its key is written once")
	for _, x := range []quality.Match{
		SampleMatch("shop", "m1", "asks-first", "s1", 12, T0.Add(time.Minute)),
		SampleMatch("shop", "m1", "calm", "s2", 5, T0.Add(2*time.Minute)),
		SampleMatch("shop", "m2", "asks-first", "s1", 5, T0.Add(time.Minute)),
		SampleMatch("desk", "m1", "asks-first", "s1", 5, T0),
	} {
		ok, err := s.AddMatch(ctx, x)
		require.NoError(t, err)
		require.True(t, ok)
	}
	all, err := s.ListMatches(ctx, "shop", quality.MatchFilter{})
	require.NoError(t, err)
	require.Len(t, all, 4)
	assert.Equal(t, a.UTC(), all[3], "as written; the oldest last")
	assert.Equal(t, "s2", all[0].Session, "newest first")
	assert.Equal(t, "m2", all[1].Monitor, "then by key, descending")

	v, now := 0.5, T0.Add(time.Hour)
	a.Status, a.Value, a.CostMicros, a.DecidedAt, a.DueAt, a.Attempts, a.Error = quality.MatchGraded, &v, 30, &now, nil, 1, "once"
	require.NoError(t, s.UpdateMatch(ctx, a))
	got, err := s.ListMatches(ctx, "shop", quality.MatchFilter{Monitor: "m1", Session: "s1", Eval: "asks-first", Status: quality.MatchGraded})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, a.UTC(), got[0])

	got, err = s.ListMatches(ctx, "shop", quality.MatchFilter{Since: T0.Add(time.Minute), Until: T0.Add(2 * time.Minute)})
	require.NoError(t, err)
	assert.Len(t, got, 2, "since inclusive, until exclusive")
	got, err = s.ListMatches(ctx, "shop", quality.MatchFilter{Limit: 1})
	require.NoError(t, err)
	assert.Len(t, got, 1)
	assert.True(t, domain.HasCode(s.UpdateMatch(ctx, SampleMatch("bank", "m1", "x", "s9", 1, T0)), quality.CodeMatchNotFound))
}

// The due matches whose time has come are leased to one node, soonest
// first; one at close (no due time), one due later, one decided and one
// another node holds are not; a lease that ran out is taken.
func testClaimDue(t *testing.T, s quality.Store) {
	ctx := context.Background()
	at := func(m quality.Match, due *time.Time) quality.Match { m.DueAt = due; return m }
	tp := func(d time.Duration) *time.Time { t := T0.Add(d); return &t }
	decided := SampleMatch("shop", "m1", "e", "s4", 1, T0)
	decided.Status, decided.DueAt = quality.MatchGraded, tp(0)
	for _, x := range []quality.Match{
		at(SampleMatch("shop", "m1", "e", "s1", 1, T0), tp(2*time.Minute)),
		at(SampleMatch("desk", "m1", "e", "s2", 1, T0), tp(time.Minute)),
		at(SampleMatch("shop", "m1", "e", "s3", 1, T0), nil),
		at(SampleMatch("shop", "m1", "e", "s5", 1, T0), tp(time.Hour)),
		decided,
	} {
		_, err := s.AddMatch(ctx, x)
		require.NoError(t, err)
	}
	now := T0.Add(10 * time.Minute)
	got, err := s.ClaimDue(ctx, "n1", now, now.Add(time.Minute), 0)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, []string{"s2", "s1"}, []string{got[0].Session, got[1].Session}, "soonest due first, every app's")
	assert.Equal(t, "n1", got[0].Owner)
	assert.True(t, got[0].LeaseUntil.Equal(now.Add(time.Minute)))

	other, err := s.ClaimDue(ctx, "n2", now.Add(30*time.Second), now.Add(time.Hour), 0)
	require.NoError(t, err)
	assert.Empty(t, other, "n1's lease runs")
	one, err := s.ClaimDue(ctx, "n1", now, now.Add(time.Minute), 1)
	require.NoError(t, err)
	assert.Len(t, one, 1, "the holder again, at most limit")
	taken, err := s.ClaimDue(ctx, "n2", now.Add(2*time.Minute), now.Add(time.Hour), 0)
	require.NoError(t, err)
	assert.Len(t, taken, 2, "once it ran out, another node")
	assert.Equal(t, "n2", taken[0].Owner)
}

// Counters add up by the hour; a listing is by monitor, then hour.
func testCounts(t *testing.T, s quality.Store) {
	ctx := context.Background()
	h := T0.Truncate(time.Hour)
	require.NoError(t, s.AddCounts(ctx, "shop", "m1", T0, quality.Counts{Matched: 2, Due: 1}))
	require.NoError(t, s.AddCounts(ctx, "shop", "m1", T0.Add(10*time.Minute), quality.Counts{Matched: 1, SampledOut: 1}))
	require.NoError(t, s.AddCounts(ctx, "shop", "m1", T0.Add(time.Hour), quality.Counts{Clipped: 1, SampledOut: 2}))
	require.NoError(t, s.AddCounts(ctx, "shop", "m0", T0.Add(time.Hour), quality.Counts{Matched: 5}))
	require.NoError(t, s.AddCounts(ctx, "desk", "m1", T0, quality.Counts{Matched: 9}))

	got, err := s.ListCounts(ctx, "shop", "m1", h, h.Add(24*time.Hour))
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, quality.HourCounts{App: "shop", Monitor: "m1", Hour: h, Counts: quality.Counts{Matched: 3, SampledOut: 1, Due: 1}}, got[0])
	assert.Equal(t, quality.HourCounts{App: "shop", Monitor: "m1", Hour: h.Add(time.Hour), Counts: quality.Counts{Clipped: 1, SampledOut: 2}}, got[1])

	all, err := s.ListCounts(ctx, "shop", "", time.Time{}, time.Time{})
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, []string{"m0", "m1", "m1"}, []string{all[0].Monitor, all[1].Monitor, all[2].Monitor}, "by monitor, then hour")
	got, err = s.ListCounts(ctx, "shop", "m1", h.Add(time.Hour), time.Time{})
	require.NoError(t, err)
	assert.Len(t, got, 1, "since inclusive")
	got, err = s.ListCounts(ctx, "shop", "m1", time.Time{}, h.Add(time.Hour))
	require.NoError(t, err)
	assert.Len(t, got, 1, "until exclusive")
}

// The consistency checker's sweep: the sessions that hold a follow, in
// session order, a page past a cursor.
func testFollowSessions(t *testing.T, s quality.Store) {
	ctx := context.Background()
	for _, id := range []string{"s2", "s1", "s3"} {
		require.NoError(t, s.OpenFollow(ctx, SampleFollow("shop", id, T0)))
	}
	page := func(after string, n int) []string {
		t.Helper()
		got, err := s.FollowSessionsAfter(ctx, after, n)
		require.NoError(t, err)
		return got
	}
	assert.Equal(t, []string{"s1", "s2"}, page("", 2))
	assert.Equal(t, []string{"s3"}, page("s2", 2))
	assert.Empty(t, page("s3", 2))
	require.NoError(t, s.DeleteFollow(ctx, "s2"))
	assert.Equal(t, []string{"s1", "s3"}, page("", 10))
}

// The residue check's one read of the grades of a session as a live
// session, whatever the eval: a replay's grade, another session's and
// another app's do not count.
func testHasLiveGrade(t *testing.T, s quality.Store) {
	ctx := context.Background()
	for _, app := range []string{"shop", "desk"} {
		require.NoError(t, s.PutEval(ctx, SampleEval(app, "calm", 1, T0)))
		require.NoError(t, s.PutEval(ctx, SampleEval(app, "kind", 1, T0)))
	}
	has := func(app, session string) bool {
		t.Helper()
		ok, err := s.HasLiveGrade(ctx, app, session)
		require.NoError(t, err)
		return ok
	}
	assert.False(t, has("shop", "s1"))
	replay := SampleGrade("shop", "calm", 1, "s1", 20, T0)
	replay.Run = "r1"
	require.NoError(t, s.PutGrade(ctx, replay))
	require.NoError(t, s.PutGrade(ctx, SampleGrade("desk", "calm", 1, "s1", 10, T0)))
	require.NoError(t, s.PutGrade(ctx, SampleGrade("shop", "calm", 1, "s2", 10, T0)))
	assert.False(t, has("shop", "s1"), "a replay's grade, another app's and another session's are not it")
	require.NoError(t, s.PutGrade(ctx, SampleGrade("shop", "kind", 1, "s1", 10, T0)))
	assert.True(t, has("shop", "s1"), "a live grade of any eval is")
}
