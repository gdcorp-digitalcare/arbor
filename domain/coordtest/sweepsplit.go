package coordtest

import (
	"context"
	"encoding/json"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a sweep does that nothing else here pins, written before the
// lifetime sweep's one test of two conditions was split into two reads
// (docs/tasks.md K-20, docs/read-write.md §4.6): an actor past its
// lifetime and idle is closed once, for its lifetime; the boundaries are
// inclusive; one walk, oldest first across both sets, the ties by id, each
// for its own reason; an actor an earlier subtree closed is passed over,
// whichever of the two it was due by; no limit means never idle; nothing
// due writes nothing. Each holds on every store as it stood before the
// split.
var sweepSplitScenarios = map[string]func(*testing.T, ActorsStore){
	"SweepActorBothPastItsLifetimeAndIdleIsClosedOnceForItsLifetime": testSweepBothDue,
	"SweepBoundariesAreInclusive":                                    testSweepBoundaries,
	"SweepNeverClosesAnActorWithNoIdleLimitForIdleness":              testSweepNoIdleLimit,
	"SweepWithNothingDueWritesNothing":                               testSweepNothingDueWritesNothing,
	"SweepWalksOneOrderAcrossSessionsAndBothSets":                    testSweepOneWalkAcrossSessions,
	"SweepPassesOverAnIdleChildOfAnActorPastItsLifetime":             testSweepPassesOverIdleChildOfLifetimeParent,
	"SweepPassesOverALifetimeChildOfAnIdleActor":                     testSweepPassesOverLifetimeChildOfIdleParent,
}

// swept is one terminate the ledger holds: whom it went to, why, where.
type swept struct {
	To, Reason string
	Pos        int64
}

// terminatesOf is the terminates the sessions' ledgers hold, by position.
func terminatesOf(t *testing.T, s ActorsStore, sessions ...string) []swept {
	t.Helper()
	var out []swept
	for _, sid := range sessions {
		ledger, err := s.LedgerSince(context.Background(), sid, 0, 0)
		require.NoError(t, err)
		for _, e := range ledger {
			if e.Kind != string(domain.KindTerminate) || e.Entry != "message" {
				continue
			}
			var p struct {
				Reason string `json:"reason"`
			}
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			out = append(out, swept{To: e.ToAgent, Reason: p.Reason, Pos: e.Pos})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	return out
}

func sweepAgent(sid, aid string, created, life time.Time, idle time.Duration) domain.Agent {
	return domain.Agent{ID: aid, SessionID: sid, DefinitionURN: "care:one:1", Status: domain.AgentInitializing, State: raw(`{}`),
		MaxLifetimeAt: life, CreatedAt: created, Idle: domain.Duration(idle)}
}

func sweepSession(t *testing.T, s ActorsStore, sid string, ags ...domain.Agent) {
	t.Helper()
	require.NoError(t, s.CreateSession(context.Background(),
		domain.Session{ID: sid, Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: T0()},
		ags, nil, nil))
}

// sweepSpawn makes child under parent, at now, as a step of the parent.
func sweepSpawn(t *testing.T, s ActorsStore, parent, child domain.Agent, now time.Time) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, parent.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	boot := domain.Message{ID: id("boot"), SessionID: parent.SessionID, ToAgent: child.ID, FromAgent: parent.ID, Kind: domain.KindBoot,
		Payload: raw(`{"task":"x"}`), DeliverAt: now, CreatedAt: now}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: parent.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentRunning, Done: true, Send: []domain.Send{domain.SpawnSend(child, boot)}}}, now))
	require.NoError(t, s.ReleaseLease(ctx, parent.ID, c.Agent.Epoch))
}

func sweepTerminated(t *testing.T, s ActorsStore, at time.Time) int {
	t.Helper()
	res, err := s.Sweep(context.Background(), at)
	require.NoError(t, err)
	return res.Terminated
}

// testSweepBothDue: an actor past its lifetime that is also idle past its
// limit is one actor: one terminate, for its lifetime (the lifetime is
// tested first), and a second sweep finds nothing.
func testSweepBothDue(t *testing.T, s ActorsStore) {
	sid := id("both")
	a := sweepAgent(sid, id("a"), T0(), T0().Add(2*time.Minute), time.Minute)
	sweepSession(t, s, sid, a)
	assert.Equal(t, 1, sweepTerminated(t, s, T0().Add(3*time.Minute)))
	assert.Equal(t, []swept{{To: a.ID, Reason: domain.EndReasonMaxLifetime}}, zeroPos(terminatesOf(t, s, sid)))
	assert.Equal(t, 0, sweepTerminated(t, s, T0().Add(4*time.Minute)), "a closing actor is not swept again")
	assert.Len(t, terminatesOf(t, s, sid), 1)
}

