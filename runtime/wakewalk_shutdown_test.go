package runtime

import (
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A turn held in the behavior past its node's shutdown, by a behavior that
// ignores its cancelled context, overlaps the next holder's turn once the
// lease has run out: the same stated residue as the lapse's (docs/wake-path.md
// §2), judged narrowly (wpResidue): the shutdown cancelled the turn's context
// before the other node's turn entered, the old turn committed nothing, and
// the entering turn is of a later epoch. The ordering is pinned so that the
// acceptance is exercised: the walk's checks pass, the overlap is seen and is
// the shutdown's, the old epoch's commit is refused by the epoch fence (the
// turn ends stale, no step), and the other node's turn commits.
func TestAShutdownTurnHeldInTheBehaviorOverlapsTheNextHoldersAsTheResidue(t *testing.T) {
	steps := []wkStep{
		{Kind: wpWatchLost},                       // no notice reaches either node: the polls decide who claims
		{Kind: "hold", Actor: 0, Point: wpInTurn}, // the first turn is held in the behavior
		{Kind: wpMsg, Actor: 0},                   // its notice is lost with the watches
		{Kind: wpPollTick, Node: nodeA},           // node-a claims at epoch 2 and enters the behavior
		{Kind: wpShutdown, Node: nodeA},           // its context is cancelled; the gate ignores it
		{Kind: wpRenewalsLapse, Node: nodeB},      // the lease's TTL passes
		{Kind: wpOwnTimerDue, Actor: 1},           // and a little more
		{Kind: wpPollTick, Node: nodeB},           // node-b claims at epoch 3 and enters the behavior
	}
	synctest.Test(t, func(t *testing.T) {
		w := newWalkOf(t, 1, steps)
		fails := w.run()
		assert.Empty(t, fails)

		w.beh.mu.Lock()
		overlaps := append([]wpOverlap(nil), w.beh.overlaps...)
		violations := append([]string(nil), w.beh.violations...)
		w.beh.mu.Unlock()
		assert.Empty(t, violations)
		require.NotEmpty(t, overlaps, "the other node's turn entered beside the shut-down one")
		ov := overlaps[0]
		assert.Equal(t, []int64{2}, ov.earlier)
		assert.Equal(t, []string{nodeA}, ov.nodes)
		assert.Equal(t, []bool{true}, ov.shutdown, "told to stop by the shutdown, before the entry")
		assert.Equal(t, int64(3), ov.epoch)
		assert.Equal(t, nodeB, ov.node)

		id := w.f[0].root.ID
		assert.Empty(t, w.h.steps(id, 2), "the old epoch committed nothing: its commit is refused")
		var exits []string
		for _, ne := range w.nodes[0].rec.of(domain.NodeEventTurnFinal) {
			if ne.Fields[agentKey] == id {
				exits = append(exits, ne.Fields[domain.NodeFieldExit])
			}
		}
		assert.Equal(t, []string{domain.TurnEndStale}, exits, "the epoch fence refused the old turn's commit")
		assert.NotEmpty(t, w.h.steps(id, 3), "the other node's turn committed")
		w.gate.letAll()
		w.stop()
	})
}
