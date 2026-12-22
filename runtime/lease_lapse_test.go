package runtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// A node gives up a resident it can no longer prove it holds
// (docs/wake-path.md §2, W20): the lease ends at proven + LeaseTTL by the
// node's own clock (proven: the now of the last store call that gave or
// kept it), and once a renewal tick finds that end less than a renewal
// interval (LeaseTTL/3) plus the margin LeaseTTL/6 away, so that it cannot
// wait for the next tick, the resident is lost as a renewal that did not
// keep it is: its turn cancelled with errLeaseLost, nothing released, a
// lease_lost event with cause lapsed. With the harness's TTL of 30s and a
// tick every 10s, for a lease proven on a tick that is the second failed
// renewal in a row, at 20s, ten seconds before another node may claim; for
// one proven between ticks the verdict comes with at least 5s left and the
// cancel, after a renewal call of at most 2.5s, at least 2.5s before.

// lapseHarness is a node whose renewals are reported (renewSpy), whose
// events are recorded, and whose renewal loop says when each renewal's
// verdicts and the lapse check are done.
type lapseHarness struct {
	*harness
	spy     *renewSpy
	rec     *recordingActivity
	renewed chan struct{}
}

func newLapseHarness(t *testing.T, mod func(*Config), deps func(*Deps)) *lapseHarness {
	t.Helper()
	l := &lapseHarness{rec: &recordingActivity{}, renewed: make(chan struct{}, 64)}
	l.harness = newHarnessDeps(t, mod, func(d *Deps) {
		l.spy = &renewSpy{countingCoord: &countingCoord{Store: d.Coord}, renewals: make(chan renewal, 64)}
		d.Coord = l.spy
		d.Activity = l.rec
		if deps != nil {
			deps(d)
		}
	})
	l.node.hooks.renewed = func() { l.renewed <- struct{}{} }
	return l
}

// tick moves the clock by d, fires what is due and waits for the renewal
// tick to have run whole: its store call (when it made one) and its
// verdicts. It returns the store call's report, or nil when none was made.
func (l *lapseHarness) tick(d time.Duration, call bool) *renewal {
	l.t.Helper()
	l.clock.Advance(d)
	l.timers.Fire()
	var r *renewal
	if call {
		got := recv(l.t, l.spy.renewals, "the renewal's store call")
		r = &got
	}
	recv(l.t, l.renewed, "the renewal's verdicts")
	return r
}

// lapsed is the lease_lost events with cause lapsed for agentID.
func (l *lapseHarness) lost(agentID, cause string) []domain.NodeEvent {
	var out []domain.NodeEvent
	for _, e := range l.rec.of(domain.NodeEventLeaseLost) {
		if e.Fields[agentKey] == agentID && e.Fields[domain.NodeFieldCause] == cause {
			out = append(out, e)
		}
	}
	return out
}

// phaseOf is agentID's resident phase as the reflection serves it ("" when
// not resident).
func (l *lapseHarness) phaseOf(agentID string) string {
	for _, r := range l.node.Reflection().Residents {
		if r.AgentID == agentID {
			return r.Phase
		}
	}
	return ""
}

func (l *lapseHarness) proven(agentID string) time.Time {
	l.node.mu.Lock()
	defer l.node.mu.Unlock()
	r := l.node.residents[agentID]
	require.NotNil(l.t, r, "%s is resident", agentID)
	return r.proven
}

func notDone(t *testing.T, ctx context.Context, what string) {
	t.Helper()
	select {
	case <-ctx.Done():
		t.Fatalf("%s: the turn was cancelled: %v", what, context.Cause(ctx))
	default:
	}
}

