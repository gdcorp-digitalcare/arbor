package runtime

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A listening turn (onNewMessage interrupt or redirect, listen) signals a
// message the wake policy would let in mid-turn, and only such a message:
// a notice that finds nothing new leaves the listener listening for the
// next one, an operator's inbox control never signals (the next step's
// start takes it), and neither does a message the policy declines.
//
// Each runs in a synctest bubble, so "no signal" is read once the listener
// has handled every notice and is blocked again (synctest.Wait), not raced.

// noSignal fails if a signal is pending once the node has settled.
func noSignal(t *testing.T, in <-chan domain.Interrupt, what string) {
	t.Helper()
	synctest.Wait()
	select {
	case got := <-in:
		t.Fatalf("%s signalled: %+v", what, got)
	default:
	}
}

func TestAListenerSignalsOnlyAMessageThatIsNew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		f := h.createForest(wakeWith("interrupt"))
		h.bootDirect(f)
		h.start()
		h.beh.set(func(b *fakeBehavior) { b.gated = true })
		h.post(f, "one", h.clock.Now())
		tc := recv(t, h.beh.started, "Receive")
		require.NotNil(t, tc.Interrupts)
		c1 := recv(t, h.beh.steps, "step 1")

		h.node.onNotice(h.ctx, domain.WorkNotice{AgentID: f.root.ID, SessionID: f.session.ID}) // nothing new
		noSignal(t, tc.Interrupts, "a notice with nothing new")
		_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{ID: id("inbox"), SessionID: f.session.ID, ToAgent: f.root.ID,
			Kind: domain.KindInbox, Payload: raw(`{"refuse":["customer"]}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()}, h.clock.Now())
		require.NoError(t, err)
		noSignal(t, tc.Interrupts, "the operator's inbox control")

		s2 := h.post(f, "two", h.clock.Now())
		synctest.Wait() // the behavior is not reading: the signal waits for it
		select {
		case in := <-tc.Interrupts:
			assert.Equal(t, domain.Interrupt{Seq: s2, Kind: domain.KindUserMsg}, in)
		default:
			t.Error("the new message's signal was not kept for the behavior to read")
		}

		h.beh.set(func(b *fakeBehavior) { b.gated = false })
		close(c1.Release)
		assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "turn end").Outcome)
		recv(t, h.beh.started, "the next turn takes the rest")
		assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the next turn's end").Outcome)
	})
}

func TestAListenerDoesNotSignalAMessageThePolicyDeclines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarnessDeps(t, nil, func(d *Deps) { d.Policy = holdPolicy{} })
		f := h.createForest(wakeWith("interrupt"))
		h.bootDirect(f)
		h.start()
		h.beh.set(func(b *fakeBehavior) { b.gated = true })
		h.post(f, "one", h.clock.Now())
		tc := recv(t, h.beh.started, "Receive")
		c1 := recv(t, h.beh.steps, "step 1")
		h.post(f, "hold", h.clock.Now())
		noSignal(t, tc.Interrupts, "a message the policy declines")
		close(c1.Release)
		assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "turn end").Outcome)
	})
}
