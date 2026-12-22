package runtime

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An epoch this process claimed itself (a re-claim, a re-host) is its own:
// a stale commit of an older turn finds it and says nothing; and once the
// line is out it is not repeated until the next claim of the actor.
func TestAnEpochThisProcessClaimedIsNotASharedID(t *testing.T) {
	h := newHarness(t, nil)
	h.stopped = true // the node is never started
	f := h.createForest(nil)
	h.bootDirect(f)
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeA, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	r := &resident{id: f.root.ID, epoch: c.Agent.Epoch}
	r.mint(c.Agent.Epoch)
	h.node.mu.Lock()
	h.node.residents[r.id] = r
	h.node.mu.Unlock()
	logs := &lockedBuffer{}
	lg := slog.New(slog.NewTextHandler(logs, nil))
	tr := &turnRun{n: h.node, res: r, log: lg}

	tr.sharedNodeID(ctx, 1)
	assert.Empty(t, logs.String(), "the row's epoch is one this process minted")

	// another process claims under the same id: the epoch is not ours
	h.clock.Advance(ttl + 1)
	_, ok, err = h.coord.ClaimAgent(ctx, f.root.ID, nodeA, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	tr.sharedNodeID(ctx, 1)
	assert.Equal(t, 1, countOf(logs.String(), sharedIDLine))
	tr.sharedNodeID(ctx, 2)
	assert.Equal(t, 1, countOf(logs.String(), sharedIDLine), "once an episode")

	// this process claims it again: a new episode, and the epoch is ours
	h.node.mu.Lock()
	r.mint(r.epoch + 5)
	h.node.mu.Unlock()
	tr.sharedNodeID(ctx, 3)
	assert.Equal(t, 2, countOf(logs.String(), sharedIDLine), "the next claim starts an episode; the row's epoch is still not ours")

	// and the epoch this process then claims is its own: quiet
	h.node.mu.Lock()
	cur, _ := h.coord.GetAgent(ctx, r.id)
	r.mint(cur.Epoch)
	h.node.mu.Unlock()
	tr.sharedNodeID(ctx, 4)
	assert.Equal(t, 2, countOf(logs.String(), sharedIDLine))
}

func TestMintedEpochsAreBounded(t *testing.T) {
	r := &resident{}
	for e := int64(1); e <= 20; e++ {
		r.mint(e)
	}
	assert.Len(t, r.minted, maxMinted)
	assert.True(t, r.mintedEpoch(20))
	assert.False(t, r.mintedEpoch(1))
}
