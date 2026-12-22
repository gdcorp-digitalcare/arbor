package runtime

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Failure mode: the lease renewal fails, or reports the lease is no longer
// ours. The memory store injects the first (FailNext("RenewLeases")); the
// second is a lease another node took after it lapsed, with the evict
// notice lost (deafCoord), so the renewal is how the node learns. Renewals
// that keep failing give the resident up at the margin: lease_lapse_test.go.

// renewSpy signals every RenewLeases the node makes, with its outcome,
// and counts commits like countingCoord.
type renewSpy struct {
	*countingCoord
	renewals chan renewal
}

type renewal struct {
	kept []string
	err  error
}

func (s *renewSpy) RenewLeases(ctx context.Context, node string, ids []string, ttl time.Duration, now time.Time) ([]string, error) {
	kept, err := s.countingCoord.RenewLeases(ctx, node, ids, ttl, now)
	s.renewals <- renewal{kept, err}
	return kept, err
}

func newRenewHarness(t *testing.T, deaf bool) (*harness, *renewSpy, *lockedBuffer) {
	t.Helper()
	return newRenewHarnessCfg(t, deaf, nil)
}

func newRenewHarnessCfg(t *testing.T, deaf bool, mod func(*Config)) (*harness, *renewSpy, *lockedBuffer) {
	t.Helper()
	logs := &lockedBuffer{}
	var spy *renewSpy
	h := newHarnessDeps(t, mod, func(d *Deps) {
		inner := d.Coord
		if deaf {
			inner = deafCoord{inner}
		}
		spy = &renewSpy{countingCoord: &countingCoord{Store: inner}, renewals: make(chan renewal, 16)}
		d.Coord = spy
		d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	return h, spy, logs
}

// A renewal that fails (the store did not answer) is not news that the
// lease is gone: the turn keeps running while the node can still prove its
// lease (while its lease's end is at least a renewal interval plus
// LeaseTTL/6 off at a tick, the next tick here), and the next renewal, the turn still showing activity, extends the
// lease again; the step commits. A second failure in a row instead would
// give the turn up at that tick (lease_lapse_test.go,
// TestFailingRenewalsGiveATurnUpAtTheMargin).
func TestRenewErrorKeepsTheTurnRunning(t *testing.T) {
	h, spy, logs := newRenewHarness(t, false)
	f := h.createForest(nil)
	h.bootDirect(f)
	// The spy reports from inside the store call; what the renewal does
	// with the answer (its log line among it) comes after. The test waits
	// for the renewal to have run whole before it moves the clock: a clock
	// moved in between fires the call's deadline, and the failed renewal is
	// then logged as one that ran past it.
	renewed := make(chan struct{}, 16)
	h.node.hooks.renewed = func() { renewed <- struct{}{} }
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")

	h.coord.FailNext("RenewLeases", nil)
	h.clock.Advance(ttl/3 + time.Second)
	h.timers.Fire()
	r := recv(t, spy.renewals, "the failed renewal")
	recv(t, renewed, "the failed renewal has run whole")
	require.True(t, domain.HasCode(r.err, domain.CodeUnavailable), "%v", r.err)
	select {
	case <-call.Ctx.Done():
		t.Fatal("a failed renewal cancelled the turn")
	default:
	}

	h.clock.Advance(ttl/3 + time.Second)
	tc.Activity() // the turn is busy: its lease follows its activity
	h.timers.Fire()
	r = recv(t, spy.renewals, "the next renewal")
	recv(t, renewed, "the next renewal has run whole")
	require.NoError(t, r.err)
	assert.Equal(t, []string{f.root.ID}, r.kept)
	a := h.agent(f.root.ID)
	assert.Equal(t, nodeA, a.LeaseHolder)
	assert.Equal(t, h.clock.Now().Add(ttl), *a.LeaseExpiresAt, "the lease is extended again")
	assert.Contains(t, logs.String(), "renew leases failed", "logged by the renewal before this one")

	close(call.Release)
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitFinal, end.Outcome)
	require.Len(t, h.steps(f.root.ID, tc.Agent.Epoch), 1, "the step committed")
}

// The lease lapsed and node-b took the agent; the evict notice never
// arrived. The next renewal does not report the agent: the node stops the
// turn (cause: lease lost), and the step that returns afterwards is not
// committed. The turn ends lease_lost; node-b's lease is untouched.
func TestRenewReportingTheLeaseLostAbandonsTheTurn(t *testing.T) {
	h, spy, logs := newRenewHarness(t, true)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")

	h.clock.Advance(ttl + time.Second) // every renewal so far was missed
	_, ok, err := h.coord.ClaimAgent(context.Background(), f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok, "node-b takes the lapsed lease; its evict notice is lost")
	h.timers.Fire()
	r := recv(t, spy.renewals, "the renewal")
	require.NoError(t, r.err)
	assert.Empty(t, r.kept, "the renewal reports the lease lost")
	recv(t, call.Ctx.Done(), "the renewal's verdict cancels the turn")
	close(call.Release) // the step returns a finished, final output anyway

	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndLeaseLost), end.Outcome)
	assert.Empty(t, spy.calls(), "no commit after the node learned the lease was gone")
	assert.Empty(t, h.steps(f.root.ID, tc.Agent.Epoch))
	assert.Equal(t, nodeB, h.agent(f.root.ID).LeaseHolder, "node-b's lease is untouched")
	assert.Equal(t, 0, h.node.Residents())
	assert.Contains(t, logs.String(), "zombie")
	assert.NotContains(t, logs.String(), "level=ERROR")
}

