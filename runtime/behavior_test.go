package runtime

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// stepCall is one Step invocation observed by a test. Release, when gating is
// on, must be closed by the test before the step returns.
type stepCall struct {
	AgentID string
	Epoch   int64
	Step    int
	Merged  []domain.Message
	Ctx     context.Context
	Release chan struct{}
}

// fakeBehavior returns scripted Steps per agent and reports every
// Receive and Step through channels so tests interleave deterministically.
type fakeBehavior struct {
	mu        sync.Mutex
	scripts   map[string][]domain.Step // per agent; consumed across turns
	fail      error                    // when set, Step returns it
	startFail error                    // when set, Receive returns it
	block     bool                     // when set, Step blocks on ctx.Done and returns ctx.Err()
	blockFrom int                      // when > 0, steps numbered >= blockFrom block like block
	gated     bool                     // when set, Step waits for Release before returning
	// before, when set, runs inside Step after gating and before the scripted
	// output is returned; its error is returned as the step's.
	before func(ctx context.Context, tc domain.Activation, step int) error

	started chan domain.Activation
	steps   chan stepCall
}

func newFakeBehavior() *fakeBehavior {
	return &fakeBehavior{
		scripts: map[string][]domain.Step{},
		started: make(chan domain.Activation, 64),
		steps:   make(chan stepCall, 64),
	}
}

func (b *fakeBehavior) script(agentID string, outs ...domain.Step) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scripts[agentID] = append(b.scripts[agentID], outs...)
}

func (b *fakeBehavior) set(fn func(b *fakeBehavior)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	fn(b)
}

func (b *fakeBehavior) next(agentID string) domain.Step {
	b.mu.Lock()
	defer b.mu.Unlock()
	if q := b.scripts[agentID]; len(q) > 0 {
		out := q[0]
		b.scripts[agentID] = q[1:]
		return out
	}
	// Default: one final step that replies.
	return domain.Step{Recorded: json.RawMessage(`[{"role":"assistant","text":"ok"}]`), Done: true}
}

func (b *fakeBehavior) Receive(_ context.Context, tc domain.Activation) (domain.Turn, error) {
	b.started <- tc
	b.mu.Lock()
	startFail := b.startFail
	b.mu.Unlock()
	if startFail != nil {
		return nil, startFail
	}
	return &fakeTurn{b: b, tc: tc}, nil
}

type fakeTurn struct {
	b  *fakeBehavior
	tc domain.Activation
}

func (t *fakeTurn) Step(ctx context.Context, merged []domain.Message) (domain.Step, error) {
	b := t.b
	step := t.tc.StepNumber()
	call := stepCall{AgentID: t.tc.Agent.ID, Epoch: t.tc.Agent.Epoch, Step: step, Merged: merged, Ctx: ctx, Release: make(chan struct{})}
	// what this step does is settled before the test hears of it: a test
	// that changes the settings once it has seen the step changes the next
	// step's, never this one's (read after the announcement, a slow machine
	// let a test's "ungate the next turn" ungate the step it had just seen)
	b.mu.Lock()
	fail, block, gated, before := b.fail, b.block, b.gated, b.before
	if b.blockFrom > 0 && step >= b.blockFrom {
		block = true
	}
	b.mu.Unlock()
	b.steps <- call
	if block {
		<-ctx.Done()
		return domain.Step{}, ctx.Err()
	}
	if gated {
		<-call.Release
	}
	if before != nil {
		if err := before(ctx, t.tc, step); err != nil {
			return domain.Step{}, err
		}
	}
	if fail != nil {
		return domain.Step{}, fail
	}
	return b.next(t.tc.Agent.ID), nil
}
