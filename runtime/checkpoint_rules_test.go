package runtime

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The rules a checkpoint keeps once something has ended its turn's ability
// to commit (docs/model.md §2.4): a failed checkpoint commit ends the turn
// as a failed commit does, whatever the behavior does with the error; every
// later checkpoint is refused without reaching the store; a turn the
// watchdog aborted, or a stop cut, refuses them too. Each records only what
// a behavior or the ledger can see.

// checkpointsOnce has step 1 run fn once, before its scripted output.
func checkpointsOnce(h *harness, fn func(ctx context.Context, tc domain.Activation)) {
	var once sync.Once
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			once.Do(func() { fn(ctx, tc) })
			return nil
		}
	})
}

// A checkpoint whose commit fails ends the turn as that failure says even
// when the behavior swallows the error and returns a final step: the final
// step is never committed, and under retry the turn writes its crash
// marker.
func TestAFailedCheckpointEndsTheTurnWhenTheBehaviorIgnoresIt(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	var errs []error
	checkpointsOnce(h, func(ctx context.Context, tc domain.Activation) {
		h.coord.FailNextCommit(errInjected)
		errs = append(errs, tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool"}]`)}, domain.CheckpointOpts{Call: true}))
		// a second checkpoint is refused with the same failure, never tried:
		// no fault is armed for it, so a commit would land
		errs = append(errs, tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool","n":2}]`)}, domain.CheckpointOpts{Call: true}))
	})
	h.beh.script(f.root.ID, reply("done anyway"))
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndCrash), end.Outcome, "the failed checkpoint ends the turn")
	require.Len(t, errs, 2)
	assert.ErrorIs(t, errs[0], errInjected)
	assert.ErrorIs(t, errs[1], errInjected, "the checkpoint after a failed one is refused with its failure")
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "only the crash marker: neither the refused checkpoint nor the final step committed")
	assert.False(t, st[0].Final)
	assert.Equal(t, domain.TurnEndCrash, h.crashOf(st[0]).Reason)
	assert.Empty(t, st[0].Processed, "the batch is left for the retry")
}

// A checkpoint after the watchdog aborted the turn is refused as the turn's
// end, never committed, and the turn still ends as the watchdog's.
func TestACheckpointAfterTheWatchdogAbortIsRefused(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true }) // the step ignores its context
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	h.clock.Advance(stall)
	h.timers.Fire()
	recv(t, c1.Ctx.Done(), "the watchdog aborted the turn")
	err := tc.Checkpoint(c1.Ctx, domain.Step{Recorded: raw(`[{"role":"tool"}]`)}, domain.CheckpointOpts{Call: true})
	assert.True(t, domain.HasCode(err, domain.CodeTurnFinal), "refused as the turn's end: %v", err)
	close(c1.Release)
	assert.Equal(t, ended(domain.TurnEndWatchdog), recv(t, h.turnEnds, "turn end").Outcome)
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "the watchdog's marker alone")
	assert.Equal(t, domain.TurnEndWatchdog, h.crashOf(st[0]).Reason)
}

// After a checkpoint's commit reached a stop, a checkpoint the commit
// policy would decline is refused too: nothing after the crossing commit
// rides with anything.
func TestADeclinedCheckpointAfterAStopIsRefused(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.CommitPolicy = CommitOnEffect })
	f := h.createForestWith(forestOpts{caps: stopAt(100)})
	h.bootDirect(f)
	h.start()
	var crossing, declined error
	checkpointsOnce(h, func(ctx context.Context, tc domain.Activation) {
		crossing = tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[1]`), Meter: domain.Meter{domain.CounterCostMicros: 120}}, domain.CheckpointOpts{Call: true})
		declined = tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[2]`)})
	})
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndStopped), recv(t, h.turnEnds, "turn end").Outcome)
	assert.True(t, domain.HasCode(crossing, domain.CodeTurnFinal), "%v", crossing)
	assert.True(t, domain.HasCode(declined, domain.CodeTurnFinal), "a declined checkpoint after the stop is refused: %v", declined)
	require.Len(t, h.steps(f.root.ID, 2), 1, "the crossing commit alone")
}

// A checkpoint that commits moves the step in flight: the behavior reads
// the next step's number at once, and the step it then returns commits
// under that number.
func TestACommittedCheckpointMovesTheStepNumber(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	var before, after int
	var cpErr error
	checkpointsOnce(h, func(ctx context.Context, tc domain.Activation) {
		before = tc.StepNumber()
		cpErr = tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool"}]`)}, domain.CheckpointOpts{Call: true})
		after = tc.StepNumber()
	})
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	require.NoError(t, cpErr)
	assert.Equal(t, 1, before)
	assert.Equal(t, 2, after, "the committed checkpoint was step 1; the behavior is now in step 2")
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 2)
	assert.True(t, st[1].Final)
}

// A checkpoint that changes nothing but the actor's projection commits
// under every policy, as a change of state does: a reader of the
// projection must find it whether or not the turn reaches its next commit.
func TestAProjectionCheckpointCommitsUnderTheOnEffectPolicy(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.CommitPolicy = CommitOnEffect })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	err := tc.Checkpoint(c1.Ctx, domain.Step{Recorded: raw(`[]`), Projection: raw(`{"title":"draft"}`)})
	rows := len(h.steps(f.root.ID, 2)) // read while the step is still in flight
	projection := string(h.agent(f.root.ID).Projection)
	close(c1.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	require.NoError(t, err)
	assert.Equal(t, 1, rows, "committed at the checkpoint, not declined")
	assert.JSONEq(t, `{"title":"draft"}`, projection)
}

// A declined checkpoint's single note rides with the next commit, as its
// entries do.
func TestADeclinedCheckpointsOneNoteRidesWithTheNextCommit(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.CommitPolicy = CommitOnEffect })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	note := domain.Note{Type: "loop.declined", Body: raw(`{"n":1}`)}
	var cpErr error
	checkpointsOnce(h, func(ctx context.Context, tc domain.Activation) {
		cpErr = tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool"}]`), Notes: []domain.Note{note}})
	})
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	require.NoError(t, cpErr)
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "the policy declined the checkpoint")
	var types []string
	for _, n := range st[0].Notes {
		types = append(types, n.Type)
	}
	assert.Contains(t, types, "loop.declined", "the declined checkpoint's note is on the committed step")
}
