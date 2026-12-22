package runtime

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// leases renews the leases at LeaseTTL/3 that still deserve it (renewable)
// and consumes evict notices. A held agent missing from a renewal is a
// zombie; an evict for a higher epoch means another node took the agent;
// a resident whose lease the node can no longer prove (lapse: its end
// within one renewal interval by the node's clock, renewals having failed)
// is given up before another node may claim it. Each cancels the
// resident's turn without releasing anything.
// renew is the first tick, armed by Run. An evict watch lost under a live
// node is reopened (watch); while it is down the renewal is what finds a
// resident another node took, as it does for a dropped notice, so there is
// nothing to catch up on when it is back.
// errRenewDeadline ends a renewal that took longer than renewCallDeadline,
// LeaseTTL/12 (renewDeadline).
var errRenewDeadline = errors.New("the renewal ran past its deadline")

func (n *Node) leases(ctx context.Context, evict <-chan domain.EvictNotice, renew <-chan time.Time) {
	defer n.wg.Done()
	interval := n.cfg.LeaseTTL / 3
	w := newWatch(loopLeases, watchEvict, n.d.Coord.WatchEvict, evict)
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-w.ch:
			if !ok {
				if ctx.Err() != nil {
					return
				}
				w.lost(ctx, n)
				continue
			}
			n.onEvict(ctx, e)
		case <-w.retry:
			if w.reopen(ctx, n) {
				n.watchHook(w.name, "restored")
			}
			n.pass(loopLeases, nil)
		case <-renew:
			// Re-armed before renewing, from the tick: the cadence does not
			// drift by how long a renewal takes, and a renewal observed (a
			// store call, a test spy) always has the next tick armed already.
			renew = n.loopTimer(loopLeases, interval)
			n.renew(ctx)
			n.pass(loopLeases, nil)
		}
	}
}

// renewOutcome is the value of renew.outcome (telemetry.MetricRuntimeRenewTime)
// for a renewal call that returned err, late when it ran past its deadline.
func renewOutcome(err error, late bool) string {
	switch {
	case err == nil:
		return "ok"
	case late:
		return "deadline"
	}
	return "failed"
}