func zeroPos(in []swept) []swept {
	for i := range in {
		in[i].Pos = 0
	}
	return in
}

// testSweepBoundaries: an actor is due when now equals its lifetime, or its
// last turn (its creation) plus its idle limit, not a microsecond before
// (a microsecond: Postgres' resolution).
func testSweepBoundaries(t *testing.T, s ActorsStore) {
	sid := id("edge")
	const us = time.Microsecond
	byLifetime := sweepAgent(sid, id("life"), T0(), T0().Add(time.Hour), 0)
	byIdle := sweepAgent(sid, id("idle"), T0().Add(time.Second), T0().Add(6*time.Hour), 10*time.Minute)
	sweepSession(t, s, sid, byLifetime, byIdle)
	idleAt := T0().Add(time.Second + 10*time.Minute)
	assert.Equal(t, 0, sweepTerminated(t, s, idleAt.Add(-us)), "a microsecond short of the idle limit")
	assert.Equal(t, 1, sweepTerminated(t, s, idleAt), "idle exactly its limit")
	assert.Equal(t, 0, sweepTerminated(t, s, T0().Add(time.Hour).Add(-us)), "a microsecond short of the lifetime")
	assert.Equal(t, 1, sweepTerminated(t, s, T0().Add(time.Hour)), "past its lifetime exactly at it")
	assert.Equal(t, []swept{{To: byIdle.ID, Reason: domain.EndReasonIdle}, {To: byLifetime.ID, Reason: domain.EndReasonMaxLifetime}}, zeroPos(terminatesOf(t, s, sid)))
}

// testSweepNoIdleLimit: an actor with no idle limit is closed by its
// lifetime alone, however long it has not turned.
func testSweepNoIdleLimit(t *testing.T, s ActorsStore) {
	sid := id("noidle")
	a := sweepAgent(sid, id("a"), T0(), T0().Add(6*time.Hour), 0)
	sweepSession(t, s, sid, a)
	assert.Equal(t, 0, sweepTerminated(t, s, T0().Add(5*time.Hour+59*time.Minute)))
	assert.Empty(t, terminatesOf(t, s, sid))
	assert.Equal(t, 1, sweepTerminated(t, s, T0().Add(6*time.Hour)))
}

// testSweepNothingDueWritesNothing: a sweep that closes nothing adds no row
// to any session's ledger.
func testSweepNothingDueWritesNothing(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("quiet"))
	g := newForest(id("quiet"))
	g.one.Idle = domain.Duration(time.Hour)
	require.NoError(t, s.CreateSession(ctx, g.session, []domain.Agent{g.one, g.two}, []domain.Message{boot(g, g.one), boot(g, g.two)}, nil))
	before := map[string][]domain.LedgerEntry{}
	for _, sid := range []string{f.session.ID, g.session.ID} {
		l, err := s.LedgerSince(ctx, sid, 0, 0)
		require.NoError(t, err)
		before[sid] = l
	}
	assert.Equal(t, 0, sweepTerminated(t, s, T0().Add(30*time.Minute)))
	for sid, was := range before {
		l, err := s.LedgerSince(ctx, sid, 0, 0)
		require.NoError(t, err)
		assert.Equal(t, was, l, "session %s: nothing written", sid)
	}
}

