package arbortest

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// dumpNodeEvents bounds the node events a timeout prints.
const dumpNodeEvents = 300

// defaultDumpDeadline is how long the dump waits for each of its reads (a
// store call, a flush of the node's events) by the wall clock: the dump
// runs exactly when something is stuck, and when what is stuck is the
// store, a read that waits behind its lock must not take the rest of the
// dump with it.
const defaultDumpDeadline = 3 * time.Second

// dumpDeadline is defaultDumpDeadline, shortened by the test that hangs a
// read on purpose. A package variable: a test that sets it must not run in
// parallel with another of this package, and asserts nothing about what a
// healthy read answered under the short value (a healthy read is real work,
// and a loaded machine can take longer than any short deadline over it).
var dumpDeadline = defaultDumpDeadline

// errDumpDeadline is a dump read that did not answer within dumpDeadline.
var errDumpDeadline = errors.New("deadline")

// dumpRead runs read on a context that ends after dumpDeadline, in a
// goroutine of its own, and stops waiting for it at the deadline
// (errDumpDeadline). A store call blocked on SQLite's mutex does not heed
// its context while it waits for the mutex (docs/read-write.md §3.1), so
// the context alone would not end the wait: the goroutine is abandoned,
// left to finish or to block until the test's end, and its answer, when it
// comes, goes into a channel no one reads.
func dumpRead[T any](n *Node, read func(ctx context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(n.Ctx, dumpDeadline)
	defer cancel()
	type answer struct {
		v   T
		err error
	}
	done := make(chan answer, 1) // buffered: an abandoned read's send never blocks
	go func() {
		v, err := read(ctx)
		done <- answer{v, err}
	}()
	select {
	case a := <-done:
		return a.v, a.err
	case <-ctx.Done():
		var zero T
		return zero, errDumpDeadline
	}
}

// failWait fails the test for a wait that ran out: why, the ledger's rows
// (Dump), then what tells a wake that never came from one the node held
// back (WaitDump). Every wait of the harness ends here, so they cannot drift.
func (n *Node) failWait(sessionID, why string, r usecase.ReadLedgerResult) {
	n.T.Helper()
	n.T.Fatalf("arbortest: timed out %s:\n%s\n%s", why, Dump(r), n.WaitDump(sessionID))
}

// WaitDump is what a timed out wait prints after the ledger: the injected
// clock, the session's actors as the store has them now (status, lease,
// turns, pending messages), the stream backlog (every session's rows not
// yet on their stream, the oldest's age against the clock), the session's
// streams beside its ledger (each stream's first and last ids and length
// against the highest position the ledger holds for it, and the follows
// open on the session), the node's residents as its reflection has them
// (each one's phase on the wake path, docs/wake-path.md §3.1, and the end of
// its hold; the actors lingering toward a claim and those being released),
// on a SQLite store measured by a clock the store's queue as the reflection
// carries it (who holds its lock and for how long, the waiters, the methods
// that waited longest, the pool's waits), the node's notices with what
// became of each, and its own event window. A section that cannot be read
// prints its error in its place: a read that does not answer within
// dumpDeadline prints "cannot read: deadline" and the dump goes on. The
// store's queue reads no store and comes first, so a store that hangs never
// hides it.
func (n *Node) WaitDump(sessionID string) string {
	var b strings.Builder
	now := n.Clock.Now()
	fmt.Fprintf(&b, "== clock: %s (due times and leases below read against it)\n", stamp(now))
	var r domain.NodeReflection
	if n.App.Node != nil {
		r = n.App.Node.Reflection() // the node's own tables and the store's account: no store call
		dumpStoreWait(&b, r)
	}
	n.dumpActors(&b, sessionID, now)
	n.dumpBacklog(&b, now)
	n.dumpStreams(&b, sessionID, now)
	if n.App.Node != nil {
		n.dumpResidents(&b, r, now)
		// a run of notices still counted is the one a hang ends on; the
		// flush writes to the ephemeral store, so it has a deadline too
		if _, err := dumpRead(n, func(context.Context) (struct{}, error) { n.App.Node.FlushEvents(); return struct{}{}, nil }); err != nil {
			fmt.Fprintf(&b, "== flush of the node's events\n  cannot finish: %v\n", err)
		}
	}
	n.dumpWindow(&b, domain.NodeWindowNotices, "notices")
	n.dumpWindow(&b, domain.NodeWindowEvents, "node events")
	return b.String()
}

func (n *Node) dumpActors(b *strings.Builder, sessionID string, now time.Time) {
	fmt.Fprintf(b, "== actors of %s\n", sessionID)
	agents, err := dumpRead(n, func(ctx context.Context) ([]domain.Agent, error) {
		return n.App.Stores.Coord.ListAgents(ctx, sessionID)
	})
	if err != nil {
		fmt.Fprintf(b, "  cannot read: %v\n", err)
		return
	}
	ledger, err := dumpRead(n, func(ctx context.Context) (usecase.ReadLedgerResult, error) { return n.ledgerOf(ctx, sessionID) })
	if err != nil {
		fmt.Fprintf(b, "  cannot read the ledger's pending messages: %v\n", err)
	}
	pending := pendingByActor(ledger)
	for _, a := range agents {
		lease := "no lease"
		if a.LeaseHolder != "" {
			lease = "lease " + a.LeaseHolder
			if a.LeaseExpiresAt != nil {
				lease += " until " + stamp(*a.LeaseExpiresAt)
			}
		}
		last := "never"
		if a.LastTurnAt != nil {
			last = stamp(*a.LastTurnAt)
		}
		fmt.Fprintf(b, "  %s name=%s def=%s status=%s epoch=%d turns=%d failed=%d last_turn=%s %s\n",
			a.ID, a.DisplayName(), a.DefinitionURN, a.Status, a.Epoch, a.TurnCount, a.FailedTurns, last, lease)
		// the store's own answer to "due now", beside every unconsumed message
		due := map[int64]bool{}
		if msgs, err := dumpRead(n, func(ctx context.Context) ([]domain.Message, error) { return n.App.Stores.Coord.PeekDue(ctx, a.ID, now) }); err != nil {
			fmt.Fprintf(b, "    cannot peek due messages: %v\n", err)
		} else {
			for _, m := range msgs {
				due[m.Seq] = true
			}
		}
		for _, p := range pending[a.ID] {
			state := "not due"
			if due[p.Seq] {
				state = "due"
			}
			fmt.Fprintf(b, "    pending seq=%d kind=%s from=%s deliver_at=%s (%s)\n", p.Seq, p.Kind, p.FromAgent, stamp(p.At), state)
		}
	}
}

// dumpBacklogSessions is how many sessions of the backlog the dump prints:
// those with the oldest rows.
const dumpBacklogSessions = domain.MaxBacklogSessions

// dumpBacklog prints the stream backlog as the store has it now, of every
// session (no age bound, unlike the sweep's read): its rows, the oldest
// row's creation and age against the clock, then per session the same,
// the oldest first; "none" when nothing waits.
func (n *Node) dumpBacklog(b *strings.Builder, now time.Time) {
	node := n.App.Cfg.NodeID
	entries, err := dumpRead(n, func(ctx context.Context) ([]domain.StreamEntry, error) {
		return n.App.Stores.Coord.StreamBacklog(ctx, domain.StreamQuery{})
	})
	if err != nil {
		fmt.Fprintf(b, "== backlog of %s\n  cannot read: %v\n", node, err)
		return
	}
	bl := domain.BacklogOf(entries, now, time.Time{}, 0)
	if bl == nil {
		fmt.Fprintf(b, "== backlog of %s: none\n", node)
		return
	}
	fmt.Fprintf(b, "== backlog of %s: rows=%d oldest=%s (%s)\n", node, bl.Rows, stamp(bl.OldestAt), age(bl.OldestAt, now))
	for _, s := range bl.Sessions {
		fmt.Fprintf(b, "  %s rows=%d oldest=%s (%s)\n", s.SessionID, s.Rows, stamp(s.OldestAt), age(s.OldestAt, now))
	}
	if bl.SessionsLeftOut > 0 {
		fmt.Fprintf(b, "  and %d sessions more\n", bl.SessionsLeftOut)
	}
}

// dumpStreams prints the session's streams beside its ledger
// (usecase.ReadSessionStreams): per stream-bound actor its stream's first
// and last ids and length, the binding's position and the position it
// delivered through, the backlog's rows, the ledger's highest position for it, and "behind"
// when the stream's last id is below it; then the follows open on the
// session, "none" when there are none.
func (n *Node) dumpStreams(b *strings.Builder, sessionID string, now time.Time) {
	fmt.Fprintf(b, "== streams of %s\n", sessionID)
	res, err := dumpRead(n, func(ctx context.Context) (usecase.ReadSessionStreamsResult, error) {
		return n.App.ReadSessionStreams.Of(ctx, sessionID)
	})
	if err != nil {
		fmt.Fprintf(b, "  cannot read: %v\n", err)
		return
	}
	for _, st := range res.Streams {
		fmt.Fprintf(b, "  %s first=%s last=%s length=%d position=%d delivered=%d backlog=%d ledger_highest=%d", st.Actor,
			orDash(st.Stream.First), orDash(st.Stream.Last), st.Stream.Length, st.Position, st.Delivered, st.Backlog.Rows, st.Highest)
		if !st.Stream.ExpiresAt.IsZero() {
			fmt.Fprintf(b, " expires=%s (%s)", stamp(st.Stream.ExpiresAt), distance(st.Stream.ExpiresAt, now))
		}
		if st.Behind {
			b.WriteString(" behind")
		}
		b.WriteByte('\n')
	}
	if len(res.Streams) == 0 {
		b.WriteString("  no stream-bound actor\n")
	}
	if len(res.Followers) == 0 {
		b.WriteString("  followers: none\n")
		return
	}
	for _, f := range res.Followers {
		fmt.Fprintf(b, "  follower %s", f.Kind)
		if f.Actor != "" {
			fmt.Fprintf(b, " actor=%s", f.Actor)
		}
		fmt.Fprintf(b, " cursor=%s", f.Cursor)
		fmt.Fprintf(b, " reads=%d opened=%s\n", f.Reads, stamp(f.OpenedAt))
	}
}

// age is how long before now t was: "4.2s old", "now".
func age(t, now time.Time) string {
	if d := now.Sub(t).Round(time.Millisecond); d > 0 {
		return d.String() + " old"
	}
	return "now"
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

type pendingMsg struct {
	Seq  int64
	Kind string
	// FromAgent is empty for the client edge.
	FromAgent string
	At        time.Time
}

// pendingByActor is the messages of the ledger that no row consumed or
// withdrew, by the actor they are addressed to, oldest first.
func pendingByActor(r usecase.ReadLedgerResult) map[string][]pendingMsg {
	gone := map[int64]bool{}
	for _, e := range r.Entries {
		if e.Entry == "processed" || e.Entry == domain.EntryWithdrawn {
			gone[e.Seq] = true
		}
	}
	out := map[string][]pendingMsg{}
	for _, e := range r.Entries {
		if e.Entry != "message" || e.ToAgent == "" || gone[e.Seq] {
			continue
		}
		at := e.At
		if e.DeliverAt != nil {
			at = *e.DeliverAt
		}
		out[e.ToAgent] = append(out[e.ToAgent], pendingMsg{Seq: e.Seq, Kind: e.Kind, FromAgent: e.FromAgent, At: at})
	}
	for _, ms := range out {
		sort.Slice(ms, func(i, j int) bool { return ms[i].Seq < ms[j].Seq })
	}
	return out
}

// dumpResidents prints the node's residents, one line each (agent, session,
// epoch, state, phase, the hold's end as a stamp and a distance from the
// clock), then the lingering and releasing actors, "none" when there are
// none.
func (n *Node) dumpResidents(b *strings.Builder, r domain.NodeReflection, now time.Time) {
	fmt.Fprintf(b, "== residents of %s: %d\n", r.ID, len(r.Residents))
	for _, res := range r.Residents {
		fmt.Fprintf(b, "  %s session=%s epoch=%d state=%s phase=%s", res.AgentID, res.SessionID, res.Epoch, res.State, res.Phase)
		if res.Until != nil {
			fmt.Fprintf(b, " until=%s (%s)", stamp(*res.Until), distance(*res.Until, now))
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(b, "  lingering: %s\n", orNone(r.Lingering))
	fmt.Fprintf(b, "  releasing: %s\n", orNone(r.Releasing))
}

// dumpStoreWaitMethods is how many of the store's methods the dump prints:
// those that waited longest in all.
const dumpStoreWaitMethods = 5

// dumpStoreWait prints the store's queue when the reflection carries it
// (a SQLite store opened with a clock): the holder and for how long it has
// held, as the store measured it by its own clock (never the harness's now
// less the store's since: they need not be one clock), the waiters, the methods that waited longest (count, total wait
// for the lock and the connection, the longest of each, total work), and the
// pool's waits for the one connection. Nothing for another store.
func dumpStoreWait(b *strings.Builder, r domain.NodeReflection) {
	w := r.StoreWait
	if w == nil {
		return
	}
	fmt.Fprintf(b, "== store wait of %s\n", r.ID)
	if w.Holder != nil {
		fmt.Fprintf(b, "  holder: %s for %s\n", w.Holder.Method, msDuration(w.Holder.HeldMS))
	} else {
		b.WriteString("  holder: none\n")
	}
	fmt.Fprintf(b, "  waiters: %d\n", w.Waiters)
	for i, m := range w.Methods {
		if i == dumpStoreWaitMethods {
			break
		}
		fmt.Fprintf(b, "  %s calls=%d wait=%s (mutex %s, connection %s) max_mutex=%s max_connection=%s work=%s\n", m.Method, m.Calls,
			msDuration(m.MutexWaitMS+m.ConnWaitMS), msDuration(m.MutexWaitMS), msDuration(m.ConnWaitMS),
			msDuration(m.MaxMutexWaitMS), msDuration(m.MaxConnWaitMS), msDuration(m.WorkMS))
	}
	fmt.Fprintf(b, "  pool: waits=%d wait=%s\n", w.PoolWaits, msDuration(w.PoolWaitMS))
}

func msDuration(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }

// distance is when t is against now: "in 4.2s", "past by 1s", "now".
func distance(t, now time.Time) string {
	switch d := t.Sub(now).Round(time.Millisecond); {
	case d > 0:
		return "in " + d.String()
	case d < 0:
		return "past by " + (-d).String()
	}
	return "now"
}

func orNone(ids []string) string {
	if len(ids) == 0 {
		return "none"
	}
	return strings.Join(ids, " ")
}

// dumpWindow prints the newest of one of the node's windows (events or
// notices), oldest first, each with every field.
func (n *Node) dumpWindow(b *strings.Builder, window, title string) {
	node := n.App.Cfg.NodeID
	res, err := dumpRead(n, func(ctx context.Context) (usecase.ReadNodeEventsResult, error) {
		return n.App.ReadNodeEvents.Do(ctx, usecase.ReadNodeEventsQuery{Node: node, Window: window, Limit: usecase.MaxNodeEventsLimit})
	})
	if err != nil {
		fmt.Fprintf(b, "== %s of %s\n  cannot read: %v\n", title, node, err)
		return
	}
	events := res.Events
	total := len(events)
	if total > dumpNodeEvents {
		events = events[total-dumpNodeEvents:]
	}
	fmt.Fprintf(b, "== %s of %s: last %d of %d in the window, oldest first\n", title, node, len(events), total)
	for _, e := range events {
		keys := make([]string, 0, len(e.Fields))
		for k := range e.Fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Fprintf(b, "  %s %-10s", stamp(e.At), e.Kind)
		for _, k := range keys {
			fmt.Fprintf(b, " %s=%s", k, e.Fields[k])
		}
		b.WriteByte('\n')
	}
}

func stamp(t time.Time) string { return t.UTC().Format("15:04:05.000") }
