package runtime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A host operation the behavior started may outlive the step that ended: its
// goroutine reaches Checkpoint after the behavior returned. Once the turn has
// begun its end (the step error's crash marker, the watchdog's, the
// shutdown's), nothing from the behavior's side commits: the checkpoint is
// refused, and the marker is the last row of the epoch.

// lateCheckpoint starts a goroutine that checkpoints (a recorded call, which
// always commits) as the turn's first commit after this call begins, which is
// the end's own: it is released from inside the store's commit of that end, so
// it races it. The returned channel yields its result.
func lateCheckpoint(h *harness, tc domain.Activation) <-chan error {
	gate := make(chan struct{})
	var once sync.Once
	h.coord.FailCommitWhen(func(domain.StepCommit) bool {
		once.Do(func() { close(gate) })
		return false // never fails it: the commit is only observed
	}, nil)
	late := make(chan error, 1)
	go func() {
		<-gate
		late <- tc.Checkpoint(context.Background(), domain.Step{Recorded: raw(`[{"role":"tool","late":true}]`)}, domain.CheckpointOpts{Call: true})
	}()
	return late
}

func assertOnlyTheMarker(t *testing.T, h *harness, f forest, epoch int64, late <-chan error, reason string) {
	t.Helper()
	err := recv(t, late, "the late checkpoint's answer")
	assert.True(t, domain.HasCode(err, domain.CodeTurnFinal), "the late checkpoint is refused as the turn's end: %v", err)
	st := h.steps(f.root.ID, epoch)
	require.Len(t, st, 1, "nothing but the end's marker is on the ledger")
	assert.Equal(t, reason, h.crashOf(st[0]).Reason)
}

func TestACheckpointDuringAStepErrorsEndIsRefused(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true; b.fail = errors.New("the step failed") })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	late := lateCheckpoint(h, tc)
	close(c1.Release)
	recv(t, h.turnEnds, "turn end")
	assertOnlyTheMarker(t, h, f, tc.Agent.Epoch, late, domain.TurnEndCrash)
}

func TestACheckpointDuringTheWatchdogsEndIsRefused(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	h.clock.Advance(stall)
	h.timers.Fire()
	recv(t, c1.Ctx.Done(), "the watchdog aborted the turn")
	late := lateCheckpoint(h, tc)
	close(c1.Release)
	recv(t, h.turnEnds, "turn end")
	assertOnlyTheMarker(t, h, f, tc.Agent.Epoch, late, domain.TurnEndWatchdog)
}

func TestACheckpointDuringTheShutdownsEndIsRefused(t *testing.T) {
	h, _ := newReleaseHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true; b.fail = context.Canceled })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	// the step commits once before the shutdown, so the shutdown records its
	// end with a marker (an epoch that committed nothing leaves none)
	require.NoError(t, tc.Checkpoint(context.Background(), domain.Step{Recorded: raw(`[{"role":"tool","early":true}]`)}, domain.CheckpointOpts{Call: true}))
	h.cancel()
	recv(t, c1.Ctx.Done(), "shutdown cancels the turn")
	late := lateCheckpoint(h, tc)
	close(c1.Release)
	recv(t, h.turnEnds, "turn end")
	err := recv(t, late, "the late checkpoint's answer")
	assert.True(t, domain.HasCode(err, domain.CodeTurnFinal), "the late checkpoint is refused as the turn's end: %v", err)
	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 2, "the step's own checkpoint, then the shutdown's marker, and nothing after it")
	assert.Equal(t, domain.TurnEndShutdown, h.crashOf(st[1]).Reason)
}

// Once the behavior has returned, nothing it left running is taken: a
// checkpoint the commit policy would only stage is refused like one it would
// commit, and Drain hands nothing more to a straggler.
func TestASealedTurnRefusesAStagedCheckpointAndDrainsNothing(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true; b.fail = errors.New("the step failed") })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	close(c1.Release)
	recv(t, h.turnEnds, "turn end")
	// a model response with no effects: the policy would stage it, not commit it
	err := tc.Checkpoint(context.Background(), domain.Step{Recorded: raw(`[{"role":"assistant","late":true}]`)}, domain.CheckpointOpts{ModelResponse: true})
	assert.True(t, domain.HasCode(err, domain.CodeTurnFinal), "a staged checkpoint after the end is refused, not dropped as success: %v", err)
	// the message that follows may start another turn (so may the failed
	// step's retry): ungated and no longer failing, it ends on its own and
	// the node stops, where a gated one would wait for a release nobody gives
	h.beh.set(func(b *fakeBehavior) { b.gated = false; b.fail = nil })
	h.post(f, "later", h.clock.Now())
	assert.Empty(t, tc.Drain(context.Background()), "a straggler drains nothing after the turn's end")
}