// testSweepOneWalkAcrossSessions: the actors due by their lifetime and
// those due by their idle limit, in several sessions and made in an
// interleaved order, are closed in one walk, oldest first (ties by id),
// each for its own reason: the order of the terminates' positions is the
// order they were made in, whichever session each is in.
func testSweepOneWalkAcrossSessions(t *testing.T, s ActorsStore) {
	sa, sb, sc := id("wa"), id("wb"), id("wc")
	life, idle := T0().Add(30*time.Minute), T0().Add(10*time.Hour)
	mk := func(sid, name string, sec int, byLife bool) domain.Agent {
		if byLife {
			return sweepAgent(sid, id(name), T0().Add(time.Duration(sec)*time.Second), life, 0)
		}
		return sweepAgent(sid, id(name), T0().Add(time.Duration(sec)*time.Second), idle, 5*time.Minute)
	}
	// made in this order (by creation time), by lifetime (L) or idle (I)
	order := []domain.Agent{
		mk(sa, "n0", 0, false), mk(sb, "n1", 1, true), mk(sa, "n2", 2, true), mk(sc, "n3", 3, false),
		mk(sb, "n4", 4, false), mk(sc, "n5", 5, true), mk(sa, "n6", 6, false),
	}
	// two made at the same instant: the lower id first, listed the other way
	tieB, tieA := mk(sb, "tie-b", 7, true), mk(sc, "tie-a", 7, true)
	want := append(append([]domain.Agent{}, order...), tieA, tieB)
	reasons := map[string]string{}
	for _, a := range want {
		reasons[a.ID] = domain.EndReasonIdle
		if a.Idle == 0 {
			reasons[a.ID] = domain.EndReasonMaxLifetime
		}
	}
	by := map[string][]domain.Agent{}
	for _, a := range append(append([]domain.Agent{}, order...), tieB, tieA) {
		by[a.SessionID] = append(by[a.SessionID], a)
	}
	for _, sid := range []string{sa, sb, sc} {
		sweepSession(t, s, sid, by[sid]...)
	}
	assert.Equal(t, len(want), sweepTerminated(t, s, T0().Add(time.Hour)))
	got := terminatesOf(t, s, sa, sb, sc)
	require.Len(t, got, len(want))
	for i, a := range want {
		assert.Equal(t, a.ID, got[i].To, "terminate %d", i)
		assert.Equal(t, reasons[a.ID], got[i].Reason, "terminate %d (%s)", i, a.ID)
	}
}

// testSweepPassesOverIdleChildOfLifetimeParent: a child due by its idle
// limit under a parent due by its lifetime is closed with the parent's
// subtree, once, for the parent's reason; the walk passes over it.
func testSweepPassesOverIdleChildOfLifetimeParent(t *testing.T, s ActorsStore) {
	sid := id("pl")
	parent := sweepAgent(sid, id("parent"), T0(), T0().Add(30*time.Minute), 0)
	sweepSession(t, s, sid, parent)
	child := sweepAgent(sid, id("child"), T0().Add(time.Second), T0().Add(10*time.Hour), 5*time.Minute)
	child.ParentID = parent.ID
	sweepSpawn(t, s, parent, child, T0().Add(time.Second))
	assert.Equal(t, 2, sweepTerminated(t, s, T0().Add(time.Hour)), "the parent and its subtree, the child once")
	got := terminatesOf(t, s, sid)
	require.Len(t, got, 2)
	assert.Equal(t, []string{parent.ID, child.ID}, []string{got[0].To, got[1].To})
	assert.Equal(t, []string{domain.EndReasonMaxLifetime, domain.EndReasonMaxLifetime}, []string{got[0].Reason, got[1].Reason})
	assert.Equal(t, 0, sweepTerminated(t, s, T0().Add(2*time.Hour)))
}

// testSweepPassesOverLifetimeChildOfIdleParent: the reverse: an older
// parent due by its idle limit closes the subtree of a child due by its
// lifetime, which is then closed for the parent's reason, idle.
func testSweepPassesOverLifetimeChildOfIdleParent(t *testing.T, s ActorsStore) {
	sid := id("pi")
	parent := sweepAgent(sid, id("parent"), T0(), T0().Add(10*time.Hour), 5*time.Minute)
	sweepSession(t, s, sid, parent)
	child := sweepAgent(sid, id("child"), T0().Add(time.Second), T0().Add(30*time.Minute), 0)
	child.ParentID = parent.ID
	sweepSpawn(t, s, parent, child, T0().Add(time.Second))
	assert.Equal(t, 2, sweepTerminated(t, s, T0().Add(time.Hour)), "the parent and its subtree, the child once")
	got := terminatesOf(t, s, sid)
	require.Len(t, got, 2)
	assert.Equal(t, []string{parent.ID, child.ID}, []string{got[0].To, got[1].To})
	assert.Equal(t, []string{domain.EndReasonIdle, domain.EndReasonIdle}, []string{got[0].Reason, got[1].Reason})
	assert.Equal(t, 0, sweepTerminated(t, s, T0().Add(2*time.Hour)))
}
