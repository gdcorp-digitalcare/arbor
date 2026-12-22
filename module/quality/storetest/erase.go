package storetest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
)

// partitionCase is a case cut from session at the prefix, its origin's
// app (the case's own) and partition recorded.
func partitionCase(app, id, partition, session, prefix string) quality.Case {
	c := SampleCase(app, id, T0)
	c.Origin = quality.Origin{Prefix: prefix, Session: session, At: 12, App: app, Partition: partition}
	c.Experiment, c.Grades, c.Source = "x1", nil, nil
	return c
}

// A case records its origin's app and partition, and the store finds the
// cases holding content of a partition by the pair, whichever app the case
// lives in (a case cut from an import of another app's archive lives in the
// importing app); never a fresh start's, which names a partition its replays
// open in and holds none of its content; a prefix is never shared across
// partitions (a prefix is one session's file).
func testPartitionCases(t *testing.T, s quality.Store) {
	ctx := context.Background()
	c1 := partitionCase("shop", "c1", "p1", "s1", "d1")
	c2 := partitionCase("shop", "c2", "p1", "s1", "d1")
	c2.Origin.At = 13
	c3 := partitionCase("shop", "c3", "p2", "s2", "d2")
	c4 := partitionCase("desk", "c4", "p1", "s3", "d3")
	// a case of desk cut from an import of shop's p1
	across := partitionCase("desk", "c6", "p1", "s4", "d4")
	across.Origin.App = "shop"
	across.CreatedAt = T0.Add(time.Second)
	fresh := quality.Case{ID: "c5", App: "shop", Name: "fresh", Origin: quality.Origin{Partition: "p1"}, Feed: quality.Feed{Kind: quality.FeedRecorded}, CreatedAt: T0}
	for _, c := range []quality.Case{c1, c2, c3, c4, across, fresh} {
		createCase(t, s, c)
	}
	got, err := s.GetCase(ctx, "shop", "c1")
	require.NoError(t, err)
	assert.Equal(t, "p1", got.Origin.Partition, "the partition round-trips")
	assert.Equal(t, "shop", got.Origin.App, "and the origin's app")

	ids := func(app, partition string) []string {
		cs, err := s.ListCasesOfOrigin(ctx, app, partition)
		require.NoError(t, err)
		out := []string{}
		for _, c := range cs {
			out = append(out, c.App+"/"+c.ID)
		}
		return out
	}
	assert.Equal(t, []string{"shop/c1", "shop/c2", "desk/c6"}, ids("shop", "p1"), "the partition's, in every app, oldest first; a fresh start's is not among them")
	assert.Equal(t, []string{"desk/c4"}, ids("desk", "p1"), "another app's partition of the same name is another partition")
	assert.Equal(t, []string{"shop/c3"}, ids("shop", "p2"))
	assert.Empty(t, ids("shop", "p9"))
	assert.Empty(t, ids("shop", ""), "no partition names no cases")
	assert.Empty(t, ids("", "p1"), "no origin app names no cases")

	holders, err := s.CasesWithPrefix(ctx, "shop", "d1")
	require.NoError(t, err)
	assert.Equal(t, []string{"c1", "c2"}, holders, "p1's prefix is held by p1's cases alone")
	holders, err = s.CasesWithPrefix(ctx, "shop", "d2")
	require.NoError(t, err)
	assert.Equal(t, []string{"c3"}, holders)
}

// probeRun is a probe of session at, its case's origin recorded.
func probeRun(app, id, session, originApp, partition string) quality.Run {
	r := SampleRun(app, id, T0)
	r.Owner, r.Holdout, r.Cases = quality.RunOwner{Kind: quality.OwnerProbe, ID: id}, false, []string{"pc-" + id}
	c := SampleCase(app, "pc-"+id, T0)
	c.Origin = quality.Origin{Session: session, At: 12, App: originApp, Partition: partition}
	r.Probe = &quality.Probe{Case: c}
	return r
}

