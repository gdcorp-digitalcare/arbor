package runtime

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// stopAt is an actor cap on cost_micros that stops at micros.
func stopAt(micros int64) []domain.Cap {
	return []domain.Cap{{Counter: domain.CounterCostMicros, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: micros, Action: domain.CapStop}}}}
}

// A stop threshold (docs/2026-10-04-design-kernel.md §7): the kernel commits the
// crossing step and holds the agent; that commit is the cut: no further
// step runs, nothing else is written (the turn stays unfinished), the node
// lets go of the agent, and the parent hears cap_reached through its
// binding.
func TestStopEndsTheTurnAfterTheCrossingStep(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{child: true, caps: stopAt(100)})
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[1]`), Meter: domain.Meter{domain.CounterCostMicros: 150}},
		domain.Step{Recorded: raw(`[2]`), Done: true},
	)
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndStopped), recv(t, h.turnEnds, "turn end").Outcome)
	select {
	case c := <-h.beh.steps:
		t.Fatalf("the behavior ran step %d after the stop", c.Step)
	default:
	}
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "the crossing commit is the turn's last")
	assert.EqualValues(t, 150, st[0].Meter.Get(domain.CounterCostMicros), "the crossing step is committed")
	assert.False(t, st[0].Final, "the turn stays unfinished")
	assert.Equal(t, domain.AgentParked, h.agent(f.root.ID).Status, "held")
	assert.Empty(t, h.agent(f.root.ID).LeaseHolder, "the node let go")
	var reached []domain.CapReached
	for _, m := range h.inbox(f.parent.ID) {
		if r, ok := domain.CapReachedOf(m.Payload); ok && string(m.Kind) == domain.TypeCapReached {
			reached = append(reached, r)
		}
	}
	require.Len(t, reached, 1, "the parent hears")
	assert.Equal(t, domain.CapStop, reached[0].Action)
}

// A checkpoint that reaches a stop commits and tells the behavior the turn
// is over (its error ends the step); the runtime ends the turn there, cut,
// instead of treating the error as a crash.
func TestACheckpointThatReachesAStopEndsTheTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{caps: stopAt(100)})
	h.bootDirect(f)
	h.start()
	var checkpointErr error
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			checkpointErr = tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"assistant"}]`), Meter: domain.Meter{domain.CounterCostMicros: 120}}, domain.CheckpointOpts{Call: true})
			return checkpointErr
		}
	})
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndStopped), recv(t, h.turnEnds, "turn end").Outcome, "not a crash")
	require.Error(t, checkpointErr)
	assert.True(t, domain.HasCode(checkpointErr, domain.CodeTurnFinal), "%v", checkpointErr)
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	assert.False(t, st[0].Final)
	assert.Empty(t, h.turnCrashedRows(f.session.ID), "no crash is recorded")
	assert.Equal(t, domain.AgentParked, h.agent(f.root.ID).Status)
	assert.Zero(t, h.agent(f.root.ID).FailedTurns, "a stop is not a failure")
}

// The activation's meter view is the kernel's at the claim: a refuse the
// sums reached refuses a call declaring the counter before it runs.
func TestTheActivationSeesItsMeter(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{caps: []domain.Cap{domain.AllowanceCap(100)}})
	h.bootDirect(f)
	h.start()
	var allowed []error
	var spent []int64
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			allowed = append(allowed, tc.Meter.Allows(domain.ModelCounters()...))
			spent = append(spent, tc.Meter.Spent(domain.CapSubtree, domain.CounterCostMicros))
			return nil
		}
	})
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Meter: domain.Meter{domain.CounterCostMicros: 100}, Done: true})
	h.post(f, "one", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	h.post(f, "two", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	require.Len(t, allowed, 2)
	assert.NoError(t, allowed[0])
	assert.True(t, domain.HasCode(allowed[1], domain.CodeCapRefused), "the allowance is spent: %v", allowed[1])
	assert.Equal(t, []int64{0, 100}, spent)
}
