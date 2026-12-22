package runtime

import (
	"context"
	"github.com/loaapp/arbor/domain/coordtest"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// K-14: the renewal call runs under a deadline of LeaseTTL/12 on the node's
// timers (renewCallDeadline), and one that runs past it is a failed renewal.
// A store that answers more slowly than that is, to the node, a store that
// fails: a "slow" renewal here is one that does not return until its
// deadline's timer is fired (memory.BlockNext) by moving the injected clock,
// so nothing waits on the wall clock. These tests pin the edges the lapse's
// own tests (lease_lapse_test.go, TestARenewalThatHangsIsAFailedRenewal: one
// resident, two hung ticks) leave: many residents at once and what happens
// to their actors afterwards, a slow tick between fast ones, and the
// deadline's size under another LeaseTTL.

// residentsHeld has n forests resident on the node, each with a turn held in
// its step, and returns each one's turn and held step by agent id.
type heldResident struct {
	f    forest
	tc   domain.Activation
	call stepCall
}

func (l *lapseHarness) residentsHeld(n int) []*heldResident {
	l.t.Helper()
	l.beh.set(func(b *fakeBehavior) { b.gated = true })
	var all []*heldResident
	for range n {
		f := l.createForest(nil)
		l.bootDirect(f)
		all = append(all, &heldResident{f: f})
	}
	l.start()
	byID := map[string]*heldResident{}
	for _, r := range all {
		byID[r.f.root.ID] = r
		l.post(r.f, "hi", l.clock.Now())
	}
	for range n {
		tc := recv(l.t, l.beh.started, "Receive")
		byID[tc.Agent.ID].tc = tc
	}
	for range n {
		call := recv(l.t, l.beh.steps, "a step, held in the behavior")
		byID[call.AgentID].call = call
	}
	return all
}

// hangTick moves the clock toTick to the next renewal tick, has the renewal
// hang in the store, and ends it at its deadline d after the tick.
func (l *lapseHarness) hangTick(toTick, d time.Duration) renewal {
	l.t.Helper()
	waiting := l.coord.BlockNext("RenewLeases")
	l.clock.Advance(toTick)
	l.timers.Fire()
	recv(l.t, waiting, "the renewal hangs in the store")
	select {
	case r := <-l.spy.renewals:
		l.t.Fatalf("a hung renewal returned before its deadline: %+v", r)
	default:
	}
	l.clock.Advance(d)
	l.timers.Fire()
	r := recv(l.t, l.spy.renewals, "the hung renewal, ended by its deadline")
	recv(l.t, l.renewed, "its verdicts")
	return r
}

// (a) Renewals slower than the deadline on every tick: at the second tick
// the node gives up every resident at once (one lease_lost, cause lapsed,
// each, nothing released); the leases run out in the store at their end and
// not before; the actors are claimable again only then, at a newer epoch,
// and the given-up turns' epoch is fenced.
func TestRenewalsSlowerThanTheDeadlineGiveEveryResidentUpAtOnce(t *testing.T) {
	h := newLapseHarness(t, nil, nil)
	held := h.residentsHeld(3)
	for _, r := range held {
		assert.Equal(t, t0.Add(ttl), h.leaseExpiry(r.f.root.ID))
	}

	r := h.hangTick(ttl/3, ttl/12)
	assert.True(t, domain.HasCode(r.err, domain.CodeUnavailable), "%v", r.err)
	for _, x := range held {
		notDone(t, x.call.Ctx, "one slow renewal, "+x.f.root.ID)
	}
	assert.Empty(t, h.rec.of(domain.NodeEventLeaseLost), "nothing given up after one slow tick")

	for _, x := range held {
		x.tc.Activity()
	}
	h.hangTick(ttl/3-ttl/12, ttl/12) // the second tick, at 20s by the tick's own reading
	for _, x := range held {
		recv(t, x.call.Ctx.Done(), "the second slow renewal gives "+x.f.root.ID+" up")
		assert.ErrorIs(t, context.Cause(x.call.Ctx), errLeaseLost)
		require.Len(t, h.lost(x.f.root.ID, domain.LeaseLostCauseLapsed), 1, "one lease_lost, cause lapsed, for each")
		assert.Equal(t, nodeA, h.agent(x.f.root.ID).LeaseHolder, "nothing released")
		assert.Equal(t, t0.Add(ttl), h.leaseExpiry(x.f.root.ID), "the lease extended by nothing")
	}
	assert.Len(t, h.rec.of(domain.NodeEventLeaseLost), 3, "exactly the three residents, no other event")
	assert.GreaterOrEqual(t, t0.Add(ttl).Sub(h.clock.Now()), ttl/12, "the cancel at least T/12 before the leases' end")

	for _, x := range held {
		close(x.call.Release)
	}
	for _, x := range held {
		assert.Equal(t, ended(domain.TurnEndLeaseLost), h.turnEndOf(x.f.root.ID, "turn end").Outcome)
	}

	// the leases are the store's until they run out: no one claims one early,
	// everyone does at the end, once, at a newer epoch
	h.clock.Set(t0.Add(ttl - time.Nanosecond))
	for _, x := range held {
		_, ok, err := h.store.ClaimAgent(t.Context(), x.f.root.ID, nodeB, ttl, h.clock.Now())
		require.NoError(t, err)
		assert.False(t, ok, "%s is not claimable before its lease has run out", x.f.root.ID)
	}
	h.clock.Set(t0.Add(ttl))
	for _, x := range held {
		c, ok, err := h.store.ClaimAgent(t.Context(), x.f.root.ID, nodeB, ttl, h.clock.Now())
		require.NoError(t, err)
		require.True(t, ok, "%s is claimable once its lease has run out", x.f.root.ID)
		assert.Greater(t, c.Agent.Epoch, x.tc.Agent.Epoch)
		_, again, err := h.store.ClaimAgent(t.Context(), x.f.root.ID, nodeA, ttl, h.clock.Now())
		require.NoError(t, err)
		assert.False(t, again, "a second claim of %s is refused: one holder", x.f.root.ID)
		err = coordtest.CommitStamped(t.Context(), h.store, nil, domain.StepCommit{AgentID: x.f.root.ID, Epoch: x.tc.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentRunning, Done: true}}, h.clock.Now())
		require.Error(t, err, "the given-up turn's epoch is fenced")
		assert.True(t, domain.HasCode(err, "conflict"), "%v", err)
	}
	select {
	case tc := <-h.beh.started:
		t.Fatalf("node A started a turn of %s again", tc.Agent.ID)
	default:
	}
}

