package runtime

import (
	"context"
	"log/slog"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The sweeper drains the stream backlog in one pass (docs/read-write.md
// §4.6): a read that comes back full is followed by another, after the
// last position read, until one of the bounds below ends the pass. What
// the pass is and why each bound has its value is on drainBacklog.

const (
	// sweepStallBatches ends a pass after this many batches in a row in
	// which nothing was delivered. A batch delivers nothing when the stream
	// store refuses its first row of every stream (the store is down),
	// when the coordination store refuses the mark, or when every row in
	// it belongs to a stream that stopped earlier in the pass (one dead
	// stream's rows ahead of the others'). Against a stream store that is
	// down the pass therefore makes this many reads, never one more, and
	// nothing is lost: the rows stay undelivered for the next tick. Four
	// batches are 2,000 rows of dead streams ahead of a live one, which
	// the pass reads past (today's pass reads 500 and stops, so a dead
	// stream's first 500 rows starve everything behind them for as long as
	// it is dead).
	sweepStallBatches = 4

	// sweepBudgetDivisor makes the pass's budget a share of the sweep's
	// interval: half of it, 5 s at the default 10 s. The budget is a time
	// on the node's clock (Deps.Clock), measured from the start of the drain
	// and checked between batches, so a pass is never cut inside a batch
	// and runs at most one batch (some 100 ms on either SQL store) over it.
	// It is a time and not a count of batches because what it protects is
	// time, the tick's: the next pass's own duties (the store's sweep of
	// lifetimes, the lifecycle retries, the retention) wait behind this
	// pass, so they wait half an interval at most, and the sweeper is idle
	// for the other half. A count says nothing of a batch's cost, which
	// differs by store and by how many rows each batch reaches.
	sweepBudgetDivisor = 2
)

// sweepBudget is how long one pass may keep reading after its first read.
func (n *Node) sweepBudget() time.Duration { return n.cfg.SweepInterval / sweepBudgetDivisor }

// skipped is the ids of the bindings the pass has stopped, which a later
// read leaves out (StreamQuery.Skip): their rows would be skipped without a
// store call anyway (deliverBatch), and read, they would fill the page
// ahead of the live streams' rows. The set is the pass's own, so the next
// pass reads them again. Nil when none is stopped.
func skipped(stopped map[string]bool) []string {
	if len(stopped) == 0 {
		return nil
	}
	ids := make([]string, 0, len(stopped))
	for id := range stopped {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// drainBacklog delivers the stream backlog older than RepumpAge, batch
// after batch, and returns how many rows it read.
//
// The paging is the query's own cursor, StreamQuery.After: the next read
// asks after the last position of the batch just read, whether or not its
// rows were delivered, so a stream whose delivery fails is read past and
// never read again in the pass. What a pass could not deliver (an append or
// a mark refused) stays undelivered, as it always did, for the next tick,
// which starts again from the oldest. A binding that failed stays stopped
// for the rest of the pass (deliverBatch): its later rows are skipped
// without a store call, so none overtakes the one that failed.
//
// A pass ends at the first of: a short batch (the backlog is drained); the
// node's context done, checked between batches; sweepStallBatches batches
// in a row that delivered nothing (the stream store is down, or the rows
// read belong to streams already stopped); the budget (sweepBudget) spent
// on the node's clock; a failed read (logged, the account kept as it was).
// The first read is always made. The reflection's backlog account is the
// first read's (the rows older than the repump age as the pass found them,
// before it delivered any; Capped says there are more), taken once and
// never from a later read, which sees only what lies past the cursor. The
// rows read in the pass, summed, are the sweep event's count.
//
// Nothing of the node waits on the pass but the sweeper's own next tick:
// the pollers, the pumps after a commit and the leases' renewal run on
// other goroutines, and the pass holds no lock of the node between two
// store calls (the store's mutex on SQLite and memory, a pool connection
// on Postgres, are taken and released inside each call), so a turn's commit
// waits behind one store call, never behind the drain. That is all the
// yield there is: no Gosched sits between batches because nothing it would
// give is held. The next tick's duties wait for the pass, so the budget
// bounds that wait.
//
// Two nodes sweeping one backlog each run their own pass and read their own
// pages; a row both read is appended by the first and refused to the second
// as an id the stream holds (domain.CodeStreamID), which deliverBatch counts
// as delivered and marks, so no entry is in a stream twice. The second
// node's reads of rows the first already delivered are wasted work, bounded
// by the same budget and by the cursor (a pass reads each position once);
// nothing coordinates them.
func (n *Node) drainBacklog(ctx context.Context, now time.Time) (read int) {
	olderThan := now.Add(-n.cfg.RepumpAge)
	stopped := map[string]bool{}
	began := n.d.Clock.Now()
	var after int64
	var delivered, stalled, batches int
	ended := "drained"
	defer func() {
		if read > 0 {
			n.d.Logger.InfoContext(ctx, "re-pumped stream backlog", slog.Int("entries", read), slog.Int("delivered", delivered),
				slog.Int("batches", batches), slog.String("ended", ended))
		}
	}()
	for batch := 1; ; batch++ {
		entries, err := n.d.Coord.StreamBacklog(ctx, domain.StreamQuery{OlderThan: olderThan, After: after, Limit: pumpBatch, Skip: skipped(stopped)})
		if err != nil {
			if n.observeCall(ctx, "stream backlog lookup", err) {
				n.d.Logger.WarnContext(ctx, "stream backlog lookup failed", slog.Any("error", err))
			}
			ended = "read failed"
			return read
		}
		n.observeCall(ctx, "stream backlog lookup", nil)
		if batch == 1 {
			// the reflection's account of the backlog, from the rows this
			// read already has, before the delivery below (a failed read
			// keeps the last account)
			b := domain.BacklogOf(entries, now, olderThan, pumpBatch)
			n.mu.Lock()
			n.backlog = b
			n.mu.Unlock()
		}
		if len(entries) == 0 {
			return read
		}
		batches++
		read += len(entries)
		got := n.deliverBatch(ctx, entries, "", stopped)
		delivered += got
		if n.hooks.drained != nil {
			n.hooks.drained(batch)
		}
		switch {
		case len(entries) < pumpBatch:
			return read
		case ctx.Err() != nil:
			ended = "stopped"
			return read
		}
		if got == 0 {
			stalled++
		} else {
			stalled = 0
		}
		switch {
		case stalled >= sweepStallBatches:
			ended = "stalled"
			return read
		case n.d.Clock.Now().Sub(began) >= n.sweepBudget():
			ended = "budget"
			return read
		}
		after = entries[len(entries)-1].Pos
	}
}