// A probe run is found by the session it probes and by the partition (and
// app) that session's origin names, in the app that holds it, without
// reading the app's other runs.
func testProbeRuns(t *testing.T, s quality.Store) {
	ctx := context.Background()
	p1 := probeRun("shop", "r1", "s1", "shop", "p1")
	p2 := probeRun("shop", "r2", "s2", "shop", "p2")
	p3 := probeRun("desk", "r3", "s1", "shop", "p1")
	plain := SampleRun("shop", "r4", T0)
	for _, r := range []quality.Run{p1, p2, p3, plain} {
		require.NoError(t, s.CreateRun(ctx, r))
	}
	ids := func(rs []quality.Run, err error) []string {
		require.NoError(t, err)
		out := []string{}
		for _, r := range rs {
			out = append(out, r.App+"/"+r.ID)
		}
		return out
	}
	assert.Equal(t, []string{"shop/r1"}, ids(s.ListProbeRunsOfSession(ctx, "shop", "s1")), "the app's own")
	assert.Equal(t, []string{"desk/r3"}, ids(s.ListProbeRunsOfSession(ctx, "desk", "s1")))
	assert.Empty(t, ids(s.ListProbeRunsOfSession(ctx, "shop", "s9")))
	assert.Empty(t, ids(s.ListProbeRunsOfSession(ctx, "shop", "")), "no session names no runs")
	assert.ElementsMatch(t, []string{"shop/r1", "desk/r3"}, ids(s.ListProbeRunsOfOrigin(ctx, "shop", "p1")), "the origin's partition, in every app")
	assert.Equal(t, []string{"shop/r2"}, ids(s.ListProbeRunsOfOrigin(ctx, "shop", "p2")))
	assert.Empty(t, ids(s.ListProbeRunsOfOrigin(ctx, "shop", "")))
	assert.Empty(t, ids(s.ListProbeRunsOfOrigin(ctx, "", "p1")))

	require.NoError(t, s.DeleteRun(ctx, "shop", "r1"))
	assert.Empty(t, ids(s.ListProbeRunsOfSession(ctx, "shop", "s1")), "a deleted run is not found")
}

// The replays of one case of a run go, every arm; another case's and
// another run's stay.
func testDeleteReplays(t *testing.T, s quality.Store) {
	ctx := context.Background()
	require.NoError(t, s.CreateRun(ctx, SampleRun("shop", "r1", T0)))
	require.NoError(t, s.CreateRun(ctx, SampleRun("shop", "r2", T0)))
	for _, cell := range [][2]string{{"c1", "base"}, {"c1", "c1"}, {"c2", "base"}} {
		require.NoError(t, s.PutReplay(ctx, SampleReplay("r1", cell[0], cell[1], T0)))
	}
	require.NoError(t, s.PutReplay(ctx, SampleReplay("r2", "c1", "base", T0)))

	require.NoError(t, s.DeleteReplays(ctx, "r1", "c1"))
	rs, err := s.ListReplays(ctx, "r1")
	require.NoError(t, err)
	require.Len(t, rs, 1)
	assert.Equal(t, "c2", rs[0].Case)
	rs, err = s.ListReplays(ctx, "r2")
	require.NoError(t, err)
	assert.Len(t, rs, 1, "another run's replay of the same case stays")
	require.NoError(t, s.DeleteReplays(ctx, "r1", "c1"), "idempotent")
	require.NoError(t, s.DeleteReplays(ctx, "r9", "c1"), "no such run: nothing")
}

