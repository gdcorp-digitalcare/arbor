package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Failure mode: the ephemeral store is down (model.md §8 "Ephemeral store
// down": no deltas, no live SSE, context rebuilt from turn_step; commits
// unaffected). The node boots and runs a turn with every ephemeral call
// failing: the deltas are dropped, the step commits, the outbox row stays
// unpumped in the ledger, and the sweeper pumps it once the store is back.
// (The script host's side, a hook's ctx.scratch.set failing as an error
// the bundle sees and the context rebuilt without the cache, is
// ephemeral_fault_test.go at the module root.)
func TestEphemeralDownATurnCompletesAndCommits(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.eph.Unavailable(true)
	h.start()

	delivered := make(chan struct{})
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			require.NotNil(t, tc.Deltas, "an exposed agent streams")
			tc.Deltas.Delta(ctx, "hel") // dropped: best effort, never fails the step
			tc.Deltas.Delta(ctx, "lo")
			close(delivered)
			return nil
		}
	})
	h.beh.script(f.root.ID, reply("hello"))
	seq := h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	recv(t, delivered, "the step streamed into a store that is down")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitFinal, end.Outcome, "commits are unaffected by the ephemeral store")
	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 1)
	assert.True(t, st[0].Final)
	assert.Equal(t, []int64{seq}, st[0].Processed)
	require.Len(t, h.unpumped(), 1, "the reply is in the ledger, not yet on the outbox stream")

	h.eph.Unavailable(false)
	assert.Empty(t, h.stream(domain.DeltaStreamKey(f.session.ID, f.root.ID)), "no deltas while the store was down")
	assert.Empty(t, h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID)), "nothing pumped while the store was down")

	h.clock.Advance(h.node.cfg.RepumpAge + time.Second)
	h.node.Sweep()
	entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
	require.Len(t, entries, 1, "the sweeper pumps the committed reply once the store is back")
	assert.Equal(t, "reply", entries[0].Fields["kind"])
	assert.Equal(t, h.streamEntryIDOf(f.root.ID), entries[0].ID.String(), "under its explicit id")
	assert.Empty(t, h.unpumped())
}

// One append failing (a blip) loses that delta only; the next one lands
// and the turn is untouched.
func TestEphemeralBlipLosesOneDeltaOnly(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.eph.FailNext("AppendStream", nil)
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			tc.Deltas.Delta(ctx, "lost")
			tc.Deltas.Delta(ctx, "kept")
			return nil
		}
	})
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	ds := h.stream(domain.DeltaStreamKey(f.session.ID, f.root.ID))
	require.Len(t, ds, 1)
	assert.Equal(t, "kept", ds[0].Fields[domain.StreamFieldText])
}

// A tool's progress frame lands on the agent's delta stream beside the
// tokens: a kind and a JSON payload in place of text, stamped with the
// turn's epoch. Best-effort like a delta: a store blip loses that frame
// only and never fails the step.
func TestToolProgressRidesTheDeltaStream(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.eph.FailNext("AppendStream", nil)
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			tc.Deltas.ToolProgress(ctx, domain.ToolProgress{CallID: "c1", Tool: "search", Text: "lost"})
			tc.Deltas.ToolProgress(ctx, domain.ToolProgress{CallID: "c1", Tool: "search", Text: "searching…"})
			return nil
		}
	})
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	ds := h.stream(domain.DeltaStreamKey(f.session.ID, f.root.ID))
	require.Len(t, ds, 1)
	assert.Equal(t, domain.StreamKindToolProgress, ds[0].Fields[domain.StreamFieldKind])
	assert.JSONEq(t, `{"call_id":"c1","tool":"search","text":"searching…"}`, ds[0].Fields[domain.StreamFieldPayload])
	assert.NotEmpty(t, ds[0].Fields[domain.StreamFieldEpoch])
	assert.Empty(t, ds[0].Fields[domain.StreamFieldText], "not text of the reply")
}
