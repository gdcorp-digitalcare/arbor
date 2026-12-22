package runtime

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func wakeWith(policy string) map[string]json.RawMessage {
	return map[string]json.RawMessage{domain.ModuleWake: raw(`{"debounce":0,"debounceInitial":0,"debounceAfterTurns":1,"mergeMidTurn":true,"maxSteps":25,"onNewMessage":"` + policy + `"}`)}
}

// A redirect agent's turn hears of a message that becomes due mid-turn the
// moment its notice arrives (model.md §7.2a): the signal carries the seq.
// The message is not consumed by the signal; the step that drains it does.
func TestANoticeSignalsARedirectTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(wakeWith("redirect"))
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`)},
		domain.Step{Recorded: raw(`[]`), Done: true},
	)
	s1 := h.post(f, "one", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	require.NotNil(t, tc.Interrupts, "a redirect turn listens")
	c1 := recv(t, h.beh.steps, "step 1")
	s2 := h.post(f, "two", h.clock.Now()) // lands while step 1 runs
	in := recv(t, tc.Interrupts, "the interrupt signal")
	assert.Equal(t, domain.Interrupt{Seq: s2, Kind: domain.KindUserMsg}, in)
	close(c1.Release)

	c2 := recv(t, h.beh.steps, "step 2")
	require.Len(t, c2.Merged, 1, "steered at the boundary by the runtime's own merge")
	close(c2.Release)
	recv(t, h.turnEnds, "turn end")
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 2)
	assert.Equal(t, []int64{s1}, st[0].Processed)
	assert.Equal(t, []int64{s2}, st[1].Processed)
}

// An interrupt agent listens too; a message the turn already holds (its
// batch) never signals.
func TestAnInterruptTurnListensAndItsBatchDoesNotSignal(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(wakeWith("interrupt"))
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "one", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	require.NotNil(t, tc.Interrupts)
	c1 := recv(t, h.beh.steps, "step 1")
	h.node.onNotice(h.ctx, domain.WorkNotice{AgentID: f.root.ID, SessionID: f.session.ID}) // a notice with nothing new in the inbox
	s2 := h.post(f, "two", h.clock.Now())
	in := recv(t, tc.Interrupts, "the interrupt signal")
	assert.Equal(t, s2, in.Seq, "only the new message signals")
	close(c1.Release)
	recv(t, h.turnEnds, "turn end")
	// the runtime alone does not end a turn for it: the next turn takes it
	tc2 := recv(t, h.beh.started, "the next turn")
	require.Len(t, tc2.Batch, 1)
	assert.Equal(t, s2, tc2.Batch[0].Seq)
	close(recv(t, h.beh.steps, "its step").Release)
	recv(t, h.turnEnds, "turn end")
}

// Steer (the default) never signals: the turn has no Interrupts at all, and
// a mid-turn message merges at the next boundary as before.
func TestASteerTurnHasNoInterrupts(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(wakeWith("steer"))
	g := h.createForest(nil) // no onNewMessage at all: steer
	h.bootDirect(f)
	h.bootDirect(g)
	h.start()
	for _, x := range []forest{f, g} {
		h.post(x, "one", h.clock.Now())
		tc := recv(t, h.beh.started, "Receive")
		assert.Nil(t, tc.Interrupts)
		recv(t, h.beh.steps, "step 1")
		recv(t, h.turnEnds, "turn end")
	}
}

// Redirect needs the mid-turn merge: without it nothing could be merged, so
// the turn does not listen.
func TestRedirectWithoutMidTurnMergeDoesNotListen(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(`{"debounce":0,"debounceInitial":0,"mergeMidTurn":false,"onNewMessage":"redirect"}`)})
	h.bootDirect(f)
	h.start()
	h.post(f, "one", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	assert.Nil(t, tc.Interrupts)
	recv(t, h.beh.steps, "step 1")
	recv(t, h.turnEnds, "turn end")
}