func (n *Node) renew(ctx context.Context) {
	if n.hooks.renewed != nil {
		defer n.hooks.renewed()
	}
	now := n.d.Clock.Now()
	// Last of the tick, whether or not a renewal was made, the node's clock is
	// compared with the store's (clock.go). Its defer is declared first so it
	// runs after lapse's: a clock read that hangs (up to its own deadline)
	// never holds the lease's safety step back.
	defer n.compareClock(ctx)
	// Whatever the renewal comes to (kept, not kept, failed, or none made),
	// every resident is judged against the tick's clock afterwards (lapse),
	// the ones it did not ask for among them.
	defer n.lapse(ctx, now)
	stall, _ := n.turnLimits()
	n.mu.Lock()
	ids := make([]string, 0, len(n.residents))
	// the residents as snapshotted: the verdict below is about these, not
	// about whoever holds the id by the time the store answers (a resident
	// that hibernated meanwhile may have been replaced by a fresh claim at a
	// newer epoch, which the renewal knows nothing about)
	snap := make(map[string]*resident, len(n.residents))
	proven := make(map[string]time.Time, len(n.residents))
	for id, r := range n.residents {
		if !r.renewable(now, stall) {
			continue // the turn shows no activity: let the lease expire by TTL
		}
		ids = append(ids, id)
		snap[id] = r
		proven[id] = r.proven
	}
	n.mu.Unlock()
	if len(ids) == 0 {
		return
	}
	call, stop := n.renewDeadline(ctx)
	began := n.d.Clock.Now()
	kept, err := n.d.Coord.RenewLeases(call, n.cfg.NodeID, ids, n.cfg.LeaseTTL, now)
	took := n.d.Clock.Now().Sub(began)
	late := errors.Is(context.Cause(call), errRenewDeadline)
	stop()
	n.d.Metrics.Renewed(ctx, renewOutcome(err, late), took)
	if err != nil {
		if late {
			// said apart from a store that refused: a slow store makes
			// every node give its residents up within two ticks
			n.d.Logger.WarnContext(ctx, "renew leases ran past its deadline; counted as a failed renewal",
				slog.Duration("deadline", renewCallDeadline(n.cfg.LeaseTTL)), slog.Int("residents", len(ids)), slog.Any("error", err))
			return
		}
		if n.observeCall(ctx, "renew leases", err) {
			n.d.Logger.WarnContext(ctx, "renew leases failed", slog.Any("error", err))
		}
		return
	}
	n.observeCall(ctx, "renew leases", nil)
	alive := make(map[string]bool, len(kept))
	for _, id := range kept {
		alive[id] = true
	}
	// A kept lease ends at now + LeaseTTL in the store. A call that gave or
	// kept the same lease while this one was in flight (a re-claim, a
	// re-host's own renewal) moved proven meanwhile, and which of the two
	// the store applied last is not known here: the earlier of the two is
	// the one the node can prove.
	n.mu.Lock()
	for _, id := range ids {
		if r := snap[id]; alive[id] && (r.proven.Equal(proven[id]) || now.Before(r.proven)) {
			r.proven = now
		}
	}
	n.mu.Unlock()
	for _, id := range ids {
		if alive[id] {
			continue
		}
		r := snap[id]
		n.mu.Lock()
		current := n.residents[id] == r
		epoch := r.epoch
		n.mu.Unlock()
		if !current {
			continue // gone since the snapshot (hibernated, unregistered, re-hosted): not this renewal's to judge
		}
		if n.agentClosed(ctx, id) {
			// The agent was closed while it was still a resident, by a hand
			// this node's own step was not (model.md §7e, the soak rerun
			// 2026-10-02; a close this node commits stands its host down at
			// once, turn.go host): the renewal rightly does not keep a lease
			// the store no longer honours for a closed agent. That is not a
			// zombie (no one stole the lease; nothing is wrong), so it
			// unregisters quietly, at Info, with no lease-lost node event.
			n.d.Logger.InfoContext(ctx, "agent closed; lease not renewed",
				slog.String(string(telemetry.KeyAgentID), id), slog.Int64(string(telemetry.KeyTurnEpoch), epoch))
			n.lose(r)
			continue
		}
		n.d.Logger.WarnContext(ctx, "lease not renewed; resident is a zombie",
			slog.String(string(telemetry.KeyAgentID), id), slog.Int64(string(telemetry.KeyTurnEpoch), epoch))
		f := agentFields(id, r.session, epoch)
		f[domain.NodeFieldCause] = domain.LeaseLostCauseNotKept
		n.emit(domain.NodeEventLeaseLost, f)
		n.lose(r)
	}
}

// lapseMargin is m, how far the lease's end must still be once the next
// renewal tick has come for a resident to wait for it. At a tick (now, its
// clock reading) a resident is given up iff it cannot afford to wait for
// the next tick: its lease ends (proven + LeaseTTL) less than one renewal
// interval (LeaseTTL/3) plus m from now, that is with less than LeaseTTL/2
// left. Why m = LeaseTTL/6 (5 s at the defaults):
//   - proven falls anywhere between two ticks (a claim, a re-claim), so
//     judging only whether the end is within one interval (the first rule,
//     2026-11-12) left a margin anywhere in (0, T/3]: a claim 100 ms after a
//     tick was given up 100 ms before its lease's end. Asking one interval
//     further ahead keeps at least m at the verdict: a resident kept at a
//     tick has at least T/3 + m left, so the next tick, an interval on,
//     still finds at least m.
//   - a resident proven by a renewal sits half an interval off that line
//     either way: at the next tick it has 2T/3 left (kept), at the one after
//     T/3 (given up, a renewal interval before its end). A tick that reads
//     late or early by less than m crosses neither, so such a resident
//     survives two failed renewals, never one; a tick later than m gives it
//     up at the first failure, the stated limit.
//   - a resident claimed in the second half of an interval keeps T/3 + m or
//     more at the second tick after its claim, so it survives three.
//
// With the cancel at most renewCallDeadline after the verdict, a node gives
// a resident up at least LeaseTTL/12 (2.5 s at the defaults) before its
// lease's end by its own clock, usually a renewal interval (10 s) before;
// nodes' clocks may differ by less than LeaseTTL/12, and a deployment that
// wants more raises LeaseTTL.
func lapseMargin(ttl time.Duration) time.Duration { return ttl / 6 }