// A partition's grades, matches and follows go: a grade is found by the
// partition it records or by the replay session it names; another
// partition's and another app's stay; made again it removes nothing.
func testPartitionRows(t *testing.T, s quality.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutEval(ctx, SampleEval("shop", "calm", 1, T0)))
	require.NoError(t, s.PutEval(ctx, SampleEval("desk", "calm", 1, T0)))
	put := func(app, session, partition string, from int64, run string) {
		g := SampleGrade(app, "calm", 1, session, from, T0)
		g.Partition, g.Run = partition, run
		require.NoError(t, s.PutGrade(ctx, g))
	}
	put("shop", "live-p1", "p1", 10, "")
	put("shop", "live-p2", "p2", 10, "")
	put("shop", "replay-1", "", 10, "r1")
	put("shop", "replay-2", "", 10, "r2")
	put("desk", "live-p1", "p1", 10, "")

	for _, x := range []struct{ app, session, partition string }{{"shop", "live-p1", "p1"}, {"shop", "live-p2", "p2"}, {"desk", "live-p1", "p1"}} {
		m := SampleMatch(x.app, "m1", "calm", x.session, 10, T0)
		m.Partition = x.partition
		added, err := s.AddMatch(ctx, m)
		require.NoError(t, err)
		require.True(t, added)
	}
	for _, x := range []struct{ app, session, partition string }{{"shop", "live-p1", "p1"}, {"shop", "live-p2", "p2"}, {"desk", "live-d1", "p1"}} {
		f := SampleFollow(x.app, x.session, T0)
		f.Partition = x.partition
		require.NoError(t, s.OpenFollow(ctx, f))
	}

	listed, err := s.ListGradesOfPartition(ctx, "shop", "p1", []string{"replay-1"})
	require.NoError(t, err)
	sessions := []string{}
	for _, g := range listed {
		sessions = append(sessions, g.Session)
	}
	assert.ElementsMatch(t, []string{"live-p1", "replay-1"}, sessions, "by the partition it records, or the replay session named")
	require.NotEmpty(t, listed, "found")
	require.NotNil(t, listed[0].Judge, "the grade as stored: its judge's session readable")

	require.NoError(t, s.DeletePartitionRows(ctx, "shop", "p1", []string{"replay-1"}))
	left := func(app string) []string {
		gs, err := s.ListGrades(ctx, app, "calm", quality.GradeFilter{})
		require.NoError(t, err)
		out := []string{}
		for _, g := range gs {
			out = append(out, g.Session)
		}
		return out
	}
	assert.ElementsMatch(t, []string{"live-p2", "replay-2"}, left("shop"))
	assert.Equal(t, []string{"live-p1"}, left("desk"), "another app's of the same partition stays")
	ms, err := s.ListMatches(ctx, "shop", quality.MatchFilter{})
	require.NoError(t, err)
	require.Len(t, ms, 1)
	assert.Equal(t, "live-p2", ms[0].Session)
	ms, err = s.ListMatches(ctx, "desk", quality.MatchFilter{})
	require.NoError(t, err)
	assert.Len(t, ms, 1)
	_, err = s.GetFollow(ctx, "live-p1")
	assert.True(t, domain.HasCode(err, quality.CodeFollowNotFound), "the partition's follow is gone: %v", err)
	_, err = s.GetFollow(ctx, "live-d1")
	require.NoError(t, err, "another app's follow stays")
	_, err = s.GetFollow(ctx, "live-p2")
	require.NoError(t, err, "another partition's follow stays")

	require.NoError(t, s.DeletePartitionRows(ctx, "shop", "p1", []string{"replay-1"}), "idempotent")
	require.NoError(t, s.DeletePartitionRows(ctx, "shop", "", nil), "no partition: nothing")
	assert.ElementsMatch(t, []string{"live-p2", "replay-2"}, left("shop"))
}

