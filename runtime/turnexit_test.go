package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Leases renew on step activity, and a turn ends final or not, with a
// reason (model.md §7.2 "The step is the only unit"; tasks.md Now 5 (b)).
// A release is a latency optimisation, never a correctness step: it
// happens at a clean end (a final step and nothing due, by hibernation),
// on shutdown, and after a crash; every other ending only stops renewing
// and the store reclaims the lease by TTL.

// releaseCounter counts ReleaseLease calls.
type releaseCounter struct {
	Store
	mu       sync.Mutex
	releases []string
}

func (c *releaseCounter) ReleaseLease(ctx context.Context, agentID string, epoch int64) error {
	c.mu.Lock()
	c.releases = append(c.releases, agentID)
	c.mu.Unlock()
	return c.Store.ReleaseLease(ctx, agentID, epoch)
}

func (c *releaseCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.releases)
}

func newReleaseHarness(t *testing.T, mod func(*Config)) (*harness, *releaseCounter) {
	t.Helper()
	var rc *releaseCounter
	h := newHarnessDeps(t, mod, func(d *Deps) {
		rc = &releaseCounter{Store: d.Coord}
		d.Coord = rc
	})
	return h, rc
}

// turnCrashedRows decodes the session's turn_crashed events.
func (h *harness) turnCrashedRows(sessionID string) []domain.TurnCrashedPayload {
	h.t.Helper()
	var out []domain.TurnCrashedPayload
	for _, e := range h.events(sessionID, domain.LedgerEventTurnCrashed) {
		var p domain.TurnCrashedPayload
		require.NoError(h.t, json.Unmarshal(e.Payload, &p))
		out = append(out, p)
	}
	return out
}

func (h *harness) leaseExpiry(agentID string) time.Time {
	h.t.Helper()
	a := h.agent(agentID)
	require.NotNil(h.t, a.LeaseExpiresAt)
	return *a.LeaseExpiresAt
}

// (i) A turn that shows activity keeps its lease renewed; once it has been
// silent for StallTimeout the renewal passes it over on its own, the
// watchdog cancels it, nothing releases the lease, and it expires by TTL:
// another node then claims at epoch+1. The watchdog's end is on the ledger.
func TestRenewalFollowsActivityAndAStalledLeaseExpiresByTTL(t *testing.T) {
	h, rc := newReleaseHarness(t, func(c *Config) { c.StallTimeout = stall })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.block = true })
	h.post(f, "hi", h.clock.Now())
	ctx := context.Background()

	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	for i := range 3 { // busy: every renewal finds fresh activity
		h.clock.Advance(ttl / 3)
		tc.Activity()
		h.node.renew(ctx)
		assert.Equal(t, h.clock.Now().Add(ttl), h.leaseExpiry(f.root.ID), "renewal %d: an active turn is renewed", i)
	}

	// Silent, but within StallTimeout: still renewed.
	h.clock.Advance(stall - time.Second)
	h.node.renew(ctx)
	kept := h.leaseExpiry(f.root.ID)
	assert.Equal(t, h.clock.Now().Add(ttl), kept, "silence shorter than the stall timeout is not a stall")

	// Silent for StallTimeout: the renewal skips it, and the watchdog
	// cancels the turn.
	h.clock.Advance(time.Second)
	h.node.renew(ctx)
	assert.Equal(t, kept, h.leaseExpiry(f.root.ID), "a stalled turn is not renewed")
	h.timers.Fire()
	recv(t, call.Ctx.Done(), "the watchdog cancels the stalled turn")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndWatchdog), end.Outcome)
	assert.Equal(t, 0, rc.count(), "a watchdog end releases nothing")
	assert.Equal(t, 0, h.node.Residents(), "the agent is forgotten")
	a := h.agent(f.root.ID)
	assert.Equal(t, nodeA, a.LeaseHolder, "the lease is left to expire")
	assert.Equal(t, kept, *a.LeaseExpiresAt, "and nothing renewed it since the stall")

	rows := h.turnCrashedRows(f.session.ID)
	require.Len(t, rows, 1, "the watchdog's end is on the ledger")
	assert.Equal(t, domain.TurnEndWatchdog, rows[0].Reason)
	assert.Equal(t, "crash", rows[0].Recorded, "written by the node that saw it")

	// Before the TTL another node cannot take it; after, it can.
	_, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	assert.False(t, ok, "the lease is still live")
	// The node is stopped before the clock passes the lease's end: the Fire
	// above also fired its poll tick, which the dispatcher may run only after
	// the clock has moved, and a poll that finds the lease expired claims the
	// unfinished turn for node a before node b's claim below. It holds no
	// resident, so its stop releases nothing.
	h.stop()
	assert.Equal(t, 0, rc.count(), "the stop released nothing")
	a = h.agent(f.root.ID)
	assert.Equal(t, nodeA, a.LeaseHolder, "the lease is left to its TTL")
	assert.Equal(t, kept, *a.LeaseExpiresAt)
	h.clock.Set(kept.Add(time.Second))
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok, "expired by TTL")
	assert.Equal(t, tc.Agent.Epoch+1, c.Agent.Epoch)
	assert.Equal(t, 1, c.Agent.FailedTurns, "a stall counts toward lifetime.max_retries")
}

