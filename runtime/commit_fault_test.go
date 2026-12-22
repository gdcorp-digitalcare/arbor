package runtime

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Failure mode: a commit failing on the Nth step, here the third of four
// checkpoints (a non-final step mid-turn; FailCommitWhen matching the
// step number). The turn ends crashed with steps 1..N-1 standing and its
// crash marker in the Nth step's place (the record that counts it toward
// lifetime.max_retries); the next claim resumes from the last committed
// step and redoes only what was lost (checkpoints 3 and 4), never 1 and 2
// again.
func TestCommitFailingOnTheNthCheckpointResumesFromTheLastCommittedStep(t *testing.T) {
	for _, placing := range stores {
		t.Run(placing, func(t *testing.T) { commitFailingOnTheNthCheckpoint(t, placing) })
	}
}

func commitFailingOnTheNthCheckpoint(t *testing.T, placing string) {
	const n, total = 3, 4
	h := newHarnessOn(t, placing, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	done := map[string]int{} // checkpoint label -> times performed
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			for i := 1; i <= total; i++ {
				label := fmt.Sprintf("cp:%d", i)
				if journaled(unfinishedOf(t, tc), label) {
					continue
				}
				done[label]++
				if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`["` + label + `"]`)}, domain.CheckpointOpts{ModelResponse: true}); err != nil {
					return err
				}
			}
			return nil
		}
	})
	h.coord.FailCommitWhen(func(c domain.StepCommit) bool { return c.AgentID == f.root.ID && c.Step == n }, errInjected)
	seq := h.post(f, "work", h.clock.Now())

	first := recv(t, h.beh.started, "Receive")
	end := recv(t, h.turnEnds, "the turn whose third checkpoint failed")
	assert.Equal(t, ended(domain.TurnEndCrash), end.Outcome)
	committed := h.steps(f.root.ID, first.Agent.Epoch)
	require.Len(t, committed, n, "steps 1..N-1 stand; the Nth is the crash marker, its work lost")
	assert.JSONEq(t, `["cp:2"]`, string(committed[n-2].Entries))
	assert.JSONEq(t, `[]`, string(committed[n-1].Entries), "the marker carries none of the lost step's work")
	assert.Equal(t, domain.TurnEndCrash, h.crashOf(committed[n-1]).Reason, "the lost turn is on the record")
	assert.Equal(t, []int64{seq}, committed[0].Processed)
	assert.Empty(t, h.agent(f.root.ID).LeaseHolder, "the lease is released for the resume")

	h.clock.Advance(time.Second)
	h.node.Kick()
	resumed := recv(t, h.beh.started, "the resuming Receive")
	require.Len(t, unfinishedOf(t, resumed), n, "Resume is the committed steps, the marker last")
	assert.Empty(t, resumed.Batch)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the resumed turn").Outcome)

	redo := h.steps(f.root.ID, resumed.Agent.Epoch)
	require.Len(t, redo, total-n+2, "checkpoints N..total, then the final step")
	assert.JSONEq(t, `["cp:3"]`, string(redo[0].Entries))
	assert.JSONEq(t, `["cp:4"]`, string(redo[1].Entries))
	assert.True(t, redo[len(redo)-1].Final)
	assert.Equal(t, map[string]int{"cp:1": 1, "cp:2": 1, "cp:3": 2, "cp:4": 1}, done,
		"the lost checkpoint is redone once; the committed ones never; the one after it runs once")
	assert.NotContains(t, eventKinds(t, redo[0].Pos-1, h, f), domain.LedgerEventTurnCrashed, "the marker said it; the resume owes no record")
}