// A re-hosted resident still waiting for the old turn's stuck call holds a
// lease no turn of its own uses: it is not renewed, so it expires by TTL
// and another node claims the actor (docs/model.md §2.3), rather than the
// waiting resident pinning it to this node until the process restarts. The
// waiting resident, lost, gives up its wait and never enters the behavior.
// A second actor idles on the node so every renewal tick calls the store;
// the poll runs only when kicked, so no poll reads the clock the test moves.
func TestARehostStillWaitingIsNotRenewed(t *testing.T) {
	h, spy, _ := newRenewHarnessCfg(t, false, func(c *Config) { c.PollInterval = time.Hour })
	f := h.createForest(nil)
	other := h.createForest(nil)
	h.bootDirect(f)
	h.bootDirect(other)
	notices := make(chan string, 64) // the actor of every work notice the dispatcher routed
	h.node.hooks.notice = func(agentID, _, _ string) { notices <- agentID }
	h.start()
	h.post(other, "hello", h.clock.Now())
	recv(t, h.beh.started, "Receive of the idle actor")
	recv(t, h.beh.steps, "its step")
	recv(t, h.turnEnds, "its turn end")
	recv(t, h.idles, "it idles, held on the node")

	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "one", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive 1")
	call := recv(t, h.beh.steps, "step 1, stuck in a call that ignores its context")

	// the lease lapses (no renewal ran); a poll re-hosts the agent at a
	// newer epoch, and the new resident waits for the stuck call
	h.clock.Advance(time.Minute)
	h.post(f, "two", h.clock.Now())
	// The dispatcher routes the notice of "two" now, to the resident whose
	// turn is stuck. Routed only after the re-host below has been given up,
	// it would start a linger whose claim takes the actor back for this node
	// before node B's claim at the end.
	for seen := 0; seen < 2; { // the notice of "one", then the notice of "two"
		if recv(t, notices, "the notice of \"two\"") == f.root.ID {
			seen++
		}
	}
	h.post(other, "again", h.clock.Now().Add(time.Hour)) // keeps the idle actor's lease wanted
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	h.node.Kick()
	recv(t, call.Ctx.Done(), "the old turn is cancelled")
	rehosted := h.agent(f.root.ID)
	require.Greater(t, rehosted.Epoch, tc.Agent.Epoch)
	require.Equal(t, nodeA, rehosted.LeaseHolder)
	require.NotNil(t, rehosted.LeaseExpiresAt)

	// renewals come due while it waits (the tick armed at the start fires
	// first, then one an interval later); none extends the waiting lease
	for _, d := range []time.Duration{9 * time.Second, ttl / 3} {
		h.clock.Advance(d)
		h.timers.Fire()
		recv(t, spy.renewals, "a renewal")
	}
	a := h.agent(f.root.ID)
	require.NotNil(t, a.LeaseExpiresAt)
	assert.Equal(t, rehosted.Epoch, a.Epoch)
	assert.False(t, a.LeaseExpiresAt.After(*rehosted.LeaseExpiresAt), "a resident still waiting is not renewed")

	h.clock.Advance(ttl - 19*time.Second + time.Second) // past the re-host's TTL
	claims, err := h.coord.ClaimDue(context.Background(), nodeB, ttl, 10, h.clock.Now())
	require.NoError(t, err)
	require.Len(t, claims, 1, "another node claims the actor once the waiting lease expires")
	assert.Equal(t, f.root.ID, claims[0].Agent.ID)

	close(call.Release) // the stuck call returns at last
	recv(t, h.turnEnds, "the old turn ends")
	assert.Equal(t, f.root.ID, recv(t, h.unregistered, "a residency of the lost actor ends"))
	assert.Equal(t, f.root.ID, recv(t, h.unregistered, "and the other"))
	select {
	case tc2 := <-h.beh.started:
		t.Fatalf("the lost re-host (epoch %d) entered the behavior after node B took the actor", tc2.Agent.Epoch)
	default:
	}
}

