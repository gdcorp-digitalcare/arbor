package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The session's kind (domain.SessionKind, model.md §2.12 "Replays"): live or
// replay, a column on the session row set at creation or fork and never
// changed. A listing leaves replays out unless its filter asks for them
// (SessionFilter.Kind: replay, or any); a fork of a replay is a replay; the
// kind stays on an archived session's row; a replay is kept out of the live
// pool of a partition, neither refused nor counted by its mode.

var kindScenarios = map[string]func(*testing.T, SessionsStore){
	"SessionKindAtCreation":         testSessionKindAtCreation,
	"FindSessionsKind":              testFindSessionsKind,
	"ForkKind":                      testForkKind,
	"SessionKindSurvivesArchive":    testSessionKindSurvivesArchive,
	"ReplayIsOutOfThePartitionPool": testReplayIsOutOfThePartitionPool,
	"ReplayIsOutOfAOncePartition":   testReplayIsOutOfAOncePartition,
	"KindSurvivesTheSessionsLife":   testKindSurvivesTheSessionsLife,
}

// A session created with no kind is live; one created a replay is a replay;
// any other kind is refused (req.invalid) and writes nothing.
func testSessionKindAtCreation(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	live := createForest(t, s, sLiveID)
	got, err := s.GetSession(ctx, live.session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionLive, got.Kind, "no kind is live")

	replay := newForest(sReplayID)
	replay.session.Kind = domain.SessionReplay
	require.NoError(t, createIn(ctx, s, replay))
	got, err = s.GetSession(ctx, sReplayID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionReplay, got.Kind)

	bad := newForest(sBadID)
	bad.session.Kind = "trial"
	err = createIn(ctx, s, bad)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = s.GetSession(ctx, sBadID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "a refused kind writes nothing: %v", err)
}

// A replay is left out of a listing unless the filter asks for replays
// (Kind replay) or for every kind (Kind any); Kind live is the default.
func testFindSessionsKind(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	cmd, _ := fx.forkCmd(fx.at)
	cmd.Kind = domain.SessionReplay
	ses, err := s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, domain.SessionReplay, ses.Kind, "a fork as a replay carries the kind")
	got, err := s.GetSession(ctx, cmd.NewID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionReplay, got.Kind)
	assert.Equal(t, map[string]string{"correlation_id": "abc"}, got.Labels, "the kind is no label")
	replay := cmd.NewID
	plain, _ := fx.forkCmd(fx.at)
	plain.NewID = beside(plain.From, id("plainfork"))
	for k := range plain.AgentIDs {
		plain.AgentIDs[k] = id("p" + k)
	}
	for k := range plain.BindingIDs {
		plain.BindingIDs[k] = id("p" + k)
	}
	pses, err := s.ForkSession(ctx, plain, T0().Add(2*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, domain.SessionLive, pses.Kind, "a plain fork of a live session is live")

	find := func(f domain.SessionFilter) []string {
		t.Helper()
		got, err := s.FindSessions(ctx, f)
		require.NoError(t, err)
		return sessionIDs(got)
	}
	assert.ElementsMatch(t, []string{s1ID, plain.NewID}, find(domain.SessionFilter{App: "care"}), "a replay is not listed unasked")
	assert.ElementsMatch(t, []string{s1ID, plain.NewID}, find(domain.SessionFilter{App: "care", Kind: domain.SessionLive}))
	assert.Equal(t, []string{replay}, find(domain.SessionFilter{App: "care", Kind: domain.SessionReplay}))
	assert.ElementsMatch(t, []string{s1ID, plain.NewID, replay}, find(domain.SessionFilter{App: "care", Kind: domain.SessionKindAny}))
	assert.Equal(t, []string{replay}, find(domain.SessionFilter{App: "care", Kind: domain.SessionReplay, Labels: map[string]string{"correlation_id": "abc"}}), "with the other fields")
	assert.Empty(t, find(domain.SessionFilter{App: "other", Kind: domain.SessionReplay}))
	assert.Equal(t, []string{replay}, find(domain.SessionFilter{App: "care", Kind: domain.SessionReplay, Limit: 1}), "the limit counts replays only")
}

