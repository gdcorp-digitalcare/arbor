package runtime

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// hold keeps a claim the wake policy declined: the agent becomes an idle
// resident without a turn. Its lease is renewed like any resident's, a
// notice wakes it in place (nextTurn re-asks the policy), and the idle
// window ends no later than the next timer in its inbox (idleFor). The
// caller is the poll, which holds claimMu exclusively. proven is the now the claim was handed.
func (n *Node) hold(ctx context.Context, c domain.Claim, proven time.Time) {
	n.d.Logger.DebugContext(ctx, "claim held: wake policy declined the batch",
		slog.String(string(telemetry.KeyAgentID), c.Agent.ID), slog.Int("due", len(c.Due)))
	if n.d.Activity != nil {
		f := agentFields(c.Agent.ID, c.Agent.SessionID, c.Agent.Epoch)
		f[domain.NodeFieldDue] = strconv.Itoa(len(c.Due))
		f[domain.NodeFieldReason] = "policy"
		n.emit(domain.NodeEventHeld, f)
	}
	r := n.register(c, proven)
	n.mu.Lock()
	r.held = true
	if !r.waiting {
		r.phase = phaseAsking // it asks once at once, then holds (host with run false)
	}
	n.mu.Unlock()
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		n.hostAlone(ctx, r, c, false, viaPoll)
	}()
}

// idleFor is how long a resident holds its lease idle: the load-scaled idle
// window, cut short at the moment a held batch passes on age
// (wake.batch.within, over the same batch the wake policy sees: the due
// messages, each aged from its own row; see dueBatch), or when the next
// future-dated message in the inbox comes due (a self-wake: a join's
// deadline wake, a held call's timeout wake, a scheduled wake, a checkup,
// a provider park's retry wake). The poll's ClaimDue does not claim leased agents, so without
// that last cut such a wake would wait out the whole idle window. A parked
// agent is not held at all (zero): nothing but a terminate claims it, and
// the terminate's notice or the poll claims it from the store.
//
// asked is the instant read before the wake policy was last asked
// (nextTurn). missed says a message came due since then: one that was
// future-dated when the policy read the inbox and is due at this reading was
// never offered to the policy and is no longer a timer to cut the hold at,
// so without it the resident would hold its lease the whole idle window
// over a due message the poll cannot claim. The caller asks the policy
// again, in place, as a notice would have it do.
func (n *Node) idleFor(ctx context.Context, r *resident, asked time.Time) (idle time.Duration, missed bool) {
	idle = n.scaledIdle()
	a, err := n.d.Coord.GetAgent(ctx, r.id)
	if err != nil {
		return idle, false
	}
	if domain.ParkHolds(a, nil) {
		return 0, false
	}
	now := n.d.Clock.Now()
	cut := func(at time.Time) {
		if at.IsZero() {
			return
		}
		if until := at.Sub(now); until < idle {
			idle = max(until, 0)
		}
	}
	inbox, err := n.inbox(ctx, r.id, now)
	if err != nil {
		return idle, false
	}
	for _, m := range inbox {
		if m.DeliverAt.After(asked) && !m.DeliverAt.After(now) {
			missed = true
			break
		}
	}
	if next, ok := nextTimer(inbox, now); ok {
		cut(next)
	}
	if wake, err := domain.WakeOf(a); err == nil && wake.Batch != nil && wake.Batch.Within > 0 {
		due, err := n.dueBatch(ctx, a, inbox, now)
		if err != nil {
			return idle, false
		}
		cut(BatchDeadline(wake, due))
	}
	return idle, missed
}

// inboxHorizon is how far ahead inbox reads the agent's messages.
const inboxHorizon = 100 * 365 * 24 * time.Hour

// inbox is every unprocessed message for the agent, due or future-dated.
// The store has no "next due" query; PeekDue filters only on deliver_at <=
// its instant (in every store), so asking it at a far-future instant
// returns the whole unprocessed inbox in one read.
func (n *Node) inbox(ctx context.Context, agentID string, now time.Time) ([]domain.Message, error) {
	return n.d.Coord.PeekDue(ctx, agentID, now.Add(inboxHorizon))
}

// nextTimer is the earliest DeliverAt strictly after now among the inbox's
// messages: when the next future-dated message comes due.
func nextTimer(inbox []domain.Message, now time.Time) (time.Time, bool) {
	var next time.Time
	for _, m := range inbox {
		if m.DeliverAt.After(now) && (next.IsZero() || m.DeliverAt.Before(next)) {
			next = m.DeliverAt
		}
	}
	return next, !next.IsZero()
}

// gaveBack is what the node keeps of a resident whose hold ended: the
// instant of its last read of the inbox (resident.read) and the instant its
// lease was given back (hibernate).
type gaveBack struct{ read, at time.Time }

// noteGaveBack remembers that r's lease is being given back at at (hibernate),
// for lateWake. Nothing is read from the store: both instants are in hand.
func (n *Node) noteGaveBack(r *resident, at time.Time) {
	n.mu.Lock()
	n.gaveBack[r.id] = gaveBack{read: r.read, at: at}
	n.mu.Unlock()
}

// lateWake counts a late wake (arbor.runtime.wake.late, hold_ended_with_due)
// when the claim c of an agent this node's resident gave back, the poll's or
// a notice's, hands a message that came due after the resident last read its
// inbox and before it gave the lease back: nothing woke the resident for it
// (its notice was lost, or came as the resident was leaving), so it waited
// for the claim that found it. A message the resident read and the policy
// declined (a held batch) is due at or before its last read, and one that
// came due after the lease was given back is a normal wake: neither counts.
// It counts once per claim and forgets the agent. It reads only the claim's
// batch and the instants noteGaveBack kept: no store call. The poll holds
// claimMu exclusively and a linger's claim shared; n.mu is a leaf.
func (n *Node) lateWake(ctx context.Context, c domain.Claim) {
	n.mu.Lock()
	g, ok := n.gaveBack[c.Agent.ID]
	delete(n.gaveBack, c.Agent.ID)
	n.mu.Unlock()
	if !ok {
		return
	}
	for _, m := range c.Due {
		if m.DeliverAt.After(g.read) && !m.DeliverAt.After(g.at) {
			n.d.Metrics.WakeLate(ctx, telemetry.WakeLateHoldEnded)
			return
		}
	}
}

// pruneGaveBack forgets the agents given back longer ago than a resident's
// hold can last (idleHibernate): a claim that comes later is not counted.
func (n *Node) pruneGaveBack(now time.Time) {
	bound := n.idleHibernate()
	n.mu.Lock()
	for id, g := range n.gaveBack {
		if now.Sub(g.at) > bound {
			delete(n.gaveBack, id)
		}
	}
	n.mu.Unlock()
}