// A held resident (a final turn, the idle window) is renewed whatever the
// last turn's activity: the node is holding it on purpose.
func TestHeldResidentRenewsWithoutActivity(t *testing.T) {
	h, rc := newReleaseHarness(t, func(c *Config) { c.StallTimeout = stall; c.IdleHibernate = time.Hour })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	recv(t, h.idles, "held in the idle window")

	h.clock.Advance(2 * stall)
	h.node.renew(context.Background())
	assert.Equal(t, h.clock.Now().Add(ttl), h.leaseExpiry(f.root.ID), "a held resident is renewed")
	assert.Equal(t, 1, h.node.Residents(), "and stays resident")
	assert.Equal(t, 0, rc.count())
}

// (ii) An evicted turn ends lease_lost: no release, no commit, and no
// failure counted for it (it committed nothing, so nothing is resumed).
func TestEvictedTurnEndsLeaseLostWithoutReleaseOrFailure(t *testing.T) {
	h, rc := newReleaseHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.block = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")

	h.clock.Advance(ttl + time.Second)
	c, ok, err := h.coord.ClaimAgent(context.Background(), f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	recv(t, call.Ctx.Done(), "the evict notice cancels the turn")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndLeaseLost), end.Outcome)
	assert.Equal(t, tc.Agent.Epoch, end.Epoch)
	assert.Equal(t, 0, rc.count(), "a lost lease is never released")
	assert.Equal(t, 0, c.Agent.FailedTurns, "the claim that took it counted nothing")
	a := h.agent(f.root.ID)
	assert.Equal(t, 0, a.FailedTurns, "and the lost turn added nothing")
	assert.Equal(t, nodeB, a.LeaseHolder)
	assert.Empty(t, h.turnCrashedRows(f.session.ID), "the node cannot write under a lost lease")
	assert.Equal(t, 0, h.node.Residents())
}

// (iii) A crash ends crash, with its row on the ledger. The one early
// release kept: a crash is witnessed (the behavior returned, or the store
// refused), so handing the lease back lets the next poll resume at once
// instead of a TTL later. The resume counts the crash.
func TestCrashEndsCrashAndReleasesEarly(t *testing.T) {
	h, rc := newReleaseHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndCrash), end.Outcome)
	assert.Equal(t, 1, rc.count(), "the crash's early release")
	assert.Empty(t, h.agent(f.root.ID).LeaseHolder)
	assert.Equal(t, 0, h.node.Residents())
	rows := h.turnCrashedRows(f.session.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, domain.TurnCrashedPayload{Epoch: tc.Agent.Epoch, Step: 1, Reason: domain.TurnEndCrash, Error: "boom", Policy: "retry", Recorded: "crash", Crash: &domain.CrashCause{Reason: "boom"}, Batch: batchSeqs(tc.Batch)}, rows[0])

	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	h.node.Kick() // no clock advance: the re-claim does not wait for the TTL
	tc2 := recv(t, h.beh.started, "Receive on re-claim")
	assert.Equal(t, tc.Agent.Epoch+1, tc2.Agent.Epoch)
	assert.Equal(t, 1, tc2.Agent.FailedTurns, "the crash counts")
	recv(t, h.beh.steps, "step 1 again")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the resumed turn").Outcome)
}

// (iv) Shutdown mid-turn: the finished step commits, the turn ends
// shutdown with its row on the ledger, and the lease is handed back.
func TestShutdownEndsShutdownAndReleases(t *testing.T) {
	h, rc := newReleaseHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[{"role":"assistant","text":"thinking"}]`)})
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	h.cancel()
	recv(t, call.Ctx.Done(), "shutdown cancels the turn")
	close(call.Release)

	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndShutdown), end.Outcome)
	h.stop()
	assert.Equal(t, 1, rc.count(), "shutdown releases")
	assert.Empty(t, h.agent(f.root.ID).LeaseHolder)
	rows := h.turnCrashedRows(f.session.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, domain.TurnCrashedPayload{Epoch: tc.Agent.Epoch, Step: 2, Reason: domain.TurnEndShutdown, Recorded: "crash", Batch: batchSeqs(tc.Batch)}, rows[0])
}

// (v) A final turn stays resident and is held, then hibernates, releasing
// the lease: the clean end.
func TestFinalTurnStaysResidentThenHibernates(t *testing.T) {
	h, rc := newReleaseHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	recv(t, h.idles, "held")
	assert.Equal(t, 1, h.node.Residents())
	assert.Equal(t, 0, rc.count(), "held, not released")

	h.clock.Advance(h.cfg.IdleHibernate)
	h.timers.Fire()
	assert.Equal(t, f.root.ID, recv(t, h.hibernates, "hibernated"))
	assert.Equal(t, 1, rc.count(), "hibernation releases")
	assert.Equal(t, 0, h.node.Residents())
}

// A park is a final step: the turn ends final with the park recorded.
func TestAParkIsAFinalEnd(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	end := recv(t, h.turnEnds, "turn end")
	assert.True(t, end.Outcome.Final)
	assert.True(t, end.Outcome.Parked)
	assert.Equal(t, "final", end.Outcome.String())
	assert.Empty(t, h.turnCrashedRows(f.session.ID), "a park is its own record")
}
