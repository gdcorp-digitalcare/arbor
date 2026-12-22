package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a running turn takes into its steps besides its claim's batch
// (drain, docs/model.md §7.2a): a message that comes due mid-turn joins a
// later step only when the wake module merges mid-turn and the wake policy
// lets it in; otherwise it stays in the inbox, unconsumed, for a turn of
// its own. And an unpark that finds the actor running is consumed with the
// batch and changes nothing.

// noMerge is the zero-wait wake config with mergeMidTurn off.
const noMerge = `{"debounce":0,"debounceInitial":0,"debounceAfterTurns":1,"mergeMidTurn":false,"maxSteps":25}`

// Without mergeMidTurn, neither the behavior's Drain nor a later step takes
// a message that came due mid-turn: the turn consumes its batch alone and
// the message waits for the next turn.
func TestWithoutMidTurnMergeAMessageWaitsForTheNextTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(noMerge)})
	h.bootDirect(f)
	h.start()
	var drained []domain.Message
	h.beh.set(func(b *fakeBehavior) {
		b.gated = true
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			if step == 1 {
				drained = tc.Drain(ctx)
			}
			return nil
		}
	})
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`)}, domain.Step{Recorded: raw(`[]`), Done: true})
	s1 := h.post(f, "one", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	s2 := h.post(f, "two", h.clock.Now()) // comes due while step 1 runs
	close(c1.Release)
	c2 := recv(t, h.beh.steps, "step 2")
	close(c2.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	assert.Empty(t, drained, "Drain takes nothing without mergeMidTurn")
	assert.Empty(t, c2.Merged, "a later step merges nothing without mergeMidTurn")
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 2)
	assert.Equal(t, []int64{s1}, st[0].Processed)
	assert.Empty(t, st[1].Processed)
	next := recv(t, h.beh.started, "the next turn")
	require.Len(t, next.Batch, 1)
	assert.Equal(t, s2, next.Batch[0].Seq, "the message waited for a turn of its own")
	close(recv(t, h.beh.steps, "its step").Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the next turn's end").Outcome)
}

// holdPolicy is DefaultPolicy that declines any batch with a message whose
// payload has "hold" in it.
type holdPolicy struct{ DefaultPolicy }

func (p holdPolicy) ShouldClaim(a domain.Agent, cfg domain.WakeConfig, due, inbox []domain.Message, now time.Time) bool {
	for _, m := range due {
		if bytes.Contains(m.Payload, []byte("hold")) {
			return false
		}
	}
	return p.DefaultPolicy.ShouldClaim(a, cfg, due, inbox, now)
}

// A message that comes due mid-turn and that the wake policy declines is
// not merged into the next step: it stays in the inbox, unconsumed.
func TestAMidTurnMessageThePolicyDeclinesIsNotMerged(t *testing.T) {
	h := newHarnessDeps(t, nil, func(d *Deps) { d.Policy = holdPolicy{} })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`)}, domain.Step{Recorded: raw(`[]`), Done: true})
	s1 := h.post(f, "one", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	held := h.post(f, "hold", h.clock.Now())
	close(c1.Release)
	c2 := recv(t, h.beh.steps, "step 2")
	close(c2.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	assert.Empty(t, c2.Merged, "the policy declined the merge")
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 2)
	assert.Equal(t, []int64{s1}, st[0].Processed)
	assert.Empty(t, st[1].Processed)
	assert.True(t, isPending(h.inbox(f.root.ID), held), "the declined message stays in the inbox")
}

// An unpark that finds the actor running (a stale one: the park it was for
// is over) is consumed with the batch by the turn it lands in, is never
// shown to the behavior, and records no unpark.
func TestAnUnparkToARunningActorIsConsumedAndChangesNothing(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.coord.DropWorkNotices(-1) // both are due when the kick claims
	unpark := h.unpark(f)
	seq := h.post(f, "hi", h.clock.Now())
	h.start()
	h.node.Kick()
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	for _, m := range tc.Batch {
		assert.NotEqual(t, unpark, m.Seq, "the unpark is never shown to the behavior")
	}
	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 1)
	assert.ElementsMatch(t, []int64{unpark, seq}, st[0].Processed, "one turn consumes both")
	assert.Empty(t, h.events(f.session.ID, domain.LedgerEventUnpark), "nothing was unparked")
	assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status)
}
