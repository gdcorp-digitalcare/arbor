package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// openTurnPollScenarios are the poll's cases of an unfinished turn written
// by something other than a commit (docs/2026-11-17-plan-k30-open-turns.md):
// a fork and an import whose copy ends inside a turn, and an actor closed
// inside one, then archived. Each poll has nothing due for the actor and no
// live lease, so only its open turn can make it work. A turn finished in a
// later epoch is ResumeIsEveryStepSinceTheLastFinal's; a parked actor's,
// AParkedActorIsClaimedOnlyToComeBack's.
var openTurnPollScenarios = map[string]func(*testing.T, SessionsStore){
	"APollFindsAForksOpenTurn":                    testPollFindsAForksOpenTurn,
	"APollFindsAnImportsOpenTurn":                 testPollFindsAnImportsOpenTurn,
	"APollPassesOverAnActorClosedMidTurnArchived": testPollPassesOverAnActorClosedMidTurn,
}

// A fork at the end of the spawn step, inside the root's turn: the poll
// claims the fork's root with that step as its resume and nothing due,
// ahead of the child, whose boot is due (an open turn first,
// domain.ClaimDueOrder).
func testPollFindsAForksOpenTurn(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	now := T0().Add(time.Hour)
	cmd, ids := fx.forkCmd(fx.step1)
	_, err := s.ForkSession(ctx, cmd, now)
	require.NoError(t, err)
	pollFindsTheOpenTurn(t, s, now, ids[fx.f.one.ID], ids[fx.child.ID])
}

// The same through an import of the archive's prefix that ends inside the
// root's turn.
func testPollFindsAnImportsOpenTurn(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	arc := archiveFrom(t, s, s1ID)
	prefix, err := arc.Prefix(fx.step1)
	require.NoError(t, err)
	cmd := importCmd(prefix)
	now := T0().Add(time.Hour)
	_, err = s.ImportSession(ctx, cmd, now)
	require.NoError(t, err)
	pollFindsTheOpenTurn(t, s, now, cmd.AgentIDs[fx.f.one.ID], cmd.AgentIDs[fx.child.ID])
}

// pollFindsTheOpenTurn: a poll at now claims root, the turn cut after its
// first step, with that step to resume and nothing due, before child; a
// second poll, the turn finished, does not claim root again.
func pollFindsTheOpenTurn(t *testing.T, s SessionsStore, now time.Time, root, child string) {
	t.Helper()
	ctx := context.Background()
	claims, err := s.ClaimDue(ctx, nodeA, ttl, 0, now)
	require.NoError(t, err)
	got := claimsOf(claims, root)
	require.Len(t, got, 1, "the copied open turn is due work with nothing in the inbox")
	c := got[0]
	require.Len(t, c.Resume, 1, "the turn cut after its first step resumes")
	assert.Equal(t, 1, c.Resume[0].Step)
	assert.Empty(t, c.Due, "the message the first step consumed stays consumed")
	var order []string
	for _, cl := range claims {
		if cl.Agent.ID == root || cl.Agent.ID == child {
			order = append(order, cl.Agent.ID)
		}
	}
	assert.Equal(t, []string{root, child}, order, "an open turn is claimed ahead of a due boot")

	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, now))
	require.NoError(t, s.ReleaseLease(ctx, root, c.Agent.Epoch))
	claims, err = s.ClaimDue(ctx, nodeB, ttl, 0, now)
	require.NoError(t, err)
	assert.Empty(t, claimsOf(claims, root), "a finished turn is not due work")
}

// An actor killed inside a turn is never claimed for it, though its newest
// step is not final; once its session is archived the poll finds nothing
// of the session and refuses nothing.
func testPollPassesOverAnActorClosedMidTurn(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[{"call":"one"}]`), Consumed: []int64{seq}}}, T0()))

	later := T0().Add(ttl)
	closeSession(t, s, s1ID, later)
	claims, err := s.ClaimDue(ctx, nodeB, ttl, 0, later)
	require.NoError(t, err)
	assert.Empty(t, claimsOf(claims, one.ID), "a closed actor's open turn is not work")

	rec := archiveOf(t, s, s1ID, "art_one", later.Add(time.Minute))
	require.NoError(t, s.ArchiveSession(ctx, s1ID, rec))
	claims, err = s.ClaimDue(ctx, nodeB, ttl, 0, later.Add(time.Minute))
	require.NoError(t, err)
	for _, cl := range claims {
		assert.NotEqual(t, s1ID, cl.Agent.SessionID, "nothing of an archived session is claimed")
	}
}
