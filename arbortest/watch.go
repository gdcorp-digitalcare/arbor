package arbortest

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// fullEvery bounds how many reads in a row a watch answers from its last
// full read while the session's mark stands still: the fullEvery-th is a
// full read whatever the mark says. A wait's condition may read more than
// the ledger (the injected clock, a stream, another store), and that
// changes without moving the mark; this re-evaluates it at least every
// fullEvery ticks (250 ms at the waits' 10 ms), counted in reads, never
// timed. The ledger's own changes are seen at the next tick.
const fullEvery = 25

// ledgerMark is what a cheap read of a session says of it (a
// SessionSnapshot with no part selected: the session's row, its actors'
// rows and its ledger head), to tell whether a full read of its ledger
// could differ from the last. Every row the full read returns holds a
// position at or below the head, and a write that adds or changes one
// allocates a new, higher position: a message, its consumption or
// withdrawal (processed_pos, written with the mark), an outbox entry, a
// fact, a step, an actor's close. What changes in place without a position
// is on the rows the mark keeps whole: a message's due time moved by a
// clock advance (with the session's clock offset and a clock_advanced
// fact), the inbox marked read at an actor's close (with the actor's row),
// an actor's lease, status, epoch and state, the session's status.
type ledgerMark struct {
	head    int64
	session string
	agents  string
}

// ledgerWatch is a wait's reader of one session's ledger: a full read
// (Node.Ledger) only when the session's mark moved since the last full
// read, on the first read, and on every fullEvery-th; otherwise the last
// full read again. A cheap read that fails counts as moved.
type ledgerWatch struct {
	probe func() (ledgerMark, bool)
	full  func() usecase.ReadLedgerResult

	last    ledgerMark
	have    bool
	skipped int
	r       usecase.ReadLedgerResult
}

// watch is a ledgerWatch over the session on n's own stores.
func (n *Node) watch(sessionID string) *ledgerWatch {
	return &ledgerWatch{
		probe: func() (ledgerMark, bool) {
			return markOf(domain.SessionSnapshotOf(n.Ctx, n.App.Stores.Coord, domain.SnapshotQuery{SessionIDs: []string{sessionID}}))
		},
		full: func() usecase.ReadLedgerResult { return n.Ledger(sessionID) },
	}
}

// markOf is the mark of a cheap read; false when there is none.
func markOf(snap domain.SessionSnapshot, err error) (ledgerMark, bool) {
	if err != nil {
		return ledgerMark{}, false
	}
	ses, err := json.Marshal(snap.Session)
	if err != nil {
		return ledgerMark{}, false
	}
	agents, err := json.Marshal(snap.Agents)
	if err != nil {
		return ledgerMark{}, false
	}
	return ledgerMark{head: snap.Head, session: string(ses), agents: string(agents)}, true
}

// read is the ledger as the watch knows it, and whether it was read whole
// now (fresh) rather than kept from the last full read. The mark is read
// before the full read: a write landing between the two moves the next
// mark, so it is read again then, never missed.
func (w *ledgerWatch) read() (usecase.ReadLedgerResult, bool) {
	m, ok := w.probe()
	if ok && w.have && m == w.last && w.skipped < fullEvery-1 {
		w.skipped++
		return w.r, false
	}
	w.r = w.full()
	w.last, w.have, w.skipped = m, ok, 0
	return w.r, true
}

// readFull is a full read now, whatever the mark says.
func (w *ledgerWatch) readFull() usecase.ReadLedgerResult {
	m, ok := w.probe()
	w.r = w.full()
	w.last, w.have, w.skipped = m, ok, 0
	return w.r
}

// waitFor is every wait's loop: try once per tick against the session's
// watch until it is done, running its between (a kick, a sweep) before
// each tick; past the timeout it fails the test with try's why and read.
func (n *Node) waitFor(sessionID string, try func(w *ledgerWatch) (r usecase.ReadLedgerResult, done bool, why string, between func())) usecase.ReadLedgerResult {
	n.T.Helper()
	deadline := time.Now().Add(n.timeout)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	w := n.watch(sessionID)
	for {
		r, done, why, between := try(w)
		if done {
			return r
		}
		if time.Now().After(deadline) {
			n.failWait(sessionID, why, r)
		}
		between()
		select {
		case <-tick.C:
		case <-n.Ctx.Done():
			n.T.Fatal("arbortest: the test ended while waiting")
		}
	}
}

// restOf is WaitAtRest's one try: the session quiet (its condition reads
// the ledger alone, so a kept read answers it), then no lifecycle call owed
// and no stream backlog (read every try: neither is in the ledger), then a
// full read still quiet (a turn may have ended and begun another since).
func (n *Node) restOf(sessionID string, w *ledgerWatch) (usecase.ReadLedgerResult, bool, string, func()) {
	n.T.Helper()
	r, _ := w.read()
	if !Quiet(r) {
		return r, false, "waiting on the ledger of " + sessionID, n.Kick
	}
	owed, err := n.App.Stores.Coord.OwedLifecycleCalls(n.Ctx, sessionID, 1)
	if err != nil {
		n.T.Fatalf("arbortest: the calls owed for %s: %v", sessionID, err)
	}
	backlog, err := n.App.Stores.Coord.StreamBacklog(n.Ctx, domain.StreamQuery{Session: sessionID, Limit: 1})
	if err != nil {
		n.T.Fatalf("arbortest: the stream backlog of %s: %v", sessionID, err)
	}
	if len(owed) == 0 && len(backlog) == 0 {
		again := w.readFull()
		return again, Quiet(again), "waiting on the ledger of " + sessionID, n.Kick
	}
	return r, false, fmt.Sprintf("waiting for %s to rest (owed calls %d, backlog %d)", sessionID, len(owed), len(backlog)), n.App.Node.Sweep
}