// A fork of a replay is a replay, asked or not; the origin's kind never
// changes; a fork naming any other kind is refused.
func testForkKind(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	cmd, ids := fx.forkCmd(fx.at)
	cmd.Kind = domain.SessionReplay
	replay, err := s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	origin, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionLive, origin.Kind, "the origin stays live")

	all, err := s.LedgerSince(ctx, replay.ID, 0, 0)
	require.NoError(t, err)
	var at int64
	for _, e := range all {
		if e.ForkPoint {
			at = e.Pos
		}
	}
	require.NotZero(t, at)
	again := domain.ForkCmd{From: replay.ID, At: at, NewID: beside(replay.ID, id("fork2")), By: "op-1", AgentIDs: map[string]string{}, BindingIDs: map[string]string{}}
	for _, v := range ids {
		again.AgentIDs[v] = id("g")
	}
	binds, err := s.ListBindings(ctx, replay.ID)
	require.NoError(t, err)
	for _, b := range binds {
		again.BindingIDs[b.ID] = id("gb")
	}
	fork2, err := s.ForkSession(ctx, again, T0().Add(2*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, domain.SessionReplay, fork2.Kind, "a fork of a replay is a replay")
	got, err := s.GetSession(ctx, fork2.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionReplay, got.Kind)

	bad, _ := fx.forkCmd(fx.at)
	bad.Kind = "trial"
	_, err = s.ForkSession(ctx, bad, T0().Add(3*time.Hour))
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// An archived replay keeps its kind on its row, and a listing of archived
// sessions still leaves it out unless asked.
func testSessionKindSurvivesArchive(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(sReplayID)
	f.session.Kind = domain.SessionReplay
	require.NoError(t, createIn(ctx, s, f))
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	at := T0().Add(time.Hour)
	closeSession(t, s, sReplayID, at)
	rec := archiveOf(t, s, sReplayID, "art_replay", at.Add(time.Minute))
	require.NoError(t, s.ArchiveSession(ctx, sReplayID, rec))
	got, err := s.GetSession(ctx, sReplayID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionArchived, got.Status)
	assert.Equal(t, domain.SessionReplay, got.Kind, "the kind stays on the row")

	ids := func(f domain.SessionFilter) []string {
		t.Helper()
		ss, err := s.FindSessions(ctx, f)
		require.NoError(t, err)
		return sessionIDs(ss)
	}
	assert.Empty(t, ids(domain.SessionFilter{App: "care", Status: domain.SessionArchived}))
	assert.Equal(t, []string{sReplayID}, ids(domain.SessionFilter{App: "care", Status: domain.SessionArchived, Kind: domain.SessionReplay}))
	assert.Equal(t, []string{sReplayID}, ids(domain.SessionFilter{App: "care", Status: domain.SessionArchived, ArchivedBefore: rec.At.Add(time.Second), Kind: domain.SessionKindAny}))
}

// A replay in a partition of mode one is never refused and never counts: a
// live session opens beside a running replay, and a replay beside a running
// live session; the partition's running session is the live one.
func testReplayIsOutOfThePartitionPool(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	replay := partitionForest(id("pk"), "acme", domain.PartitionOne, T0())
	replay.session.Kind = domain.SessionReplay
	require.NoError(t, createIn(ctx, s, replay))
	live := partitionForest(id("pk"), "acme", domain.PartitionOne, T0().Add(time.Minute))
	require.NoError(t, createIn(ctx, s, live), "a running replay takes nothing")
	again := partitionForest(id("pk"), "acme", domain.PartitionOne, T0().Add(2*time.Minute))
	again.session.Kind = domain.SessionReplay
	require.NoError(t, createIn(ctx, s, again), "a replay is never refused")
	refusedFor(t, createIn(ctx, s, partitionForest(id("pk"), "acme", domain.PartitionOne, T0().Add(3*time.Minute))),
		domain.CodePartitionRunning, live.session.ID)

	parts, err := s.ListPartitions(ctx, "care")
	require.NoError(t, err)
	require.Len(t, parts, 1)
	assert.Equal(t, live.session.ID, parts[0].RunningSession, "the partition's running session is the live one")
}

// Under once a replay is never refused and never counts, ended or not: a
// live session opens after a replay of the partition has closed, a replay
// opens after the live one has, and the next live open is refused naming
// the live session, never the replay.
func testReplayIsOutOfAOncePartition(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	replay := partitionForest(id("ok"), "order-9", domain.PartitionOnce, T0())
	replay.session.Kind = domain.SessionReplay
	require.NoError(t, createIn(ctx, s, replay))
	closeSession(t, s, replay.session.ID, T0().Add(time.Minute))
	require.Equal(t, domain.SessionClosed, sessionRow(t, s, replay.session.ID).Status)

	live := partitionForest(id("ok"), "order-9", domain.PartitionOnce, T0().Add(2*time.Minute))
	require.NoError(t, createIn(ctx, s, live), "a closed replay does not count under once")
	closeSession(t, s, live.session.ID, T0().Add(3*time.Minute))

	again := partitionForest(id("ok"), "order-9", domain.PartitionOnce, T0().Add(4*time.Minute))
	again.session.Kind = domain.SessionReplay
	require.NoError(t, createIn(ctx, s, again), "a replay is never refused, even once the partition has run")
	refusedFor(t, createIn(ctx, s, partitionForest(id("ok"), "order-9", domain.PartitionOnce, T0().Add(5*time.Minute))),
		domain.CodePartitionClosed, live.session.ID)
}

// The kind is never changed by what a session lives through: a replay's
// rows read replay after a step, a terminate and its close, a live
// session's live, and a fork of the live one asked for nothing stays live.
func testKindSurvivesTheSessionsLife(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	replay := newForest(sLifeReplayID)
	replay.session.Kind = domain.SessionReplay
	require.NoError(t, createIn(ctx, s, replay))
	live := createForest(t, s, sLifeLiveID)
	for _, f := range []forest{replay, live} {
		bootAgent(t, s, f.one, T0())
		bootAgent(t, s, f.two, T0())
		_, _, err := s.InsertMessage(ctx, userMsg(f, f.one, "hi", T0()), T0())
		require.NoError(t, err)
		meterStep(t, s, f.one.ID, T0(), domain.Meter{domain.CounterCostMicros: 1})
		_, err = s.TerminateSession(ctx, f.session.ID, T0().Add(time.Minute))
		require.NoError(t, err)
	}
	closeSession(t, s, replay.session.ID, T0().Add(2*time.Minute))
	closeSession(t, s, live.session.ID, T0().Add(2*time.Minute))
	assert.Equal(t, domain.SessionReplay, sessionRow(t, s, replay.session.ID).Kind)
	assert.Equal(t, domain.SessionLive, sessionRow(t, s, live.session.ID).Kind)
	ss, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", Status: domain.SessionClosed, Kind: domain.SessionReplay})
	require.NoError(t, err)
	assert.Equal(t, []string{replay.session.ID}, sessionIDs(ss))
}
