package coordtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A claim after a release takes a higher epoch (docs/tasks.md K-3), the
// common path the epoch fence rests on: usecase's newestTurns reads an
// actor's turns in the order of their epochs, so a claim's epoch must be
// past every one before it, whether the last holder released after a step or
// gave the lease back idle (a hibernate) and a message woke it. The release
// itself keeps the epoch (RenewAndReleaseLeases); the next claim moves it.
var epochAfterReleaseScenarios = map[string]func(*testing.T, ClaimsStore){
	"ClaimAgentAfterAReleaseTakesAHigherEpoch":       testClaimAgentAfterARelease,
	"ClaimDueAfterAReleaseTakesAHigherEpoch":         testClaimDueAfterARelease,
	"AClaimAfterAHibernateAndAWakeTakesAHigherEpoch": testClaimAfterHibernateAndWake,
}

func testClaimAgentAfterARelease(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	last := int64(0)
	for i, node := range []string{nodeA, nodeB, nodeA, nodeB} {
		c, ok, err := s.ClaimAgent(ctx, f.one.ID, node, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok, "claim %d: the lease was released", i)
		assert.Greater(t, c.Agent.Epoch, last, "claim %d is past the released epoch", i)
		last = c.Agent.Epoch
		require.NoError(t, s.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch))
		a, err := s.GetAgent(ctx, f.one.ID)
		require.NoError(t, err)
		require.Equal(t, last, a.Epoch, "the release kept the epoch")
	}
}

func testClaimDueAfterARelease(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	last := map[string]int64{}
	for round := 0; round < 3; round++ {
		if round > 0 {
			for _, a := range []domain.Agent{f.one, f.two} {
				_, _, err := s.InsertMessage(ctx, userMsg(f, a, "again", T0()), T0())
				require.NoError(t, err)
			}
		}
		claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, T0())
		require.NoError(t, err)
		require.Len(t, claims, 2, "round %d", round)
		for _, c := range claims {
			assert.Greater(t, c.Agent.Epoch, last[c.Agent.ID], "round %d: %s is claimed past its released epoch", round, c.Agent.ID)
			last[c.Agent.ID] = c.Agent.Epoch
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: c.Agent.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
				Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentRunning, Done: true}}, T0()))
			require.NoError(t, s.ReleaseLease(ctx, c.Agent.ID, c.Agent.Epoch))
		}
	}
}

// testClaimAfterHibernateAndWake: an actor's lease is given back with no
// step in between (what a node does with an idle resident), and the next
// message that wakes it is claimed at a higher epoch, by the same node and
// by another.
func testClaimAfterHibernateAndWake(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	require.EqualValues(t, 1, one.Epoch)
	last := one.Epoch
	for i, node := range []string{nodeA, nodeB, nodeA} {
		_, _, err := s.InsertMessage(ctx, userMsg(f, one, "wake", T0()), T0())
		require.NoError(t, err)
		claims, err := s.ClaimDue(ctx, node, ttl, 10, T0())
		require.NoError(t, err)
		var c *domain.Claim
		for j := range claims {
			if claims[j].Agent.ID == one.ID {
				c = &claims[j]
			}
		}
		require.NotNil(t, c, "wake %d claims the actor", i)
		assert.Greater(t, c.Agent.Epoch, last, "wake %d", i)
		last = c.Agent.Epoch
		// hibernate: the lease goes back with nothing committed
		require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
		for _, o := range claims {
			if o.Agent.ID != one.ID {
				require.NoError(t, s.ReleaseLease(ctx, o.Agent.ID, o.Agent.Epoch))
			}
		}
	}
}
