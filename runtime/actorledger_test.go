package runtime

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The runtime binds the claimed agent's own ledger to the turn
// (Activation.Ledger, docs/2026-10-04-design-kernel.md §2): mid-turn, a behavior
// reads it from any index, forward or back, and sees what its earlier
// steps committed (received, recorded, sent), at the indexes they took.
func TestABehaviorReadsItsOwnLedgerFromAnyIndexMidTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f) // indexes 1 (the boot received) and 2 (its step)
	h.start()

	type read struct {
		head       int64
		from, back []domain.ActorEntry
		err        error
	}
	reads := make(chan read, 1)
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			if step != 2 {
				return nil
			}
			require.NotNil(t, tc.Ledger, "the runtime binds the reader")
			var r read
			if r.head, r.err = tc.Ledger.Head(ctx); r.err == nil {
				if r.from, r.err = domain.ReadAll(ctx, tc.Ledger.From(ctx, 3)); r.err == nil {
					r.back, r.err = domain.ReadAll(ctx, tc.Ledger.Back(ctx, 4))
				}
			}
			reads <- r
			return nil
		}
	})
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[{"role":"assistant","text":"thinking"}]`), Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{Kind: "status", Payload: raw(`{"text":"thinking"}`)})}},
		reply("done"))
	seq := h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	r := recv(t, reads, "the read at step 2")
	require.NoError(t, r.err)
	assert.Equal(t, int64(5), r.head, "the boot's two, then step 1's received, recorded and sent")
	require.Len(t, r.from, 3)
	assert.Equal(t, []domain.ActorEntryKind{domain.ActorReceived, domain.ActorRecorded, domain.ActorSent},
		[]domain.ActorEntryKind{r.from[0].Kind, r.from[1].Kind, r.from[2].Kind})
	assert.Equal(t, seq, r.from[0].Seq, "the message step 1 consumed")
	assert.Equal(t, tc.Agent.Epoch, r.from[1].Epoch)
	assert.Equal(t, 1, r.from[1].Step)
	assert.JSONEq(t, `[{"role":"assistant","text":"thinking"}]`, string(r.from[1].Body))
	assert.Equal(t, "status", r.from[2].Type)
	var back []int64
	for _, e := range r.back {
		back = append(back, e.Index)
	}
	assert.Equal(t, []int64{4, 3, 2, 1}, back)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	assert.Equal(t, int64(7), h.agent(f.root.ID).LedgerHead, "step 2's recorded and sent follow")
}

// Failure mode: a read of the agent's own ledger fails (the store's
// connection dropped). The reader hands the behavior the store's error,
// retryable, and a failed read changes nothing: the next read sees the
// ledger as it was, and the turn goes on.
func TestALedgerReadThatFailsReachesTheBehaviorAndChangesNothing(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	errs := make(chan error, 2)
	heads := make(chan int64, 1)
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			h.coord.FailNext("ActorLedger", nil)
			_, err := tc.Ledger.Head(ctx)
			errs <- err
			n, err := tc.Ledger.Head(ctx)
			errs <- err
			heads <- n
			return nil
		}
	})
	h.beh.script(f.root.ID, reply("ok"))
	h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	err := recv(t, errs, "the failed read")
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	require.NoError(t, recv(t, errs, "the read after"))
	assert.Equal(t, int64(2), recv(t, heads, "head"), "the boot's two entries, as they were")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
}
