package runtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A running turn's lease is renewed while the turn shows activity within
// StallTimeout (resident.renewable): a token streamed, a checkpoint (even
// one the commit policy declines), a step's commit. A turn that streams a
// long answer, or checkpoints through a long tool, is busy, not stalled; a
// node that did not count one of them would stop renewing it and let
// another node claim an actor whose turn is still working.
//
// Each case holds the turn in its first step, renews it once at t0+60s,
// shows one kind of activity then, and asks the renewal at t0+120s, the
// turn's StallTimeout from its start, whether it still renews the lease.
// The renewal's store call is made before its tick's verdicts are done, so
// it is read after the tick has run whole (lapseHarness.tick).
func TestEachKindOfActivityKeepsATurnsLeaseRenewed(t *testing.T) {
	const stallTimeout, leaseTTL = 2 * time.Minute, 3 * time.Minute // a renewal every minute
	for _, tc := range []struct {
		name   string
		policy CommitPolicy
		// act shows the activity at t0+60s, the turn held in step 1
		act func(t *testing.T, h *lapseHarness, a domain.Activation, step stepCall) stepCall
	}{
		{"a streamed token", "", func(t *testing.T, h *lapseHarness, a domain.Activation, step stepCall) stepCall {
			a.Deltas.Delta(step.Ctx, "tok")
			return step
		}},
		{"a declined checkpoint", CommitOnEffect, func(t *testing.T, h *lapseHarness, a domain.Activation, step stepCall) stepCall {
			require.NoError(t, a.Checkpoint(step.Ctx, domain.Step{Recorded: raw(`[{"role":"tool"}]`)}))
			require.Empty(t, h.steps(a.Agent.ID, a.Agent.Epoch), "declined: nothing committed")
			return step
		}},
		{"a step's commit", "", func(t *testing.T, h *lapseHarness, a domain.Activation, step stepCall) stepCall {
			close(step.Release) // step 1 commits; step 2 is held
			return recv(t, h.beh.steps, "step 2")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newLapseHarness(t, func(c *Config) {
				c.StallTimeout, c.LeaseTTL, c.CommitPolicy = stallTimeout, leaseTTL, tc.policy
			}, nil)
			f := h.createForest(nil)
			h.bootDirect(f)
			h.start()
			h.beh.set(func(b *fakeBehavior) { b.gated = true })
			if tc.name == "a step's commit" {
				h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`)})
			}
			h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Done: true})
			h.post(f, "hi", h.clock.Now())
			a := recv(t, h.beh.started, "Receive")
			step := recv(t, h.beh.steps, "step 1, held")

			r := h.tick(time.Minute, true) // t0+60s
			require.NoError(t, r.err)
			require.Equal(t, []string{f.root.ID}, r.kept, "renewed: the turn began a minute ago")

			step = tc.act(t, h, a, step) // at t0+60s
			h.tick(time.Minute, false)   // t0+120s: StallTimeout since the turn began
			select {
			case r := <-h.spy.renewals:
				require.NoError(t, r.err)
				assert.Equal(t, []string{f.root.ID}, r.kept, "the activity a minute ago keeps the turn renewed")
			default:
				t.Errorf("not renewed at t0+120s: %s was not counted as activity", tc.name)
			}
			close(step.Release)
			end := recv(t, h.turnEnds, "turn end")
			if !t.Failed() {
				assert.Equal(t, exitFinal, end.Outcome)
			}
		})
	}
}