// (1) A turn in its step whose renewals fail: at the second failed tick its
// context is cancelled, it ends lease_lost and commits nothing, nothing is
// released; the event says lapsed; the resident reads lost until its host
// unregisters it.
func TestFailingRenewalsGiveATurnUpAtTheMargin(t *testing.T) {
	h := newLapseHarness(t, nil, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1, held in the behavior")
	assert.Equal(t, t0, h.proven(f.root.ID), "proven by the claim's now")

	h.coord.FailNext("RenewLeases", nil)
	h.coord.FailNext("RenewLeases", nil)
	r := h.tick(ttl/3, true)
	require.True(t, domain.HasCode(r.err, domain.CodeUnavailable), "%v", r.err)
	notDone(t, call.Ctx, "one failed renewal, the lease's end twenty seconds away")
	assert.Empty(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed))

	tc.Activity() // the turn is busy: only the store keeps it from being renewed
	r = h.tick(ttl/3, true)
	require.True(t, domain.HasCode(r.err, domain.CodeUnavailable), "%v", r.err)
	recv(t, call.Ctx.Done(), "the second failed renewal gives the turn up")
	assert.ErrorIs(t, context.Cause(call.Ctx), errLeaseLost)
	ev := h.lost(f.root.ID, domain.LeaseLostCauseLapsed)
	require.Len(t, ev, 1, "one lease_lost, cause lapsed")
	assert.Equal(t, t0.Add(2*ttl/3), ev[0].At, "at the second tick after proven, with less than an interval and the margin (T/3 + T/6) left, by the node's clock")
	assert.Equal(t, domain.ResidentPhaseLost, h.phaseOf(f.root.ID), "lost until its host unregisters it")
	assert.Empty(t, h.lost(f.root.ID, domain.LeaseLostCauseNotKept))

	close(call.Release) // the step returns a final output anyway
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndLeaseLost), end.Outcome)
	assert.Equal(t, f.root.ID, recv(t, h.unregistered, "unregistered"))
	assert.Empty(t, h.spy.calls(), "nothing committed once the node could no longer prove the lease")
	assert.Empty(t, h.steps(f.root.ID, tc.Agent.Epoch))
	a := h.agent(f.root.ID)
	assert.Equal(t, nodeA, a.LeaseHolder, "nothing released: the lease runs out in the store")
	assert.Equal(t, t0.Add(ttl), *a.LeaseExpiresAt)
	assert.Equal(t, 0, h.node.Residents())
}

// (1b) The margin holds wherever between two ticks the lease was proven.
// At a tick a resident is given up iff it cannot afford to wait for the
// next: its lease ends in less than a renewal interval (T/3) plus the
// margin m = T/6. A claim lands anywhere between two ticks, so the number
// of failed renewals it survives depends on where: in the first half of an
// interval, two; in the second half, three, its lease's end being further
// off. Wherever it lands, at the verdict the lease's end is at least T/6
// away; and with the renewal at the giving-up tick hanging until its
// deadline (T/12), the turn is cancelled at least T/12 before the lease's
// end by the clock (the worst case, a claim just past half an interval:
// the verdict with T/6 + 100ms left, the cancel T/12 after it).
func TestTheMarginHoldsForALeaseProvenBetweenTwoTicks(t *testing.T) {
	const ms100 = 100 * time.Millisecond
	cases := []struct {
		off      time.Duration // the claim, after the tick at t0
		failures int           // the failed renewals it survives, the last giving it up
	}{
		{ms100, 2},         // kept at 10s (20.1s left), given up at 20s (10.1s left)
		{ttl/6 - ms100, 2}, // given up at 20s (14.9s left)
		{ttl/6 + ms100, 3}, // kept at 20s (15.1s left), given up at 30s (5.1s left)
		{ttl/3 - ms100, 3}, // given up at 30s (9.9s left)
	}
	for _, c := range cases {
		for _, hung := range []bool{false, true} {
			name := c.off.String()
			if hung {
				name += "/the_last_renewal_hangs_until_its_deadline"
			}
			t.Run(name, func(t *testing.T) {
				h := newLapseHarness(t, nil, nil)
				f := h.createForest(nil)
				h.bootDirect(f)
				h.start()
				h.beh.set(func(b *fakeBehavior) { b.gated = true })
				h.clock.Advance(c.off) // the claim lands off the renewal's ticks
				h.post(f, "hi", h.clock.Now())
				recv(t, h.beh.started, "Receive")
				call := recv(t, h.beh.steps, "step 1, held in the behavior")
				proven := t0.Add(c.off)
				require.Equal(t, proven, h.proven(f.root.ID), "proven by the claim's now")
				end := proven.Add(ttl)

				for k := 1; k <= c.failures; k++ {
					at := t0.Add(time.Duration(k) * ttl / 3) // the k-th tick, read on time
					left := end.Sub(at)
					last := k == c.failures
					if last && hung {
						waiting := h.coord.BlockNext("RenewLeases")
						h.clock.Set(at)
						h.timers.Fire()
						recv(t, waiting, "the renewal hangs in the store")
						h.clock.Advance(ttl / 12)
						h.timers.Fire() // its deadline
						require.Error(t, recv(t, h.spy.renewals, "the hung renewal").err)
						recv(t, h.renewed, "its verdicts")
					} else {
						h.coord.FailNext("RenewLeases", nil)
						h.clock.Set(at)
						h.timers.Fire()
						require.Error(t, recv(t, h.spy.renewals, "the failed renewal").err)
						recv(t, h.renewed, "its verdicts")
					}
					if !last {
						notDone(t, call.Ctx, "a failed renewal with time to wait for the next")
						assert.GreaterOrEqual(t, left, ttl/3+ttl/6, "kept: the lease's end at least an interval and the margin away")
						assert.Empty(t, h.rec.of(domain.NodeEventLeaseLost))
						continue
					}
					recv(t, call.Ctx.Done(), "the failed renewal that cannot wait for the next gives the turn up")
					cancelled := h.clock.Now()
					ev := h.lost(f.root.ID, domain.LeaseLostCauseLapsed)
					require.Len(t, ev, 1)
					assert.Equal(t, cancelled, ev[0].At, "the event is stamped at the cancel")
					// and says the verdict's instant and the lease's end, so a dump
					// after a brownout shows the margin at both
					assert.Equal(t, at.UTC().Format(time.RFC3339Nano), ev[0].Fields[domain.NodeFieldJudged], "the tick's reading it was judged by")
					assert.Equal(t, end.UTC().Format(time.RFC3339Nano), ev[0].Fields[domain.NodeFieldLeaseEnd], "the lease's end by this node's clock")
					assert.Less(t, left, ttl/3+ttl/6, "given up: less than an interval and the margin left at the verdict")
					assert.GreaterOrEqual(t, left, ttl/6, "at the verdict the lease's end is at least T/6 away")
					assert.GreaterOrEqual(t, end.Sub(cancelled), ttl/12, "the cancel at least T/12 before the lease's end")
					if !hung {
						assert.Equal(t, at, cancelled, "the verdict and the cancel at the tick")
					}
				}
				close(call.Release)
				assert.Equal(t, ended(domain.TurnEndLeaseLost), recv(t, h.turnEnds, "turn end").Outcome)
			})
		}
	}
}

