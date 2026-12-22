package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// backoffScenarios are the Claims scenarios of an open turn's backoff
// (docs/2026-11-17-plan-k40-crash-backoff.md): an actor whose newest step is
// not final is not claimed before that step's commit time plus
// domain.OpenTurnBackoff of its failed turns, by ClaimDue or ClaimAgent,
// whatever is due to it but a terminate or an unpark; at the not-before it
// is claimed; a final step resets it. Every case drives the clock it holds.
var backoffScenarios = map[string]func(*testing.T, ClaimsStore){
	"ClaimDuePassesOverAnOpenTurnUntilItsNotBefore":      testBackoffClaimDue,
	"ClaimAgentRefusesAnOpenTurnUntilItsNotBefore":       testBackoffClaimAgent,
	"AMessageDuringTheWaitClaimsNothing":                 testBackoffMessageWaits,
	"ADueTerminateClaimsDuringTheWait":                   testBackoffTerminate,
	"ADueUnparkClaimsAParkedOpenTurnDuringTheWait":       testBackoffUnpark,
	"TheBackoffDoublesFromFiveSecondsAndCapsAtASixtieth": testBackoffSchedule,
	"AFinalStepResetsTheBackoff":                         testBackoffReset,
}

// cutTurn claims id at now (the claim must win), commits one step that does
// not end the turn at now, and hands the lease back: a crash. It returns the
// claim.
func cutTurn(t *testing.T, s ClaimsStore, agent string, node string, now time.Time) domain.Claim {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, agent, node, ttl, now)
	require.NoError(t, err)
	require.True(t, ok, "the claim at %s wins", now.Sub(T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: node,
		Out: domain.Step{Recorded: raw(`[{"crash":true}]`), Consumed: seqs(c.Due)}}, now))
	require.NoError(t, s.ReleaseLease(ctx, agent, c.Agent.Epoch))
	return c
}

// twiceCut is a booted actor whose turn crashed, was resumed at once (the
// first retry) and crashed again at T0: failed_turns is 1 and the newest
// step is T0's, so the not-before is T0 + 5 s.
func twiceCut(t *testing.T, s ClaimsStore) (forest, domain.Agent) {
	t.Helper()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	cutTurn(t, s, one.ID, nodeA, T0())
	c := cutTurn(t, s, one.ID, nodeB, T0())
	require.Equal(t, 1, c.Agent.FailedTurns, "the first retry was at once and counted")
	return f, one
}

const backoffFirst = 5 * time.Second

func testBackoffClaimDue(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	_, one := twiceCut(t, s)
	before := T0().Add(backoffFirst - time.Millisecond)
	claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, before)
	require.NoError(t, err)
	assert.Empty(t, claimsOf(claims, one.ID), "an open turn waits its backoff")
	claims, err = s.ClaimDue(ctx, nodeA, ttl, 10, T0().Add(backoffFirst))
	require.NoError(t, err)
	got := claimsOf(claims, one.ID)
	require.Len(t, got, 1, "at the not-before itself it is claimed")
	assert.Len(t, got[0].Resume, 2, "the cut turn is resumed whole")
	assert.Equal(t, 2, got[0].Agent.FailedTurns)
}

func testBackoffClaimAgent(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	_, one := twiceCut(t, s)
	held := agentRow(t, s, one.ID)
	_, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(backoffFirst-time.Millisecond))
	require.NoError(t, err)
	assert.False(t, ok, "refused before the not-before")
	assert.Equal(t, held, agentRow(t, s, one.ID), "a refusal changes nothing: no epoch, no failure counted")
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(backoffFirst))
	require.NoError(t, err)
	require.True(t, ok, "taken at the not-before")
	assert.Equal(t, 2, c.Agent.FailedTurns)
}

