package runtime

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
)

// A delta written in a turn carries the turn's epoch as a decimal string
// (deltaSink): "10" at epoch ten, where a base 9 writing reads "11" and a
// base 11 one "a"; at epochs one to eight every base writes the same digit.
// The actor is brought to epoch nine through the store (a claim, a commit
// and a release per epoch) before the node runs its turn at epoch ten.
func TestADeltaCarriesTheEpochInDecimalFromEpochTen(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	ctx := context.Background()
	for h.agent(f.root.ID).Epoch < 9 {
		h.post(f, "earlier", h.clock.Now())
		c, ok, err := h.store.ClaimAgent(ctx, f.root.ID, nodeA, ttl, h.clock.Now())
		require.NoError(t, err)
		require.True(t, ok)
		var consumed []int64
		for _, m := range c.Due {
			consumed = append(consumed, m.Seq)
		}
		require.NoError(t, coordtest.CommitStamped(ctx, h.store, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: consumed, Status: domain.AgentRunning, Done: true}}, h.clock.Now()))
		require.NoError(t, h.store.ReleaseLease(ctx, f.root.ID, c.Agent.Epoch))
	}
	require.Equal(t, int64(9), h.agent(f.root.ID).Epoch)
	h.start()

	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, _ int) error {
			tc.Deltas.Delta(ctx, "tick")
			tc.Deltas.ToolProgress(ctx, domain.ToolProgress{CallID: "c1", Tool: "search", Text: "working"})
			return nil
		}
	})
	h.post(f, "now", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	require.Equal(t, int64(10), tc.Agent.Epoch)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	ds := h.stream(domain.DeltaStreamKey(f.session.ID, f.root.ID))
	require.Len(t, ds, 2)
	for _, e := range ds {
		assert.Equal(t, "10", e.Fields[domain.StreamFieldEpoch], "the epoch in decimal")
	}
}