// (1c) A tick that reads late by less than T/6 does not change how many
// failed renewals a resident proven on a tick survives: two, never one. A
// tick late by more than T/6 gives it up at the first failure: the stated
// limit, pinned here. The harness cannot fire a tick early (FakeTimers fire
// a timer only once it is due, and the renewal reads the clock itself); a
// tick that reads early relative to proven is a proven later than the tick
// it is measured from, which TestTheMarginHoldsForALeaseProvenBetweenTwoTicks
// covers (a claim 4.9s after a tick is a tick reading 4.9s early).
func TestALateTickDoesNotChangeTheFailuresSurvived(t *testing.T) {
	for _, c := range []struct {
		late     time.Duration
		failures int
	}{
		{ttl/6 - 100*time.Millisecond, 2},
		{ttl/6 + 100*time.Millisecond, 1},
	} {
		t.Run(c.late.String(), func(t *testing.T) {
			h := newLapseHarness(t, nil, nil)
			f := h.createForest(nil)
			h.bootDirect(f)
			h.start()
			h.beh.set(func(b *fakeBehavior) { b.gated = true })
			h.post(f, "hi", h.clock.Now())
			tc := recv(t, h.beh.started, "Receive")
			call := recv(t, h.beh.steps, "step 1")
			r := h.tick(ttl/3, true) // on time: kept
			require.NoError(t, r.err)
			proven := t0.Add(ttl / 3)
			require.Equal(t, proven, h.proven(f.root.ID), "proven by a kept renewal")

			// each later tick is due an interval after the last one read
			// (the loop re-arms from its tick) and reads c.late after that
			for k := 1; k <= c.failures; k++ {
				h.coord.FailNext("RenewLeases", nil)
				tc.Activity()
				r = h.tick(ttl/3+c.late, true)
				require.Error(t, r.err)
				if k < c.failures {
					notDone(t, call.Ctx, "a late tick's failed renewal")
					continue
				}
				recv(t, call.Ctx.Done(), "given up")
				require.Len(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed), 1)
			}
			close(call.Release)
			assert.Equal(t, ended(domain.TurnEndLeaseLost), recv(t, h.turnEnds, "turn end").Outcome)
		})
	}
}

