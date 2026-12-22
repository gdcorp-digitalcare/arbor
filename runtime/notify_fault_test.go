package runtime

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Failure mode: NOTIFY lost. The memory store drops every work notice
// (DropWorkNotices); the message is committed as usual. Nothing claims
// the agent until the poll tick, which finds the due work: the turn runs,
// one poll interval late, and nothing is lost.
func TestLostNoticeTheNextPollFindsTheWork(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.coord.DropWorkNotices(-1)
	h.start()
	h.beh.script(f.root.ID, reply("hello"))
	seq := h.post(f, "hi", h.clock.Now())

	assert.Equal(t, 0, h.node.Residents(), "no notice, no claim")
	assert.Empty(t, h.agent(f.root.ID).LeaseHolder)

	h.clock.Advance(h.cfg.PollInterval)
	h.node.Kick() // the poll tick, run synchronously
	tc := recv(t, h.beh.started, "the poll's claim starts the turn")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, seq, tc.Batch[0].Seq)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 1)
	assert.Equal(t, []int64{seq}, st[0].Processed)
}
