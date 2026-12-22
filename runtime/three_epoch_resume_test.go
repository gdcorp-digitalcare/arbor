package runtime

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
)

// A resumed epoch reads how the epoch before it ended from that epoch's own
// rows (endOf: the last step's epoch and step). Epoch one crashed before any
// step and its node wrote a marker at its step 1; epoch two resumed, committed
// its step 1 as progress, and lost its lease with no word. Epoch three is
// owed the record of epoch two's end (silentCrash: lease_lost, recorded
// resume), though epoch one's marker sits at the same step number: a read
// that took it for epoch two's end would write nothing.
func TestAThreeEpochResumeReadsOnlyItsOwnEpochsMarker(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	ctx := context.Background()

	seq := h.post(f, "one", h.clock.Now())
	c1, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c1.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c1.Agent.Epoch, Step: 1, Node: nodeB,
		Out: domain.Step{Recorded: raw(`[]`), Send: crashMarker(c1.Agent.Epoch, 1)}}, h.clock.Now()))
	h.clock.Advance(ttl + 1)

	c2, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, c1.Agent.Epoch+1, c2.Agent.Epoch)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c2.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c2.Agent.Epoch, Step: 1, Node: nodeB,
		Out: domain.Step{Recorded: raw(`[{"partial":true}]`), Consumed: []int64{seq}}}, h.clock.Now()))
	h.clock.Advance(ttl + 1)

	h.start()
	h.post(f, "two", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	require.Equal(t, c2.Agent.Epoch+1, tc.Agent.Epoch)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	var resumed []domain.TurnCrashedPayload
	for _, p := range h.turnCrashedRows(f.session.ID) {
		if p.Recorded == domain.CrashRecordedResume {
			resumed = append(resumed, p)
		}
	}
	require.Len(t, resumed, 1, "the resumed epoch is owed one record of how epoch two ended")
	assert.Equal(t, domain.TurnCrashedPayload{Epoch: c2.Agent.Epoch, Step: 1, Reason: domain.TurnEndLeaseLost, Recorded: domain.CrashRecordedResume}, resumed[0])
}