// (2) One failed renewal followed by a kept one loses nothing, and the kept
// one moves proven: a failure at the next tick is again a whole interval
// from the margin.
func TestOneFailedRenewalThenAKeptOneLosesNothing(t *testing.T) {
	h := newLapseHarness(t, nil, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")

	h.coord.FailNext("RenewLeases", nil)
	r := h.tick(ttl/3, true)
	require.Error(t, r.err)
	tc.Activity()
	r = h.tick(ttl/3, true)
	require.NoError(t, r.err)
	assert.Equal(t, []string{f.root.ID}, r.kept)
	assert.Equal(t, t0.Add(2*ttl/3), h.proven(f.root.ID), "the kept renewal moved proven to its now")
	h.coord.FailNext("RenewLeases", nil)
	tc.Activity()
	r = h.tick(ttl/3, true)
	require.Error(t, r.err)
	notDone(t, call.Ctx, "a failure one interval after a kept renewal")
	assert.Empty(t, h.rec.of(domain.NodeEventLeaseLost))

	close(call.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	require.Len(t, h.steps(f.root.ID, tc.Agent.Epoch), 1, "the step committed")
}

// (3) A renewal that hangs is a failed renewal: the call runs under a
// deadline of LeaseTTL/12 on the node's timers, and the check after it
// judges by the tick's clock, so two hung renewals in a row give the turn
// up at the second tick, the verdict ten seconds before the lease's end and
// the cancel at most T/12 after it.
func TestARenewalThatHangsIsAFailedRenewal(t *testing.T) {
	logs := &lockedBuffer{}
	h := newLapseHarness(t, nil, func(d *Deps) {
		d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")

	// hang has the next renewal tick, toTick from now, hang in the store
	// until its deadline (LeaseTTL/12 after the tick) ends it.
	hang := func(toTick time.Duration) *renewal {
		t.Helper()
		waiting := h.coord.BlockNext("RenewLeases")
		h.clock.Advance(toTick)
		h.timers.Fire()
		recv(t, waiting, "the renewal hangs in the store")
		select {
		case r := <-h.spy.renewals:
			t.Fatalf("a hung renewal returned before its deadline: %+v", r)
		default:
		}
		h.clock.Advance(ttl / 12)
		h.timers.Fire() // the renewal's deadline, on the node's timers
		r := recv(t, h.spy.renewals, "the hung renewal, ended by its deadline")
		recv(t, h.renewed, "its verdicts")
		return &r
	}
	r := hang(ttl / 3) // the tick at 10s, its deadline at 12.5s
	assert.True(t, domain.HasCode(r.err, domain.CodeUnavailable), "%v", r.err)
	// the warning says the deadline ended it, apart from a store that refused
	assert.Contains(t, logs.String(), "renew leases ran past its deadline")
	assert.Contains(t, logs.String(), "deadline="+(ttl/12).String())
	assert.NotContains(t, logs.String(), "renew leases failed")
	notDone(t, call.Ctx, "one hung renewal")
	assert.Equal(t, t0.Add(ttl), h.leaseExpiry(f.root.ID), "extended nothing")
	assert.Empty(t, h.rec.of(domain.NodeEventLeaseLost))

	tc.Activity()
	r = hang(ttl/3 - ttl/12) // the tick at 20s, judged by its own clock reading
	assert.True(t, domain.HasCode(r.err, domain.CodeUnavailable), "%v", r.err)
	recv(t, call.Ctx.Done(), "the second hung renewal gives the turn up")
	assert.GreaterOrEqual(t, t0.Add(ttl).Sub(h.clock.Now()), ttl/12, "the cancel at least T/12 before the lease's end")
	ev := h.lost(f.root.ID, domain.LeaseLostCauseLapsed)
	require.Len(t, ev, 1)
	close(call.Release)
	assert.Equal(t, ended(domain.TurnEndLeaseLost), recv(t, h.turnEnds, "turn end").Outcome)
	assert.Equal(t, nodeA, h.agent(f.root.ID).LeaseHolder, "nothing released")
}

// (4) A renewal the store applied whose reply was lost: the node cannot
// tell it from one that never ran, so it gives the resident up at the
// margin although the store kept the lease. Nothing is released; the lease
// runs out in the store and the poll takes the actor afterwards. The safe
// side.
func TestARenewalAppliedWithItsReplyLostGivesTheResidentUp(t *testing.T) {
	h := newLapseHarness(t, nil, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	seq := h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")

	h.coord.FailNextAfterApply("RenewLeases", nil)
	h.coord.FailNextAfterApply("RenewLeases", nil)
	require.Error(t, h.tick(ttl/3, true).err)
	tc.Activity()
	require.Error(t, h.tick(ttl/3, true).err)
	recv(t, call.Ctx.Done(), "given up at the margin")
	require.Len(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed), 1)
	a := h.agent(f.root.ID)
	assert.Equal(t, nodeA, a.LeaseHolder)
	kept := t0.Add(2*ttl/3 + ttl)
	assert.Equal(t, kept, *a.LeaseExpiresAt, "the store kept the lease the node gave up")
	close(call.Release)
	assert.Equal(t, ended(domain.TurnEndLeaseLost), recv(t, h.turnEnds, "turn end").Outcome)
	assert.Equal(t, f.root.ID, recv(t, h.unregistered, "unregistered"))
	assert.Equal(t, nodeA, h.agent(f.root.ID).LeaseHolder, "nothing released")

	h.clock.Set(kept.Add(-time.Second))
	h.node.Kick()
	assert.Equal(t, 0, h.node.Residents(), "the poll cannot take it before the store's lease runs out")
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	h.clock.Set(kept)
	h.node.Kick()
	tc2 := recv(t, h.beh.started, "the poll takes the actor once the lease ran out")
	assert.Greater(t, tc2.Agent.Epoch, tc.Agent.Epoch)
	require.Len(t, tc2.Batch, 1)
	assert.Equal(t, seq, tc2.Batch[0].Seq, "the uncommitted batch is handed again")
	recv(t, h.beh.steps, "its step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end 2").Outcome)
}

// declineFor is DefaultPolicy that declines every batch of one agent, so a
// poll's claim of it is held for the policy (hold).
type declineFor struct {
	DefaultPolicy
	mu    sync.Mutex
	agent string
}

func (p *declineFor) ShouldClaim(a domain.Agent, cfg domain.WakeConfig, due, inbox []domain.Message, now time.Time) bool {
	p.mu.Lock()
	decline := a.ID == p.agent
	p.mu.Unlock()
	if decline {
		return false
	}
	return p.DefaultPolicy.ShouldClaim(a, cfg, due, inbox, now)
}

// (5) A resident between turns is given up by the same rule and the same
// path: in its idle hold, and held by the policy; the hold's lostCh case
// unregisters it and nothing is released.
func TestAResidentBetweenTurnsIsGivenUpAtTheMargin(t *testing.T) {
	for _, held := range []bool{false, true} {
		name := "idle_hold"
		if held {
			name = "held_by_policy"
		}
		t.Run(name, func(t *testing.T) {
			policy := &declineFor{}
			h := newLapseHarness(t, func(c *Config) { c.IdleHibernate = time.Hour }, func(d *Deps) { d.Policy = policy })
			f := h.createForest(nil)
			h.bootDirect(f)
			h.start()
			if held {
				policy.mu.Lock()
				policy.agent = f.root.ID
				policy.mu.Unlock()
				// the post raises no notice: a notice routed after the poll
				// below has the held resident ask again, and its phase reads
				// asking for that moment
				h.coord.DropWorkNotices(1)
				h.post(f, "hi", h.clock.Now())
				h.node.Kick() // the poll claims it, and the policy declines: held
			} else {
				h.post(f, "hi", h.clock.Now())
				recv(t, h.beh.started, "Receive")
				recv(t, h.beh.steps, "step")
				assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
			}
			recv(t, h.idles, "holding")
			want := domain.ResidentPhaseIdleHold
			if held {
				want = domain.ResidentPhaseHeldByPolicy
			}
			require.Equal(t, want, h.phaseOf(f.root.ID))
			proven := h.proven(f.root.ID)

			h.coord.FailNext("RenewLeases", nil)
			h.coord.FailNext("RenewLeases", nil)
			require.Error(t, h.tick(proven.Add(ttl/3).Sub(h.clock.Now()), true).err)
			assert.Equal(t, want, h.phaseOf(f.root.ID), "one failed renewal loses nothing")
			require.Error(t, h.tick(ttl/3, true).err)
			assert.Equal(t, f.root.ID, recv(t, h.unregistered, "the hold's lostCh case unregisters it"))
			require.Len(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed), 1)
			a := h.agent(f.root.ID)
			assert.Equal(t, nodeA, a.LeaseHolder, "nothing released")
			assert.Equal(t, proven.Add(ttl), *a.LeaseExpiresAt)
			assert.Equal(t, 0, h.node.Residents())
			assert.Empty(t, h.rec.of(domain.NodeEventHibernate), "given up, not hibernated")
		})
	}
}

// (6) A clock that jumps by the lease's time: a tick whose renewal is kept
// loses nothing (proven moves to the tick's now before the check); the same
// jump with a tick whose renewal fails loses the resident at that tick.
func TestAClockJumpLosesOnlyWhenTheRenewalFails(t *testing.T) {
	for _, fails := range []bool{false, true} {
		name := "kept"
		if fails {
			name = "failed"
		}
		t.Run(name, func(t *testing.T) {
			// no poll in the jump: it would re-host the lapsed lease (§4 T
			// e3), which is not this rule
			h := newLapseHarness(t, func(c *Config) { c.PollInterval = time.Hour }, nil)
			f := h.createForest(nil)
			h.bootDirect(f)
			h.start()
			h.beh.set(func(b *fakeBehavior) { b.gated = true })
			h.post(f, "hi", h.clock.Now())
			tc := recv(t, h.beh.started, "Receive")
			call := recv(t, h.beh.steps, "step 1")

			if fails {
				h.coord.FailNext("RenewLeases", nil)
			}
			h.clock.Advance(ttl)
			tc.Activity()
			r := h.tick(time.Second, true) // one tick, the one armed at the start
			if !fails {
				require.NoError(t, r.err)
				assert.Equal(t, []string{f.root.ID}, r.kept)
				notDone(t, call.Ctx, "the jump and a kept renewal")
				assert.Empty(t, h.rec.of(domain.NodeEventLeaseLost))
				close(call.Release)
				assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
				return
			}
			require.Error(t, r.err)
			recv(t, call.Ctx.Done(), "the jump and a failed renewal give the turn up at that tick")
			require.Len(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed), 1)
			close(call.Release)
			assert.Equal(t, ended(domain.TurnEndLeaseLost), recv(t, h.turnEnds, "turn end").Outcome)
		})
	}
}

// (7) A stalled turn the renewal no longer renews (not renewable) is given
// up at the margin too, a tick after the watchdog aborted it: the watchdog
// fires at the stall's end, which the renewals have kept up to, so it comes
// first; the lapse only marks the resident lost (the turn's cause stays the
// watchdog's), nothing is released, and the watchdog's end is written.
func TestAStalledTurnIsGivenUpAtTheMarginAfterTheWatchdog(t *testing.T) {
	const stallFor = 5 * time.Second
	h := newLapseHarness(t, func(c *Config) { c.StallTimeout = stallFor }, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1, silent from here on")

	h.tick(ttl/3, false) // stalled: no store call for it
	recv(t, call.Ctx.Done(), "the watchdog aborts the stalled turn")
	assert.ErrorIs(t, context.Cause(call.Ctx), errWatchdogAbort)
	assert.Empty(t, h.rec.of(domain.NodeEventLeaseLost), "the lease's end is still twenty seconds away")
	assert.Equal(t, t0.Add(ttl), h.leaseExpiry(f.root.ID), "not renewed")

	h.tick(ttl/3, false)
	require.Len(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed), 1, "given up at the margin, unrenewed")
	assert.Equal(t, domain.ResidentPhaseLost, h.phaseOf(f.root.ID))
	assert.ErrorIs(t, context.Cause(call.Ctx), errWatchdogAbort, "the first cancel's cause stands")

	close(call.Release)
	assert.Equal(t, ended(domain.TurnEndWatchdog), recv(t, h.turnEnds, "turn end").Outcome)
	assert.Equal(t, f.root.ID, recv(t, h.unregistered, "unregistered"))
	a := h.agent(f.root.ID)
	assert.Equal(t, nodeA, a.LeaseHolder, "nothing released")
	rows := h.turnCrashedRows(f.session.ID)
	require.Len(t, rows, 1, "the watchdog's end is on the ledger: the store's lease was still the node's")
	assert.Equal(t, domain.TurnEndWatchdog, rows[0].Reason)
}

// The lease_lost of a renewal that did not keep the lease says not_kept.
func TestALeaseNotKeptSaysSo(t *testing.T) {
	h := newLapseHarness(t, nil, func(d *Deps) { d.Coord = deafCoord{d.Coord} })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	h.clock.Advance(ttl + time.Second)
	_, ok, err := h.coord.ClaimAgent(context.Background(), f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	r := h.tick(0, true)
	require.NoError(t, r.err)
	assert.Empty(t, r.kept)
	recv(t, call.Ctx.Done(), "cancelled")
	require.Len(t, h.lost(f.root.ID, domain.LeaseLostCauseNotKept), 1)
	assert.Empty(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed), "one event: the lapse check does not judge it again")
	close(call.Release)
	recv(t, h.turnEnds, "turn end")
}

// ---- two nodes ----------------------------------------------------------------

// insideBehavior counts, per actor, the calls inside the behavior on every
// node at once (it is shared by the nodes), and records when each node's
// turns entered and left it. A node named in honours blocks in its step
// until its context is done, then returns: a behavior that honours its
// cancel. Every other node's step is final at once.
type insideBehavior struct {
	mu      sync.Mutex
	clock   domain.Clock
	inside  map[string]int
	most    int
	entered chan string // the node of each step entered
	left    chan string // the node of each step left
}

func newInsideBehavior(clock domain.Clock) *insideBehavior {
	return &insideBehavior{clock: clock, inside: map[string]int{}, entered: make(chan string, 16), left: make(chan string, 16)}
}

// nodeBehavior is one node's face of the shared insideBehavior.
type nodeBehavior struct {
	b       *insideBehavior
	node    string
	honours bool
}

type nodeTurn struct {
	nb  nodeBehavior
	act domain.Activation
}

func (nb nodeBehavior) Receive(_ context.Context, act domain.Activation) (domain.Turn, error) {
	return &nodeTurn{nb: nb, act: act}, nil
}

func (t *nodeTurn) Step(ctx context.Context, merged []domain.Message) (domain.Step, error) {
	b, id := t.nb.b, t.act.Agent.ID
	b.mu.Lock()
	b.inside[id]++
	b.most = max(b.most, b.inside[id])
	b.mu.Unlock()
	b.entered <- t.nb.node
	defer func() {
		b.mu.Lock()
		b.inside[id]--
		b.mu.Unlock()
		b.left <- t.nb.node
	}()
	if t.nb.honours {
		<-ctx.Done()
		return domain.Step{}, ctx.Err()
	}
	return domain.Step{Recorded: json.RawMessage(`[]`), Done: true}, nil
}

// (8) Across two nodes: node A's renewals fail while its turn is in its
// step, and its behavior honours its context. A gives the turn up at the
// margin and its step leaves the behavior then; node B's claim succeeds only
// once the lease has run out in the store, a renewal interval later, and
// its turn takes the message. The two are never in the behavior at once.
func TestTwoNodesNeverRunATurnOfOneActorAtOnceWhenRenewalsFail(t *testing.T) {
	coord := memory.NewCoordinationStore()
	eph := memory.NewEphemeralStore()
	clock := memory.NewClock(t0)
	beh := newInsideBehavior(clock)
	cfg := func(name string) Config {
		return Config{NodeID: name, LeaseTTL: ttl, PollInterval: time.Second, MaxResidents: 4,
			IdleHibernate: 4 * time.Minute, OutboxMaxLen: 100, DeltaMaxLen: 100, StreamTTL: time.Hour}
	}
	type running struct {
		node   *Node
		timers *FakeTimers
		ticks  *tickHandle
		ends   chan turnEnd
		cancel context.CancelFunc
		done   chan error
	}
	start := func(name string, honours bool) *running {
		r := &running{timers: NewFakeTimers(clock), ends: make(chan turnEnd, 16), done: make(chan error, 1)}
		r.node = New(cfg(name), Deps{Coord: coord, Streams: eph, Behavior: nodeBehavior{b: beh, node: name, honours: honours},
			Clock: clock, Timers: r.timers, Logger: slog.New(slog.DiscardHandler)})
		r.node.hooks.turnEnd = func(id string, epoch int64, o turnExit) { r.ends <- turnEnd{id, epoch, o} }
		r.ticks = newTickHandle(t, clock, r.timers, r.node)
		ctx, cancel := context.WithCancel(context.Background())
		r.cancel = cancel
		go func() { r.done <- r.node.Run(ctx) }()
		recv(t, r.node.Ready(), name+" ready")
		t.Cleanup(func() {
			cancel()
			select {
			case err := <-r.done:
				assert.NoError(t, err)
			case <-time.After(waitFor):
				t.Errorf("%s did not stop", name)
			}
		})
		return r
	}

	h := &harness{t: t, coord: coord, store: coord, eph: eph, clock: clock, beh: newFakeBehavior()}
	f := h.createForest(nil)
	h.bootDirect(f)
	a := start(nodeA, true)
	seq := h.post(f, "hi", clock.Now())
	require.Equal(t, nodeA, recv(t, beh.entered, "node A's step enters the behavior"))
	claimed := h.agent(f.root.ID)
	require.Equal(t, nodeA, claimed.LeaseHolder)

	for range 2 {
		coord.FailNext("RenewLeases", nil)
	}
	// two renewal ticks in order, each whole (call, verdict, lapse check)
	// before the clock moves again: the first failure is the first tick's,
	// judged at 10s, the second the second's, judged at 20s
	a.ticks.Tick(ttl / 3)
	a.ticks.Tick(ttl / 3)
	require.Equal(t, nodeA, recv(t, beh.left, "node A's step leaves the behavior, given up at the margin"))
	leftAt := clock.Now()
	end := recv(t, a.ends, "node A's turn ends")
	assert.Equal(t, ended(domain.TurnEndLeaseLost), end.Outcome)

	b := start(nodeB, false)
	clock.Set(t0.Add(ttl - time.Second))
	b.node.Kick()
	assert.Equal(t, 0, b.node.Residents(), "node B cannot claim before the lease's end in the store")
	clock.Set(t0.Add(ttl))
	b.node.Kick()
	require.Equal(t, nodeB, recv(t, beh.entered, "node B's step enters the behavior"))
	assert.GreaterOrEqual(t, clock.Now().Sub(leftAt), ttl/3, "a whole renewal interval between A leaving and B's claim")
	require.Equal(t, nodeB, recv(t, beh.left, "node B's step leaves"))
	assert.Equal(t, exitFinal, recv(t, b.ends, "node B's turn ends").Outcome)

	beh.mu.Lock()
	most := beh.most
	beh.mu.Unlock()
	assert.Equal(t, 1, most, "the two nodes were never in the behavior at once")
	var consumed int
	cur := h.agent(f.root.ID)
	for ep := claimed.Epoch; ep <= cur.Epoch; ep++ {
		for _, st := range h.steps(f.root.ID, ep) {
			for _, s := range st.Processed {
				if s == seq {
					consumed++
				}
			}
		}
	}
	assert.Equal(t, 1, consumed, "the message is consumed once, by node B")
}

// The renewal tick gives its lapsed residents up before it reads the store's
// clock: a clock read that hangs in the store (up to its own deadline) never
// holds the lease's safety step back. The resident whose second renewal
// failed is lost by the time the clock read is waiting.
func TestTheClockReadNeverHoldsTheLapseBack(t *testing.T) {
	var coord *memory.CoordinationStore
	h := newLapseHarness(t, nil, func(d *Deps) {
		coord = d.Coord.(*renewSpy).countingCoord.Store.(*memory.CoordinationStore)
		d.StoreClock = coord
	})
	coord.SetClock(h.clock)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1, held in the behavior")

	h.coord.FailNext("RenewLeases", nil)
	h.coord.FailNext("RenewLeases", nil)
	h.tick(ttl/3, true)
	assert.Empty(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed))

	tc.Activity()
	waiting := coord.BlockNext("StoreNow")
	h.clock.Advance(ttl / 3)
	h.timers.Fire()
	recv(t, h.spy.renewals, "the second failed renewal")
	recv(t, waiting, "the clock read hangs in the store")
	require.Len(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed), 1, "the lapse ran before the clock read")
	recv(t, call.Ctx.Done(), "and gave the turn up")

	h.clock.Advance(ttl / 12) // the clock read's deadline
	h.timers.Fire()
	recv(t, h.renewed, "the tick ends")
	close(call.Release)
}

