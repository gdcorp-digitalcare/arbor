package scenarios_test

import (
	goruntime "runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/usecase"
)

// The attempt's bound is an idle bound (model.strategy.idle_timeout, 3
// minutes by default): an attempt fails over when no event from the provider
// arrives for that long, and every event resets it. A request that does not
// stream has none, bounded by model.strategy.call_timeout alone. The gateway
// runs on the node's injected timers, so the clock the test moves is the one
// the bound reads.

// deskTypedApp is a root whose final reply is typed: its model calls never
// stream (a typed reply is forced, and so is its request).
const deskTypedApp = `import { agent, bundle } from '@arbor/sdk';

const front = agent('front', { instructions: 'You answer briefly.' })
  .wake('chat')
  .reply({ type: 'object', properties: { text: { type: 'string' } }, required: ['text'], additionalProperties: false });

export default bundle({ app: 'desk', roots: [front], session: { exposed: [front] } });
`

// A request that does not stream is not cut by the attempt's bound: a call
// held four minutes, past the three, is one call, answered at t0+4m.
func scnNonStreamedCallPastTheAttemptBoundIsNotCut(t *testing.T, boot booter) {
	p := newHeld("silent")
	p.answer = func(int) string { return `{"text":"we open at nine"}` }
	r := runHeldWith(t, boot, p, 4*time.Minute, heldOpts{app: deskTypedApp})
	require.Len(t, r.calls, 1, "one call, no attempt cut: %s", r.describe())
	assert.Equal(t, "answered", r.calls[0].endedBy, r.describe())
	assert.Equal(t, time.Duration(-1), r.lapsedAt, r.describe())
	assert.Equal(t, 4*time.Minute, r.repliedAt, r.describe())
}

// A streamed call whose output flows is not cut at the bound however long it
// runs: four minutes of a delta every 30s is one attempt.
func scnStreamedCallPastTheAttemptBoundIsNotCut(t *testing.T, boot booter) {
	p := newHeld("streamed")
	p.ticks = 8
	r := runHeldWith(t, boot, p, 4*time.Minute, heldOpts{})
	require.Len(t, r.calls, 1, "one attempt: %s", r.describe())
	assert.Equal(t, "answered", r.calls[0].endedBy, r.describe())
	assert.Equal(t, 4*time.Minute, r.repliedAt, r.describe())
}

// Every event the providers yield resets the bound: a stream whose only
// events for four minutes are reasoning deltas is not cut.
func scnReasoningDeltasResetTheBound(t *testing.T, boot booter) {
	p := newHeld("streamed")
	p.ticks, p.kind = 8, model.EventReasoningDelta
	r := runHeldWith(t, boot, p, 4*time.Minute, heldOpts{})
	require.Len(t, r.calls, 1, "one attempt: %s", r.describe())
	assert.Equal(t, "answered", r.calls[0].endedBy, r.describe())
	assert.Equal(t, 4*time.Minute, r.repliedAt, r.describe())
}

// A stream that goes silent is cut at the bound, three minutes after its last
// event, and fails over as a timeout does: the attempt is made again.
func scnSilentStreamIsCutAtTheIdleBound(t *testing.T, boot booter) {
	p := newHeld("stall")
	p.ticks = 2 // events at t0+30s and t0+60s, then nothing
	h := bootHeld(t, boot, p, heldOpts{})
	h.firstCall()
	var r usecase.ReadLedgerResult
	replied := func() bool {
		r = h.n.Ledger(h.sid)
		return len(arbortest.Replies(r, h.front)) > 0
	}
	for at := 10 * time.Second; at <= 10*time.Minute && !replied(); at += 10 * time.Second {
		h.step(10 * time.Second)
		if at%(30*time.Second) == 0 && int(at/(30*time.Second)) <= p.ticks {
			select {
			case p.tick <- struct{}{}:
			case <-time.After(10 * time.Second):
				t.Fatal("the attempt was cut while its events flowed")
			}
		}
		if at < 4*time.Minute {
			require.True(t, h.leaseKept(), "lease, t0+%s", at)
			require.Equal(t, "", p.snapshot()[0].endedBy, "not cut before the bound, t0+%s", at)
		}
		for range 100 {
			if replied() {
				break
			}
			h.n.Kick()
			for range 2000 {
				goruntime.Gosched()
			}
		}
	}
	require.True(t, h.await(replied), "the second attempt answers: %+v", p.snapshot())
	calls := p.snapshot()
	require.Len(t, calls, 2, "the attempt failed over to another")
	assert.Equal(t, "cancelled", calls[0].endedBy)
	assert.Equal(t, 4*time.Minute, calls[0].end.Sub(h.t0), "cut three minutes after its last event, at t0+60s")
	assert.Equal(t, []string{"answer of call 2"}, arbortest.Replies(r, h.front))
}

func TestTheAttemptBoundIsIdleInMemory(t *testing.T) { runIdle(t, inMemory) }

func TestTheAttemptBoundIsIdleOnSQLite(t *testing.T) { runIdle(t, onSQLite) }

func runIdle(t *testing.T, boot booter) {
	for _, s := range []struct {
		name string
		run  func(*testing.T, booter)
	}{
		{"NonStreamedFourMinutes", scnNonStreamedCallPastTheAttemptBoundIsNotCut},
		{"StreamedFourMinutes", scnStreamedCallPastTheAttemptBoundIsNotCut},
		{"ReasoningDeltasReset", scnReasoningDeltasResetTheBound},
		{"SilentStreamIsCut", scnSilentStreamIsCutAtTheIdleBound},
	} {
		t.Run(s.name, func(t *testing.T) { s.run(t, boot) })
	}
}