// renewCallDeadline is d, how long a renewal call may take before it is a
// failed renewal (renewDeadline): LeaseTTL/12 (2.5 s at the defaults). The
// lapse judges by the tick's clock reading but cancels once the call has
// returned, so the cancel lands up to d after the verdict; with at least
// lapseMargin (T/6) left at the verdict, d = T/12 leaves the cancel at least
// T/12 before the lease's end.
func renewCallDeadline(ttl time.Duration) time.Duration { return ttl / 12 }

// lapse gives up every resident the node can no longer prove it holds at
// now, the renewal tick's clock reading: one whose lease ends (proven +
// LeaseTTL, by this node's clock) less than a renewal interval
// (LeaseTTL/3) plus lapseMargin, plus the last measured skew against the
// store's clock capped at skewCap (skewLocked), from now, so that it cannot
// afford to wait for the next tick. It is lost as a renewal that did not keep it is (lose:
// its turn cancelled with errLeaseLost, its host told by lostCh, nothing
// released), with a lease_lost event whose cause is lapsed. After a kept
// renewal it finds nothing, since the renewal has just moved proven; with
// renewals failing it finds a resident proven on a tick at the second
// failed tick (one claimed in the second half of an interval at the third),
// and it finds a resident the renewal passes over (a stalled turn, a
// re-host waiting for its previous host) the same way. A resident already
// lost (another verdict, the sweeper's close) is not judged again. Each is
// judged and marked lost in one section of n.mu, so the verdict is about the
// resident whose proven it read: one that a re-claim proved since is not
// given up.
func (n *Node) lapse(ctx context.Context, now time.Time) {
	ttl := n.cfg.LeaseTTL
	type gone struct {
		r      *resident
		epoch  int64
		proven time.Time
	}
	var lapsed []gone
	n.mu.Lock()
	// the margin widens by the last measured skew (skewLocked): a node whose
	// clock differs from the store's gives a resident up that much sooner
	line := now.Add(ttl/3 + lapseMargin(ttl) + n.skewLocked())
	for _, r := range n.residents {
		if r.lost || !domain.LeaseEnd(r.proven, ttl).Before(line) { // the store's end, as it wrote it
			continue
		}
		lapsed = append(lapsed, gone{r, r.epoch, r.proven})
		n.loseLocked(r)
	}
	n.mu.Unlock()
	for _, g := range lapsed {
		n.d.Logger.WarnContext(ctx, "lease no longer proven by this node's clock; giving the resident up",
			slog.String(string(telemetry.KeyAgentID), g.r.id), slog.Int64(string(telemetry.KeyTurnEpoch), g.epoch),
			slog.Time("proven", g.proven), slog.Time("lease_end", domain.LeaseEnd(g.proven, ttl)))
		f := agentFields(g.r.id, g.r.session, g.epoch)
		f[domain.NodeFieldCause] = domain.LeaseLostCauseLapsed
		// the event is stamped at the cancel, after the renewal call: the
		// verdict's instant and the lease's end say the margin at both
		f[domain.NodeFieldJudged] = now.UTC().Format(time.RFC3339Nano)
		f[domain.NodeFieldLeaseEnd] = domain.LeaseEnd(g.proven, ttl).UTC().Format(time.RFC3339Nano)
		n.emit(domain.NodeEventLeaseLost, f)
	}
}