// (b) A slow renewal on one tick and an in-time one on the next loses
// nothing, however often it alternates: the in-time one moves proven, so
// every slow tick is again a whole interval from the margin. (Two slow ones
// in a row are (a).)
func TestASlowRenewalBetweenInTimeOnesLosesNothing(t *testing.T) {
	h := newLapseHarness(t, nil, nil)
	held := h.residentsHeld(2)
	touch := func() {
		for _, x := range held {
			x.tc.Activity()
		}
	}
	toTick := ttl / 3 // to the next tick: the clock stands at the last tick, or its deadline past it
	for range 3 {
		touch()
		r := h.hangTick(toTick, ttl/12) // the slow tick
		require.Error(t, r.err)
		for _, x := range held {
			notDone(t, x.call.Ctx, "a slow renewal after an in-time one")
		}
		touch()
		next := h.tick(ttl/3-ttl/12, true) // the in-time tick, ttl/3 after the slow one's
		require.NoError(t, next.err)
		assert.ElementsMatch(t, []string{held[0].f.root.ID, held[1].f.root.ID}, next.kept)
		for _, x := range held {
			assert.Equal(t, h.clock.Now(), h.proven(x.f.root.ID), "the in-time renewal moved proven")
			notDone(t, x.call.Ctx, "an in-time renewal after a slow one")
		}
		toTick = ttl / 3
	}
	assert.Empty(t, h.rec.of(domain.NodeEventLeaseLost), "no resident given up")
	for _, x := range held {
		close(x.call.Release)
	}
	for _, x := range held {
		assert.Equal(t, exitFinal, h.turnEndOf(x.f.root.ID, "turn end").Outcome)
		require.Len(t, h.steps(x.f.root.ID, x.tc.Agent.Epoch), 1, "the step committed")
	}
}

// (c) The deadline is LeaseTTL/12 as configured: a renewal still hangs one
// nanosecond before it and has ended at it, whatever the TTL, and the
// warning names that deadline.
func TestTheRenewalDeadlineIsATwelfthOfTheConfiguredLeaseTTL(t *testing.T) {
	for _, lease := range []time.Duration{12 * time.Second, 30 * time.Second, 90 * time.Second} {
		t.Run(lease.String(), func(t *testing.T) {
			logs := &lockedBuffer{}
			h := newLapseHarness(t, func(c *Config) { c.LeaseTTL = lease }, func(d *Deps) {
				d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			})
			held := h.residentsHeld(1)
			d := lease / 12

			waiting := h.coord.BlockNext("RenewLeases")
			h.clock.Advance(lease / 3) // the tick
			h.timers.Fire()
			recv(t, waiting, "the renewal hangs in the store")

			h.clock.Advance(d - time.Nanosecond)
			h.timers.Fire()
			select {
			case r := <-h.spy.renewals:
				t.Fatalf("the renewal ended one nanosecond before its deadline %s: %+v", d, r)
			default:
			}
			assert.NotContains(t, logs.String(), "ran past its deadline")
			notDone(t, held[0].call.Ctx, "a renewal still within its deadline")

			h.clock.Advance(time.Nanosecond)
			h.timers.Fire()
			r := recv(t, h.spy.renewals, "the renewal ended at its deadline")
			recv(t, h.renewed, "its verdicts")
			assert.True(t, domain.HasCode(r.err, domain.CodeUnavailable), "%v", r.err)
			assert.Contains(t, logs.String(), "renew leases ran past its deadline")
			assert.Contains(t, logs.String(), "deadline="+d.String())
			close(held[0].call.Release)
		})
	}
}