// hookedRenew runs during a renewal: before, between the renewal's snapshot
// and the store call; after, between the store call and the renewal's
// verdict.
type hookedRenew struct {
	Store
	before, after func()
	renewals      chan renewal
}

func (s *hookedRenew) RenewLeases(ctx context.Context, node string, ids []string, ttl time.Duration, now time.Time) ([]string, error) {
	if s.before != nil {
		s.before()
	}
	kept, err := s.Store.RenewLeases(ctx, node, ids, ttl, now)
	if s.after != nil {
		s.after()
	}
	s.renewals <- renewal{kept, err}
	return kept, err
}

// The renewal snapshots an idle resident; before its store call the
// resident hibernates (its lease released, so the renewal does not keep
// it), and before the verdict a new message re-claims the actor here at a
// newer epoch. The resident the renewal did not keep is gone: the fresh one
// is not a zombie, its turn runs and commits, and no lease-lost is logged.
// The renewal call runs under a deadline of LeaseTTL/12 on the node's timers
// (renewDeadline), so the interleaving fits inside it: the idle window
// (IdleHibernate 16s, 12s scaled for one resident of four) ends a second
// after the renewal's tick at 11s, before its deadline at 13.5s, and the
// clock moves only to that end.
func TestRenewDoesNotLoseAFreshResidentClaimedSinceItsSnapshot(t *testing.T) {
	logs := &lockedBuffer{}
	var spy *hookedRenew
	h := newHarnessDeps(t, withShortHold, func(d *Deps) {
		spy = &hookedRenew{Store: d.Coord, renewals: make(chan renewal, 16)}
		d.Coord = spy
		d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "one", h.clock.Now())
	first := recv(t, h.beh.started, "Receive 1")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.turnEnds, "turn 1 ends")
	recv(t, h.idles, "it idles, held on the node")

	var call stepCall
	spy.before = func() {
		spy.before = nil
		holdEnds(t, h, f.root.ID)
		require.Equal(t, f.root.ID, recv(t, h.hibernates, "the snapshotted resident hibernates"))
		// The hibernated notice comes from inside the host goroutine, before
		// it returns. Wait for it to return: a claim registered before then
		// is a re-host that waits on it and renews once itself (hostAlone),
		// through this spy, ahead of this renewal's own report. That order is
		// TestRenewDoesNotLoseAReHostWaitingOnTheHibernatedHost's; this test
		// wants the plain fresh claim, so it waits on the host's return.
		awaitHostReturned(t, h, f.root.ID)
	}
	spy.after = func() {
		spy.after = nil
		h.beh.set(func(b *fakeBehavior) { b.gated = true })
		h.post(f, "two", h.clock.Now())
		h.node.Kick()
		tc := recv(t, h.beh.started, "Receive 2, a fresh claim")
		require.Greater(t, tc.Agent.Epoch, first.Agent.Epoch)
		call = recv(t, h.beh.steps, "step of turn 2")
	}
	h.clock.Advance(ttl/3 + time.Second)
	h.ticks.Fire() // returns when the renewal's call, verdicts and lapse check are done
	r := recv(t, spy.renewals, "the renewal")
	require.NoError(t, r.err)
	assert.Empty(t, r.kept, "the hibernated lease is not renewed")
	// a second renewal, handled after the first's verdict: the fresh
	// resident is renewed by it (so the first verdict is over)
	h.clock.Advance(ttl / 3)
	h.ticks.Fire()
	r = recv(t, spy.renewals, "the next renewal")
	require.NoError(t, r.err)
	assert.Equal(t, []string{f.root.ID}, r.kept, "the fresh resident is still renewed")
	select {
	case <-call.Ctx.Done():
		t.Fatalf("the fresh resident's turn was cancelled: %v", context.Cause(call.Ctx))
	default:
	}
	close(call.Release)
	end := recv(t, h.turnEnds, "turn 2 ends")
	assert.Equal(t, exitFinal, end.Outcome)
	assert.NotContains(t, logs.String(), "zombie")
}

// withShortHold sets an idle window that ends (scaled for one resident of
// four: 12s) between the renewal tick at 11s and its deadline at 13.5s.
func withShortHold(c *Config) { c.IdleHibernate = 16 * time.Second }

