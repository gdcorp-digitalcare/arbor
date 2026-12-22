package runtime

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// panicOnReceive panics in its first Receive, then is the fake behavior.
type panicOnReceive struct {
	*fakeBehavior
	panicked atomic.Bool
}

func (b *panicOnReceive) Receive(ctx context.Context, tc domain.Activation) (domain.Turn, error) {
	if b.panicked.CompareAndSwap(false, true) {
		b.started <- tc
		panic("slice bounds out of range [16:15]")
	}
	return b.fakeBehavior.Receive(ctx, tc)
}

// A behavior that panics (review of 9703aa0, finding 2: a panic in the
// leaked-call screen killed the node) ends ONE turn as a crash, with the
// crash accounting a returned error gets (the ledger row, the counted
// failure, the resume), and the node goes on.
func TestABehaviorPanicInStepEndsTheTurnAsACrash(t *testing.T) {
	h, _ := newReleaseHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(context.Context, domain.Activation, int) error { panic("slice bounds out of range [16:15]") }
	})
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndCrash), end.Outcome)
	rows := h.turnCrashedRows(f.session.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, domain.TurnEndCrash, rows[0].Reason)
	assert.True(t, strings.Contains(rows[0].Error, "panic"), "the row says it panicked: %q", rows[0].Error)

	h.beh.set(func(b *fakeBehavior) { b.before = nil })
	h.node.Kick()
	tc2 := recv(t, h.beh.started, "Receive on re-claim: the node is alive")
	assert.Equal(t, tc.Agent.Epoch+1, tc2.Agent.Epoch)
	assert.Equal(t, 1, tc2.Agent.FailedTurns, "the panic counts as a crash")
	recv(t, h.beh.steps, "step 1 again")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the resumed turn").Outcome)
}

func TestABehaviorPanicInReceiveEndsTheTurnAsACrash(t *testing.T) {
	var beh *panicOnReceive
	h := newHarnessDeps(t, nil, func(d *Deps) {
		beh = &panicOnReceive{fakeBehavior: d.Behavior.(*fakeBehavior)}
		d.Behavior = beh
	})
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive (panics)")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndCrash), end.Outcome)
	rows := h.turnCrashedRows(f.session.ID)
	require.Len(t, rows, 1)
	assert.Contains(t, rows[0].Error, "panic")

	h.node.Kick()
	tc2 := recv(t, h.beh.started, "Receive on re-claim: the node is alive")
	assert.Equal(t, tc.Agent.Epoch+1, tc2.Agent.Epoch)
	assert.Equal(t, 1, tc2.Agent.FailedTurns)
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the resumed turn").Outcome)
}
