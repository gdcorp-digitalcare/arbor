package runtime

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A stop cap the turn's commits add to but do not reach does not cut the
// turn: after each such commit the node reads the actor back (metered), and
// only a row the kernel held at this epoch ends the turn. A turn under a
// stop cap far from its threshold runs every step to its final one.
func TestAStopCapNotReachedLetsTheTurnRunToItsEnd(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{caps: stopAt(1000)})
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[1]`), Meter: domain.Meter{domain.CounterCostMicros: 10}},
		domain.Step{Recorded: raw(`[2]`), Meter: domain.Meter{domain.CounterCostMicros: 10}, Done: true},
	)
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	require.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome, "a cap not reached does not cut the turn")
	recv(t, h.beh.steps, "step 2")
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 2)
	assert.True(t, st[1].Final)
	assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status, "not held")
}

// receiveCheckpointer is a behavior whose Receive checkpoints (with what
// in) and goes on as if the checkpoint had not been refused: it returns a
// turn without an error. Every Step it is asked for is reported on steps.
type receiveCheckpointer struct {
	in    domain.Step
	err   chan error
	steps chan int
}

func (b *receiveCheckpointer) Receive(ctx context.Context, tc domain.Activation) (domain.Turn, error) {
	b.err <- tc.Checkpoint(ctx, b.in, domain.CheckpointOpts{Call: true})
	return receiveCheckpointerTurn{b: b, tc: tc}, nil
}

type receiveCheckpointerTurn struct {
	b  *receiveCheckpointer
	tc domain.Activation
}

func (t receiveCheckpointerTurn) Step(context.Context, []domain.Message) (domain.Step, error) {
	t.b.steps <- t.tc.StepNumber()
	return domain.Step{Recorded: raw(`[]`), Done: true}, nil
}

// A checkpoint inside Receive that reaches a stop cuts the turn there, even
// when the behavior ignores the refusal and returns a turn: no step runs
// after the crossing commit, the turn stays unfinished and the actor held.
func TestACheckpointInReceiveThatReachesAStopCutsTheTurnBeforeAnyStep(t *testing.T) {
	b := &receiveCheckpointer{
		in:    domain.Step{Recorded: raw(`[{"role":"assistant"}]`), Meter: domain.Meter{domain.CounterCostMicros: 120}},
		err:   make(chan error, 4),
		steps: make(chan int, 4),
	}
	h := newHarnessDeps(t, nil, func(d *Deps) { d.Behavior = b })
	f := h.createForestWith(forestOpts{caps: stopAt(100)})
	h.bootDirect(f)
	h.start()
	h.post(f, "go", h.clock.Now())
	err := recv(t, b.err, "the checkpoint in Receive")
	assert.True(t, domain.HasCode(err, domain.CodeTurnFinal), "the checkpoint is told the turn is cut: %v", err)
	assert.Equal(t, ended(domain.TurnEndStopped), recv(t, h.turnEnds, "turn end").Outcome)
	select {
	case n := <-b.steps:
		t.Fatalf("step %d ran after the stop", n)
	default:
	}
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "the crossing checkpoint is the turn's last commit")
	assert.False(t, st[0].Final)
	assert.Equal(t, domain.AgentParked, h.agent(f.root.ID).Status, "held by the kernel")
}

// The activation's meter view holds the actor's ancestors' subtree sums and
// caps as read at the claim: a child whose parent's allowance is spent is
// refused a model call before it makes one.
func TestAChildsMeterViewSeesItsParentsAllowance(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.ClaimDelayBase = time.Hour })
	f := h.createForestWith(forestOpts{caps: []domain.Cap{domain.AllowanceCap(100)}})
	h.bootDirect(f)
	h.start()
	child := domain.Agent{
		ID: id("child"), SessionID: f.session.ID, ParentID: f.root.ID, DefinitionURN: "care:worker:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(zeroWake)}, State: raw(`{}`),
		MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0,
	}
	boot := domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: child.ID, FromAgent: f.root.ID,
		Kind: domain.KindBoot, Payload: raw(`{}`)}
	var allows error
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(_ context.Context, tc domain.Activation, _ int) error {
			if tc.Agent.ID == child.ID {
				allows = tc.Meter.Allows(domain.CounterCostMicros)
			}
			return nil
		}
	})
	// the parent spends its whole allowance in the step that spawns the child
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Meter: domain.Meter{domain.CounterCostMicros: 100},
		Send: []domain.Send{domain.SpawnSend(child, boot)}, Done: true})
	h.beh.script(child.ID, domain.Step{Recorded: raw(`[]`), Status: domain.AgentRunning, Done: true})
	h.post(f, "spawn", h.clock.Now())
	recv(t, h.beh.started, "parent Receive")
	recv(t, h.beh.steps, "parent step")
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "parent turn").Outcome)
	tc := recv(t, h.beh.started, "child Receive")
	require.Equal(t, child.ID, tc.Agent.ID)
	recv(t, h.beh.steps, "child step")
	assert.Equal(t, exitFinal, h.turnEndOf(child.ID, "child turn").Outcome)
	assert.True(t, domain.HasCode(allows, domain.CodeCapRefused), "the parent's spent allowance refuses the child's call: %v", allows)
}