// pausePolicy is DefaultPolicy whose first ShouldClaim after arm pauses until
// released and then admits; every later one declines. The first is a
// straggler's mid-turn merge caught between its read of the inbox and its
// take; the later ones are the runtime's own merges, which leave the message
// alone.
type pausePolicy struct {
	DefaultPolicy
	armed   atomic.Bool
	calls   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (p *pausePolicy) ShouldClaim(a domain.Agent, cfg domain.WakeConfig, due, inbox []domain.Message, now time.Time) bool {
	if !p.armed.Load() {
		return p.DefaultPolicy.ShouldClaim(a, cfg, due, inbox, now)
	}
	if p.calls.Add(1) == 1 {
		close(p.entered)
		<-p.release
		return true
	}
	return false
}

// A straggler of step 1 that is between reading the inbox and taking what it
// read when step 1 ends and step 2 begins must take nothing: what it marks
// consumed would be committed by step 2 as processed though no model saw it.
func TestAStragglersDrainTakesNothingIntoTheNextStep(t *testing.T) {
	p := &pausePolicy{entered: make(chan struct{}), release: make(chan struct{})}
	h := newHarnessDeps(t, nil, func(d *Deps) { d.Policy = p })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`)}, domain.Step{Recorded: raw(`[]`), Done: true})
	h.post(f, "one", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	late := h.post(f, "late", h.clock.Now())
	p.armed.Store(true)
	got := make(chan []domain.Message, 1)
	go func() { got <- tc.Drain(context.Background()) }()
	recv(t, p.entered, "the straggler read the inbox")
	close(c1.Release)
	c2 := recv(t, h.beh.steps, "step 2")
	close(p.release)
	assert.Empty(t, recv(t, got, "the straggler's drain"), "a straggler of an earlier step takes nothing")
	close(c2.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	for _, st := range h.steps(f.root.ID, tc.Agent.Epoch) {
		assert.NotContains(t, st.Processed, late, "no step commits a message its model never saw")
	}
	assert.True(t, isPending(h.inbox(f.root.ID), late), "the message stays in the inbox")
}

// A checkpoint refused because the turn was sealed meters nothing: a seal that
// lands after the checkpoint began, before it took the turn's lock, leaves the
// activation's MeterView as it was.
func TestARefusedLateCheckpointLeavesTheMeterViewAlone(t *testing.T) {
	for _, tc := range []struct {
		name string
		step domain.Step
		opts domain.CheckpointOpts
	}{
		{"staged", domain.Step{Recorded: raw(`[{"role":"assistant","late":true}]`), Meter: domain.Meter{domain.CounterCostMicros: 70}}, domain.CheckpointOpts{ModelResponse: true}},
		{"committing", domain.Step{Recorded: raw(`[{"role":"tool","late":true}]`), Meter: domain.Meter{domain.CounterCostMicros: 70}}, domain.CheckpointOpts{Call: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			f := h.createForest(nil)
			h.bootDirect(f)
			h.start()
			h.beh.set(func(b *fakeBehavior) { b.gated = true })
			h.post(f, "hi", h.clock.Now())
			act := recv(t, h.beh.started, "Receive")
			c1 := recv(t, h.beh.steps, "step 1")
			entered, proceed := make(chan struct{}), make(chan struct{})
			h.node.hooks.checkpointing = func() { close(entered); <-proceed }
			before := act.Meter.Spent(domain.CapActor, domain.CounterCostMicros)
			late := make(chan error, 1)
			go func() { late <- act.Checkpoint(context.Background(), tc.step, tc.opts) }()
			recv(t, entered, "the late checkpoint began")
			close(c1.Release) // the behavior returns: the turn is sealed (and then ends)
			recv(t, h.turnEnds, "turn end")
			close(proceed)
			err := recv(t, late, "the late checkpoint's answer")
			assert.True(t, domain.HasCode(err, domain.CodeTurnFinal), "refused as the turn's end: %v", err)
			assert.Equal(t, before, act.Meter.Spent(domain.CapActor, domain.CounterCostMicros), "a refused checkpoint meters nothing")
		})
	}
}