func testBackoffMessageWaits(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f, one := twiceCut(t, s)
	at := T0().Add(time.Second)
	_, _, err := s.InsertMessage(ctx, userMsg(f, one, "hello", at), at)
	require.NoError(t, err)
	claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, at)
	require.NoError(t, err)
	assert.Empty(t, claimsOf(claims, one.ID), "a due user message claims nothing during the wait")
	_, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, at)
	require.NoError(t, err)
	assert.False(t, ok)
	claims, err = s.ClaimDue(ctx, nodeA, ttl, 10, T0().Add(backoffFirst))
	require.NoError(t, err)
	got := claimsOf(claims, one.ID)
	require.Len(t, got, 1, "claimed once the wait is over")
	assert.Len(t, got[0].Due, 1, "with the message that waited")
}

func testBackoffTerminate(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	_, one := twiceCut(t, s)
	at := T0().Add(time.Second)
	_, _, err := s.InsertMessage(ctx, domain.Message{ID: id("t"), SessionID: s1ID, ToAgent: one.ID, FromAgent: one.ID,
		Kind: domain.KindTerminate, Payload: raw(`{"reason":"resolved"}`), DeliverAt: at, CreatedAt: at}, at)
	require.NoError(t, err)
	claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, at)
	require.NoError(t, err)
	require.Len(t, claimsOf(claims, one.ID), 1, "a due terminate claims during the wait")
}

func testBackoffUnpark(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnCapped(t, s, f, one, T0(), stopAt(1))
	seq, _, err := s.InsertMessage(ctx, userMsg(f, child, "work", T0()), T0())
	require.NoError(t, err)
	// a crash, then a resumed claim whose step crosses the cap: parked, its
	// turn open, one failure counted, the node gone
	c, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, child.ID, c.Agent.Epoch))
	c2, ok, err := s.ClaimAgent(ctx, child.ID, nodeB, time.Second, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c2.Agent.Epoch, Step: 1, Node: nodeB,
		Out: domain.Step{Recorded: raw(`[{"call":"unit"}]`), Meter: domain.Meter{"units": 1}}}, T0()))
	held := agentRow(t, s, child.ID)
	require.Equal(t, domain.AgentParked, held.Status)
	require.Equal(t, 1, held.FailedTurns)

	// the lease lapses at T0+1 s, inside the wait (not-before T0+5 s)
	at := T0().Add(time.Second)
	claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, at)
	require.NoError(t, err)
	assert.Empty(t, claimsOf(claims, child.ID), "parked: nothing but an unpark or a terminate claims it")
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("unpark"), SessionID: s1ID, ToAgent: child.ID, Kind: domain.KindUnpark,
		Payload: raw(`{"by":"operator"}`), DeliverAt: at, CreatedAt: at}, at)
	require.NoError(t, err)
	claims, err = s.ClaimDue(ctx, nodeA, ttl, 10, at)
	require.NoError(t, err)
	got := claimsOf(claims, child.ID)
	require.Len(t, got, 1, "a due unpark claims a parked open turn during the wait")
	assert.Len(t, got[0].Resume, 2, "the cut turn is resumed whole")
	assert.Equal(t, 1, got[0].Agent.FailedTurns, "a cut is not a failure")
}

func testBackoffSchedule(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	waits := []time.Duration{0, 5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 60 * time.Second, 60 * time.Second}
	now := T0()
	cutTurn(t, s, one.ID, nodeA, now) // the crash
	for i, wait := range waits {
		if wait > 0 {
			_, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now.Add(wait-time.Millisecond))
			require.NoError(t, err)
			require.False(t, ok, "resume %d waits %s", i+1, wait)
		}
		now = now.Add(wait)
		c := cutTurn(t, s, one.ID, nodeB, now)
		assert.Equal(t, i+1, c.Agent.FailedTurns, "resume %d", i+1)
		assert.Len(t, c.Resume, i+1, "each claim resumes the whole turn")
	}
}

func testBackoffReset(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f, one := twiceCut(t, s)
	now := T0().Add(backoffFirst)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Done: true}}, now))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	require.Zero(t, agentRow(t, s, one.ID).FailedTurns, "a final step resets the count")

	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "next", now), now)
	require.NoError(t, err)
	cutTurn(t, s, one.ID, nodeA, now) // the next turn is cut
	claims, err := s.ClaimDue(ctx, nodeB, ttl, 10, now)
	require.NoError(t, err)
	require.Len(t, claimsOf(claims, one.ID), 1, "the next cut turn is claimable at once")
}
