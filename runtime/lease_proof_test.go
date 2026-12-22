package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Every store call that gives or keeps a resident's lease moves the moment
// the node can prove it from (resident.proven, docs/wake-path.md W20), not
// only the renewal: the re-claim of a resident between turns, and a
// re-host's own renewal once its wait is over. A node that forgot one would
// give the resident up at the lapse check while the store still holds the
// lease for it, cancelling a turn that had every right to run. Each test
// fails the renewals after such a call and checks that the resident is
// judged from that call's now.

// A resident re-claimed for its next turn six seconds after its first claim
// holds its lease to t0+36s: two failed renewals (t0+10s, t0+20s) leave it
// more than an interval and the margin, and the turn runs on.
func TestAReClaimProvesTheLeaseFromItsNow(t *testing.T) {
	h := newLapseHarness(t, nil, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "one", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the first turn").Outcome)
	recv(t, h.idles, "held between turns")

	h.clock.Advance(6 * time.Second)
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "two", h.clock.Now()) // its notice has the resident re-claim the agent
	recv(t, h.beh.started, "Receive on the re-claim")
	call := recv(t, h.beh.steps, "step, held in the behavior")

	h.coord.FailNext("RenewLeases", nil)
	h.coord.FailNext("RenewLeases", nil)
	require.Error(t, h.tick(4*time.Second, true).err) // t0+10s
	require.Error(t, h.tick(ttl/3, true).err)         // t0+20s: the lease ends at t0+36s, past the line at t0+35s
	stillLive(t, call.Ctx, "the re-claim proved the lease to t0+36s")
	assert.Empty(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed))
	close(call.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the second turn").Outcome)
}

// A re-host that waited twenty seconds for the stuck call before it renews
// holds its lease from that renewal: a failed renewal right after leaves it
// the whole lease, and its turn runs on.
func TestAReHostsRenewalProvesTheLeaseFromItsNow(t *testing.T) {
	h := newLapseHarness(t, nil, nil)
	waiting := make(chan string, 4)
	h.node.hooks.waitingAlone = func(agentID string) { waiting <- agentID }
	f := h.createForest(nil)
	h.bootDirect(f)
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.start()
	h.post(f, "one", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	stuck := recv(t, h.beh.steps, "step 1, stuck")

	h.clock.Advance(time.Minute) // the lease lapses unrenewed; a poll re-hosts
	h.post(f, "two", h.clock.Now())
	h.node.Kick()
	assert.Equal(t, f.root.ID, recv(t, waiting, "the re-host waits"))
	recv(t, stuck.Ctx.Done(), "the stuck turn is cancelled")

	h.clock.Advance(20 * time.Second) // t0+80s: the re-host's claim proved t0+60s
	close(stuck.Release)
	assert.Equal(t, ended(domain.TurnEndLeaseLost), h.turnEndOf(f.root.ID, "the stuck turn").Outcome)
	recv(t, h.beh.started, "the re-host enters")
	call := recv(t, h.beh.steps, "its step, held in the behavior")
	got := recv(t, h.spy.renewals, "the re-host's own renewal")
	require.NoError(t, got.err)
	require.Equal(t, []string{f.root.ID}, got.kept)

	h.coord.FailNext("RenewLeases", nil)
	require.Error(t, h.tick(0, true).err) // at t0+80s: the lease ends at t0+110s, past the line at t0+95s
	stillLive(t, call.Ctx, "the re-host's renewal proved the lease to t0+110s")
	assert.Empty(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed))
	close(call.Release)
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the re-host's turn").Outcome)
}

// stillLive is notDone that lets the test go on, so the turn held in the
// behavior is still released and the node stops.
func stillLive(t *testing.T, ctx context.Context, what string) {
	t.Helper()
	select {
	case <-ctx.Done():
		t.Errorf("%s: the turn was cancelled: %v", what, context.Cause(ctx))
	default:
	}
}