// A purged session's rows go: its grades as a live session, its matches
// and its follow, while the cases cut from it stay; the grades a run took of a
// replay of that name are the run's, and another session's, another app's
// and made again nothing more.
func testSessionRows(t *testing.T, s quality.Store) {
	ctx := context.Background()
	a := partitionCase("shop", "c1", "p1", "s1", "d1")
	b := partitionCase("shop", "c2", "p1", "s1", "d1")
	b.Origin.At = 13
	c := partitionCase("shop", "c3", "p1", "s2", "d2")
	d := partitionCase("desk", "c4", "p1", "s1", "d3")
	for _, x := range []quality.Case{a, b, c, d} {
		createCase(t, s, x)
	}
	cs, err := s.ListCasesOfSession(ctx, "shop", "s1")
	require.NoError(t, err)
	got := []string{}
	for _, x := range cs {
		got = append(got, x.ID)
	}
	assert.Equal(t, []string{"c1", "c2"}, got, "the app's cases cut from the session, oldest first")
	cs, err = s.ListCasesOfSession(ctx, "shop", "")
	require.NoError(t, err)
	assert.Empty(t, cs)

	require.NoError(t, s.PutEval(ctx, SampleEval("shop", "calm", 1, T0)))
	require.NoError(t, s.PutEval(ctx, SampleEval("desk", "calm", 1, T0)))
	live := SampleGrade("shop", "calm", 1, "s1", 10, T0)
	replay := SampleGrade("shop", "calm", 1, "s1", 20, T0)
	replay.Run = "r1"
	otherSession := SampleGrade("shop", "calm", 1, "s2", 10, T0)
	otherApp := SampleGrade("desk", "calm", 1, "s1", 10, T0)
	for _, g := range []quality.Grade{live, replay, otherSession, otherApp} {
		require.NoError(t, s.PutGrade(ctx, g))
	}
	for _, x := range []struct{ app, session string }{{"shop", "s1"}, {"shop", "s2"}, {"desk", "s1"}} {
		added, err := s.AddMatch(ctx, SampleMatch(x.app, "m1", "calm", x.session, 10, T0))
		require.NoError(t, err)
		require.True(t, added)
		require.NoError(t, s.OpenFollow(ctx, SampleFollow(x.app, x.app+"-"+x.session, T0)))
	}
	follow := SampleFollow("shop", "s1", T0)
	follow.App = "shop"
	require.NoError(t, s.OpenFollow(ctx, follow))

	require.NoError(t, s.DeleteSessionRows(ctx, "shop", "s1"))
	left := func(app string) []string {
		gs, err := s.ListGrades(ctx, app, "calm", quality.GradeFilter{})
		require.NoError(t, err)
		out := []string{}
		for _, g := range gs {
			out = append(out, g.Session+"/"+g.Run)
		}
		return out
	}
	assert.ElementsMatch(t, []string{"s1/r1", "s2/"}, left("shop"), "the live grade goes; the run's replay grade and another session's stay")
	assert.Equal(t, []string{"s1/"}, left("desk"))
	ms, err := s.ListMatches(ctx, "shop", quality.MatchFilter{})
	require.NoError(t, err)
	require.Len(t, ms, 1)
	assert.Equal(t, "s2", ms[0].Session)
	ms, err = s.ListMatches(ctx, "desk", quality.MatchFilter{})
	require.NoError(t, err)
	assert.Len(t, ms, 1)
	_, err = s.GetFollow(ctx, "s1")
	assert.True(t, domain.HasCode(err, quality.CodeFollowNotFound), "the session's follow goes: %v", err)
	_, err = s.GetFollow(ctx, "shop-s2")
	assert.NoError(t, err, "another session's stays")

	cs, err = s.ListCasesOfSession(ctx, "shop", "s1")
	require.NoError(t, err)
	got = got[:0]
	for _, x := range cs {
		got = append(got, x.ID)
	}
	assert.Equal(t, []string{"c1", "c2"}, got, "the cases cut from the session stay: a case outlives its session's purge")

	require.NoError(t, s.DeleteSessionRows(ctx, "shop", "s1"), "idempotent")
	require.NoError(t, s.DeleteSessionRows(ctx, "shop", ""), "no session: nothing")
	assert.ElementsMatch(t, []string{"s1/r1", "s2/"}, left("shop"))
}