// renewDeadline is ctx ended renewCallDeadline from now on the node's timers (as
// the watchdog ends a turn: a timer of Deps.Timers that cancels a context,
// never the wall clock), so a renewal that hangs is a failed renewal, over
// in time for the lapse check to judge it at the same tick. stop takes the
// timer back and lets its goroutine go.
func (n *Node) renewDeadline(ctx context.Context) (call context.Context, stop func()) {
	call, cancel := context.WithCancelCause(ctx)
	timer, untime := n.timer(renewCallDeadline(n.cfg.LeaseTTL))
	go func() {
		select {
		case <-timer:
			cancel(errRenewDeadline)
		case <-call.Done():
		}
	}()
	return call, func() {
		untime()
		cancel(nil)
	}
}

// renewable says whether r's lease is renewed now: the lease follows the
// turn's activity (model.md §7.2). A resident between turns (held in the
// idle window, or claimed and held for the wake policy) is renewed: the
// node holds it on purpose (host clears act after a final turn, so even a
// park after a watchdog abort is held like any final turn). A running turn is renewed while it has shown
// activity (a delta, a tool start or finish, a model response, a commit)
// within StallTimeout, and never once the watchdog aborted it. So a turn
// that stalls stops renewing on its own, and the store reclaims its lease
// by TTL, whatever the node does next; the watchdog cancels it so the node
// stops spending. The window is StallTimeout, not one renewal interval:
// a model call may be silent for longer than LeaseTTL/3 and is not a stall.
// A re-hosted resident still waiting for the previous host's turn to leave
// the behavior (hostAlone) is never renewed: no turn of its own uses the
// lease yet, and a call stuck past the TTL must not hold the actor here.
// A resident given up (lost: a renewal that did not keep it, a lapse, an
// evict) is never renewed again, though it stays in the table until its
// host unregisters it: a host in a store call, or a turn's step that has not
// returned, may take any time to, and a renewal meanwhile would extend in
// the store a lease the node no longer counts as its own.
// The caller holds n.mu.
func (r *resident) renewable(now time.Time, stall time.Duration) bool {
	if r.lost || r.waiting {
		return false
	}
	if r.act == nil {
		return true
	}
	if r.act.reason() != "" {
		return false
	}
	if !r.turn {
		return true
	}
	_, last := r.act.sample()
	return now.Sub(last) < stall
}

// agentClosed says whether id's agent row is closed, so a renewal that did
// not keep its lease is a close this node did not commit, not a zombie: it is
// the only way the node learns of such a close when no evict reaches it.
// Another node can only steal a lease the agent is still claimable for
// (domain.Claimable), and that path is handled as an evict notice, not a
// silent drop from RenewLeases.
func (n *Node) agentClosed(ctx context.Context, id string) bool {
	a, err := n.d.Coord.GetAgent(ctx, id)
	return err == nil && a.Status == domain.AgentClosed
}

func (n *Node) onEvict(ctx context.Context, e domain.EvictNotice) {
	n.mu.Lock()
	r := n.residents[e.AgentID]
	var epoch int64
	if r != nil {
		epoch = r.epoch
	}
	n.mu.Unlock()
	if r == nil || epoch >= e.NewEpoch {
		return
	}
	n.d.Logger.WarnContext(ctx, "evicted; another node holds a newer epoch",
		slog.String(string(telemetry.KeyAgentID), e.AgentID),
		slog.Int64(string(telemetry.KeyTurnEpoch), epoch), slog.Int64("new_epoch", e.NewEpoch))
	if n.d.Activity != nil {
		f := agentFields(e.AgentID, r.session, epoch)
		f[domain.NodeFieldReason] = "newer_epoch"
		n.emit(domain.NodeEventEvicted, f)
	}
	n.lose(r)
}