// holdEnds moves the clock to the end of id's hold, read off the
// reflection, and fires what is due: the hold's timer, not the renewal's
// deadline.
func holdEnds(t *testing.T, h *harness, id string) {
	t.Helper()
	for _, r := range h.node.Reflection().Residents {
		if r.AgentID == id {
			require.NotNil(t, r.Until, "%s holds", id)
			require.True(t, r.Until.After(h.clock.Now()), "the hold ends after the renewal's tick (%s)", r.Until.Sub(t0))
			h.clock.Set(*r.Until)
			h.timers.Fire()
			return
		}
	}
	t.Fatalf("%s is not resident", id)
}

// awaitHostReturned waits for id's host goroutine on h's node to return
// (its done closed; it leaves n.hosts first, so a missing entry has).
func awaitHostReturned(t *testing.T, h *harness, id string) {
	t.Helper()
	h.node.mu.Lock()
	done := h.node.hosts[id]
	h.node.mu.Unlock()
	if done != nil {
		recv(t, done, "the hibernated resident's host returns")
	}
}

// The other order of the race above, the one CI hit once: the fresh claim
// registers while the hibernated resident's host goroutine has not yet
// returned (held here inside its hibernated hook), so it is a re-host that
// waits on that host (hostAlone) and renews its own lease once the wait
// ends, before the renewal loop's verdict. The re-host's renewal keeps the
// lease, the loop's does not (it asked for the hibernated resident), and
// the verdict leaves the re-host alone: its turn runs and commits, the next
// renewal keeps it, and no lease-lost is logged. The interleaving fits
// inside the renewal's deadline as above (withShortHold, holdEnds).
func TestRenewDoesNotLoseAReHostWaitingOnTheHibernatedHost(t *testing.T) {
	logs := &lockedBuffer{}
	var spy *hookedRenew
	h := newHarnessDeps(t, withShortHold, func(d *Deps) {
		spy = &hookedRenew{Store: d.Coord, renewals: make(chan renewal, 16)}
		d.Coord = spy
		d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	leave := make(chan struct{})
	h.node.hooks.hibernated = func(agentID string) {
		h.hibernates <- agentID
		<-leave // the host stays in hibernate until the re-host waits on it
	}
	waiting := make(chan string, 4)
	h.node.hooks.waitingAlone = func(agentID string) { waiting <- agentID }
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "one", h.clock.Now())
	first := recv(t, h.beh.started, "Receive 1")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.turnEnds, "turn 1 ends")
	recv(t, h.idles, "it idles, held on the node")

	var call stepCall
	spy.before = func() {
		spy.before = nil
		holdEnds(t, h, f.root.ID)
		require.Equal(t, f.root.ID, recv(t, h.hibernates, "the snapshotted resident hibernates"))
	}
	spy.after = func() {
		spy.after = nil
		h.beh.set(func(b *fakeBehavior) { b.gated = true })
		h.post(f, "two", h.clock.Now())
		h.node.Kick()
		require.Equal(t, f.root.ID, recv(t, waiting, "the fresh claim waits on the hibernated host"))
		close(leave)
		// the re-host renews once (hostAlone) before it enters the
		// behavior, so its report reaches spy.renewals ahead of the loop's
		tc := recv(t, h.beh.started, "Receive 2, the re-host")
		require.Greater(t, tc.Agent.Epoch, first.Agent.Epoch)
		call = recv(t, h.beh.steps, "step of turn 2")
	}
	h.clock.Advance(ttl/3 + time.Second)
	h.ticks.Fire()
	r := recv(t, spy.renewals, "the re-host's own renewal as its wait ends")
	require.NoError(t, r.err)
	assert.Equal(t, []string{f.root.ID}, r.kept, "the re-host's lease is its own")
	r = recv(t, spy.renewals, "the renewal")
	require.NoError(t, r.err)
	assert.Empty(t, r.kept, "the hibernated lease is not renewed")
	h.clock.Advance(ttl / 3)
	h.ticks.Fire()
	r = recv(t, spy.renewals, "the next renewal")
	require.NoError(t, r.err)
	assert.Equal(t, []string{f.root.ID}, r.kept, "the re-host is still renewed")
	select {
	case <-call.Ctx.Done():
		t.Fatalf("the re-host's turn was cancelled: %v", context.Cause(call.Ctx))
	default:
	}
	close(call.Release)
	end := recv(t, h.turnEnds, "turn 2 ends")
	assert.Equal(t, exitFinal, end.Outcome)
	assert.NotContains(t, logs.String(), "zombie")
}
