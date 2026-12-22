package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A close takes a position (domain.Agent.ClosedPos): the write that closes
// an actor records where on the session ledger it closed, so a fork reads
// it closed as of a position by that alone (domain.PlanFork).

// testCloseTakesAPosition: an actor alive or closing has no close
// position; a child's close is at its child_event row (whether it closed
// by its own step or was killed), a root's closing step at the step's row,
// and a root killed takes the next position for itself, one no row holds,
// after every row before the kill and before the session's outcome that
// follows it. Nothing written in a closed actor's name later moves it.
func testCloseTakesAPosition(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	kid := spawnChild(t, s, f, one, T0())
	kid2 := spawnChild(t, s, f, one, T0())
	get := func(id string) domain.Agent {
		t.Helper()
		a, err := s.GetAgent(ctx, id)
		require.NoError(t, err)
		return a
	}
	ledger := func() []domain.LedgerEntry {
		t.Helper()
		l, err := s.LedgerSince(ctx, s1ID, 0, 0)
		require.NoError(t, err)
		return l
	}
	childEvent := func(id string) int64 {
		t.Helper()
		evs, err := s.LedgerEvents(ctx, s1ID, []string{string(domain.KindChildEvent)}, 0, 0)
		require.NoError(t, err)
		var pos int64
		for _, e := range evs {
			if e.FromAgent == id {
				pos = e.Pos
			}
		}
		require.NotZero(t, pos, "the close of %s published its child_event", id)
		return pos
	}
	for _, a := range []domain.Agent{one, two, kid, kid2} {
		assert.Zero(t, get(a.ID).ClosedPos, "%s is alive", a.ID)
	}

	// a child told to close is closing, not closed; its own closing step
	// closes it at its child_event
	_, err := s.TerminateSubtree(ctx, kid.ID, T0())
	require.NoError(t, err)
	assert.Zero(t, get(kid.ID).ClosedPos, "closing is not closed")
	c, ok, err := s.ClaimAgent(ctx, kid.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: kid.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, T0()))
	assert.Equal(t, childEvent(kid.ID), get(kid.ID).ClosedPos, "a child closes at its child_event")

	// a child killed: at its child_event too
	_, err = s.KillSubtree(ctx, kid2.ID, T0())
	require.NoError(t, err)
	assert.Equal(t, childEvent(kid2.ID), get(kid2.ID).ClosedPos, "a child killed closes at its child_event")

	// a root's own closing step: at the step's row
	_, err = s.TerminateSubtree(ctx, two.ID, T0())
	require.NoError(t, err)
	c, ok, err = s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, T0()))
	var step int64
	for _, e := range ledger() {
		if e.Entry == domain.EntryStep && e.FromAgent == two.ID {
			step = e.Pos
		}
	}
	assert.Equal(t, step, get(two.ID).ClosedPos, "a root closing by its step closes at the step")

	// a fact in a closed actor's name later does not move its close
	require.NoError(t, s.AppendEvents(ctx, s1ID, []domain.LedgerEvent{{AgentID: two.ID, Kind: domain.LedgerEventModuleFailed, Payload: raw(`{}`)}}, T0()))
	assert.Equal(t, step, get(two.ID).ClosedPos)

	// a root killed writes no row of its own: its close takes a position
	// of its own, past every row before, and the session's outcome follows
	before := ledger()
	_, err = s.KillSubtree(ctx, one.ID, T0().Add(time.Second))
	require.NoError(t, err)
	closed := get(one.ID).ClosedPos
	assert.Greater(t, closed, before[len(before)-1].Pos)
	after := ledger()
	for _, e := range after {
		assert.NotEqual(t, closed, e.Pos, "no row holds a killed root's close position (%s %s)", e.Entry, e.Kind)
	}
	last := after[len(after)-1]
	require.Equal(t, domain.KindOutcome, last.Kind, "the session closed with its last actor")
	assert.Greater(t, last.Pos, closed, "the outcome follows the close")
}
