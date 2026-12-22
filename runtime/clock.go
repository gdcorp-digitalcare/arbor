package runtime

import (
	"context"
	"log/slog"
	"time"
)

// skewCap is the most the lapse margin widens for a measured skew, and the
// skew past which the node warns, once per episode (a line when it begins, one when it ends).
//
// Why it is T/24 (the coordinator, 2026-12-14, on ST-19's spec,
// specs/claim-commit-wake: traces trace-skew-0-2.txt, trace-skew-0-3.txt,
// trace-skew-m5-0.txt). Write the holder's clock as store+h and a claimer's
// as store+c, and E for the lease's end in the holder's terms. The holder is
// out of its turn by E - T/12 - |h|: it gives a resident up at the tick with
// at least T/6 left, the cancel lands within the renewal call's deadline
// (T/12), and the margin is widened by its own |h| (skewLocked). The claimer
// takes the lease when its own clock passes E, at holder time E - (c - h).
// No two are in a turn at once iff c - h < T/12 + |h|, which for h >= 0 and
// h < 0 alike is c < T/12. So the holder's own skew is absorbed by the
// widening in both directions, and what nothing absorbs is a claimer whose
// clock is ahead of the store's by T/12 or more (it judges the lease's end
// by its own clock: claim_agent's lease_expires_at > p_now). The cap is T/12
// less a bound on the error of the offset a node acts on: a measurement at
// the midpoint of a call that may take up to the renewal call's deadline
// (T/12), so wrong by up to half of it, T/24, and as old as the last tick.
// That leaves T/24 (1.25 s at the defaults), and the first warning and the
// cap coincide. Past it the epoch fence still keeps a stale commit out, so
// the cost is a turn's work done twice, never a ledger written twice
// (docs/model.md, leases).
func skewCap(ttl time.Duration) time.Duration { return ttl / 24 }

// skewLocked is how much the lapse margin widens: the size of the last
// measured offset (compareClock), capped at skewCap; zero before any read
// and on a node with no store clock. A failed read leaves the last offset,
// so its margin stands. Caller holds n.mu.
func (n *Node) skewLocked() time.Duration {
	if !n.clockRead {
		return 0
	}
	off := n.clockOffset
	if off < 0 {
		off = -off
	}
	return min(off, skewCap(n.cfg.LeaseTTL))
}

// compareClock reads the coordination store's clock (Deps.StoreClock) and
// records the node's clock against it: the offset, the store's time less the
// node's at the midpoint of the call, as the gauge
// (telemetry.MetricRuntimeClockOffset) and the reflection's ClockOffsetMS,
// and one warning when a skew episode begins (its size passes skewCap, saying which way) and one line when it ends (back within the cap). A store that cannot answer leaves the last offset where it
// was. It runs at the end of each renewal tick, under the renewal's deadline;
// the next tick's lapse widens its margin by the offset (skewLocked). Nothing
// is refused on a skew, and a failure never fails the renewal.
func (n *Node) compareClock(ctx context.Context) {
	if n.d.StoreClock == nil {
		return
	}
	call, stop := n.renewDeadline(ctx)
	defer stop()
	began := n.d.Clock.Now()
	at, err := n.d.StoreClock.StoreNow(call)
	ended := n.d.Clock.Now()
	if err != nil {
		n.d.Logger.DebugContext(ctx, "store clock not read; the last offset stands", slog.Any("error", err))
		return
	}
	offset := at.Sub(began.Add(ended.Sub(began) / 2))
	capAt := skewCap(n.cfg.LeaseTTL)
	n.mu.Lock()
	n.clockOffset, n.clockRead = offset, true
	past := offset > capAt || offset < -capAt
	warn := past && !n.clockSkewed
	var over bool
	var since time.Time
	switch {
	case warn:
		n.clockSkewed, n.clockSkewSince = true, began
	case !past && n.clockSkewed:
		over, since = true, n.clockSkewSince
		n.clockSkewed = false
	}
	lapse := lapseMargin(n.cfg.LeaseTTL) + n.skewLocked()
	n.mu.Unlock()
	n.d.Metrics.ClockOffset(ctx, offset)
	if over {
		n.d.Logger.InfoContext(ctx, "this node's clock is within the cap of the coordination store's again",
			slog.Duration("offset", offset), slog.Duration("cap", capAt), slog.Duration("skewed_for", began.Sub(since)))
	}
	if warn {
		// offset is the store's time less the node's: below zero, this node
		// is ahead and can take another node's lease early, which nothing
		// absorbs; above, it is behind and its own widened margin protects
		// its residents up to the cap
		way := "behind the store's: its own lease margin is widened for it only up to the cap"
		if offset < 0 {
			way = "ahead of the store's: it can take a lease while another node is still in that actor's turn"
		}
		n.d.Logger.WarnContext(ctx, "this node's clock differs from the coordination store's by more than the cap; it is "+way+
			"; two nodes may run a turn of one actor at once (a stale commit is still refused)",
			slog.Duration("offset", offset), slog.Duration("cap", capAt), slog.Duration("lapse_margin", lapse))
	}
}