// (1c) A resident given up is never renewed, however long its host takes to
// unregister it: a host still in a store call, or a turn's step that has
// not yet returned, leaves it in the table, and a renewal that asked for it
// would extend in the store a lease this node no longer counts as its own,
// keeping another node from claiming the actor (the closed store's flake,
// docs/flakes.md: RenewLeases called at every tick after the give-up).
func TestAResidentGivenUpIsNotRenewedBeforeItsHostUnregistersIt(t *testing.T) {
	h := newLapseHarness(t, nil, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1, held in the behavior")

	h.coord.FailNext("RenewLeases", nil)
	h.coord.FailNext("RenewLeases", nil)
	h.tick(ttl/3, true)
	tc.Activity()
	h.tick(ttl/3, true)
	recv(t, call.Ctx.Done(), "the second failed renewal gives the turn up")
	require.Equal(t, domain.ResidentPhaseLost, h.phaseOf(f.root.ID), "given up, its step still held")

	// the store is back and the step shows activity, but the lease is not ours.
	// The tick lands on the lease's end in the store, where the poll may
	// claim the actor afresh (a new resident, rightly renewed): its claims
	// fail at this tick, and a later claim's turn runs through.
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Done: true})
	for range 3 {
		h.coord.FailNext("ClaimDue", nil)
	}
	tc.Activity()
	h.tick(ttl/3, false)
	select {
	case r := <-h.spy.renewals:
		t.Errorf("a renewal after the give-up asked the store for the lease; kept %v", r.kept)
	default:
	}

	close(call.Release)
	recv(t, h.turnEnds, "turn end")
	assert.Equal(t, f.root.ID, recv(t, h.unregistered, "unregistered"))
}
