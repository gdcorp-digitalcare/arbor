package runtime

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An operator's write of the inbox control (domain.KindInbox) is the
// host's to apply at a step's start (docs/model.md §2.2 "The inbox
// control"): a turn running when it lands never takes it, neither by the
// runtime's merge between steps nor by the behavior's own Drain, and what
// arrived after it still merges. It stays due and starts the next turn,
// whatever the wake config lists (domain.AlwaysWakes).
func TestAnInboxWriteIsNeverMergedMidTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	drained := make(chan []domain.Message, 1)
	h.beh.set(func(b *fakeBehavior) {
		b.gated = true
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			if step == 2 {
				drained <- tc.Drain(ctx)
			}
			return nil
		}
	})
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`)},
		domain.Step{Recorded: raw(`[]`)},
		domain.Step{Recorded: raw(`[]`), Done: true},
		domain.Step{Recorded: raw(`[]`), Done: true},
	)
	s1 := h.post(f, "one", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	inbox, _, err := h.coord.InsertMessage(context.Background(), domain.Message{ID: id("inbox"), SessionID: f.session.ID, ToAgent: f.root.ID,
		Kind: domain.KindInbox, Payload: raw(`{"refuse":["customer"]}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()}, h.clock.Now())
	require.NoError(t, err)
	after := h.post(f, "two", h.clock.Now())
	close(c1.Release)

	c2 := recv(t, h.beh.steps, "step 2")
	require.Len(t, c2.Merged, 1, "the merge takes what came after it, never the write")
	assert.Equal(t, after, c2.Merged[0].Seq)
	close(c2.Release)
	assert.Empty(t, recv(t, drained, "the behavior's drain"), "nor does the behavior's own drain")
	close(recv(t, h.beh.steps, "step 3").Release)
	first := h.turnEndOf(f.root.ID, "the running turn ends")
	assert.Equal(t, exitFinal, first.Outcome)
	var processed []int64
	for _, st := range h.steps(f.root.ID, first.Epoch) {
		processed = append(processed, st.Processed...)
	}
	assert.Equal(t, []int64{s1, after}, processed)

	tc := recv(t, h.beh.started, "the next turn's Receive")
	require.Len(t, tc.Batch, 1, "the write starts the next turn")
	assert.Equal(t, inbox, tc.Batch[0].Seq)
	assert.Equal(t, domain.KindInbox, tc.Batch[0].Kind)
	close(recv(t, h.beh.steps, "its step").Release)
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "it ends").Outcome)
}
