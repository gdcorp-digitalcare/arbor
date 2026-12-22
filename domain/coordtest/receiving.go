package coordtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// testReceivingIsATurnOpen: an actor reads as receiving (domain.Receiving)
// while a turn is open on a live claim, not while its lease merely lives.
// The commit of a final step records its epoch on the row (FinalEpoch), so
// a resident between turns, its lease live, reads false; a claim opens the
// next turn and it reads true until that turn's final step; a turn left
// open by a crash reads false once the lease lapses, until a claim resumes
// it.
func testReceivingIsATurnOpen(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	read := func() domain.Agent {
		a, err := s.GetAgent(ctx, f.one.ID)
		require.NoError(t, err)
		return a
	}

	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, domain.Receiving(read(), T0()), "claimed: its first turn is open")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due)}}, T0()))
	assert.True(t, domain.Receiving(read(), T0()), "mid-turn: a step committed, the turn still open")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 2, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentRunning, Done: true}}, T0()))
	a := read()
	assert.Equal(t, c.Agent.Epoch, a.FinalEpoch, "the final step's epoch is on the row")
	assert.True(t, a.LeaseLive(T0()), "the resident keeps its lease")
	assert.False(t, domain.Receiving(a, T0()), "between turns, its lease live")

	_, _, err = s.InsertMessage(ctx, userMsg(f, f.one, "hi", T0()), T0())
	require.NoError(t, err)
	c, ok, err = s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, domain.Receiving(read(), T0()), "the resident's next turn")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due)}}, T0()))
	// the node dies mid-turn: the lease lapses with the turn open
	later := T0().Add(ttl)
	assert.False(t, domain.Receiving(read(), later), "after a crash, before the resume")
	c, ok, err = s.ClaimAgent(ctx, f.one.ID, nodeB, ttl, later)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotEmpty(t, c.Resume)
	assert.True(t, domain.Receiving(read(), later), "the resume")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, later))
	assert.False(t, domain.Receiving(read(), later), "the resumed turn's final step")
	assert.Equal(t, c.Agent.Epoch, read().FinalEpoch)
}
