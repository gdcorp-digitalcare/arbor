package coordtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A step committed with no live claim behind it is refused by every store
// (docs/bugs.md, the mutation sweep's triage of domain/agentstate.go): epoch
// 0 (no node ever claimed the actor) and a released claim (empty lease
// holder) at any epoch. A lapsed lease that still names its holder is not
// refused here: the lapsed-lease rule is the runtime's (docs/wake-path.md).
var epochZeroScenarios = map[string]func(*testing.T, StepsStore){
	"ACommitAtEpochZeroIsRefused":                    testACommitAtEpochZeroIsRefused,
	"ACommitAfterTheClaimIsReleasedIsRefused":        testACommitAfterTheClaimIsReleasedIsRefused,
	"ACommitUnderALapsedLeaseIsNotTheStoresToRefuse": testACommitUnderALapsedLeaseIsAccepted,
}

// testACommitAtEpochZeroIsRefused: an actor no node has claimed is at epoch
// 0 with no lease; a step committed at epoch 0 on it is refused as a
// conflict and writes nothing.
func testACommitAtEpochZeroIsRefused(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	before, err := s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	require.Zero(t, before.Epoch, "never claimed")

	err = s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: 0, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), State: raw(`{"written":true}`), Status: domain.AgentRunning, Done: true}}, T0())
	require.Error(t, err, "a commit with no claim behind it")
	assert.True(t, domain.CodeOf(err) == domain.CodeStaleEpoch, "%v", err)

	after, err := s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.JSONEq(t, string(before.State), string(after.State), "nothing written")
	steps, err := s.LoadSteps(ctx, f.one.ID, 0)
	require.NoError(t, err)
	assert.Empty(t, steps)
}

// testACommitAfterTheClaimIsReleasedIsRefused: the claim at epoch 1 is
// released (the lease holder is empty, the epoch stays 1); a step committed
// at epoch 1 is refused as a conflict and writes nothing.
func testACommitAfterTheClaimIsReleasedIsRefused(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch))
	before, err := s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	require.Empty(t, before.LeaseHolder)

	err = s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), State: raw(`{"written":true}`), Status: domain.AgentRunning, Done: true}}, T0())
	require.Error(t, err, "a commit with its claim released")
	assert.True(t, domain.CodeOf(err) == domain.CodeStaleEpoch, "%v", err)

	after, err := s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.JSONEq(t, string(before.State), string(after.State), "nothing written")
	steps, err := s.LoadSteps(ctx, f.one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	assert.Empty(t, steps)
}

// testACommitUnderALapsedLeaseIsAccepted pins the line the store does not
// cross: a lease past its expiry that still names its holder is the
// runtime's to judge (docs/wake-path.md), so the commit lands.
func testACommitUnderALapsedLeaseIsAccepted(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	later := T0().Add(ttl * 10)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), State: raw(`{"written":true}`), Status: domain.AgentRunning, Done: true}}, later))
}
