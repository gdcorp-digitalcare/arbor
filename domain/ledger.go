package domain

import (
	"context"
	"encoding/json"
	"time"
)

// An actor's own ledger (docs/2026-10-04-design-kernel.md §2 "The ledger reader", §11
// item 3). Every ledger row an agent owns carries an index local to that
// agent: a sequence starting at 1, gap-free, allocated by the commit that
// writes the row, beside the session-wide position (Pos), which operators
// and fork keep using. Like a log's global offset and a consumer's own
// position, but encoded in the ledger.
//
// What an agent owns, by the step that committed it, in this order within
// one commit:
//
//   - received: each message the step consumed (the "processed" row);
//   - recorded: the step's own row (the "step" row);
//   - withdrawn: each pending message the step took back (Step.Withdraw:
//     the "withdrawn" row, EntryWithdrawn);
//   - sent: what the step sent, in the order of its sends (Step.Send): a
//     message (to an actor: a send, a timer, a terminate), an outbox entry
//     (ToOutside), a published fact (ToNoOne, an event row), a spawn as two
//     rows (its spawn event, then the child's boot); last the status event
//     of a task status.
//
// Rows nobody's step wrote have no index: a session-wide event, a message
// someone else sent that the agent has not consumed, a client's message,
// and what the store writes on its own or for a use case (the kernel's
// close of a terminated child's descendants, a child-closed notice, the
// outcome at close, events appended outside a step by AppendEvents, an
// inbox drained at close). A terminate an agent sends its child is the
// agent's own row and takes an index; what the kernel then does to the
// grandchildren does not. They stay reachable by Pos.

// ActorEntryKind is which of the four kinds an actor ledger entry is.
type ActorEntryKind string

const (
	ActorReceived  ActorEntryKind = "received"  // a message the step consumed
	ActorRecorded  ActorEntryKind = "recorded"  // the step's own row
	ActorWithdrawn ActorEntryKind = "withdrawn" // a pending message the step took back
	ActorSent      ActorEntryKind = "sent"      // a message, outbox entry or event the step wrote
)

// ActorEntryKindOf is the kind of an owned row by its session ledger entry
// (LedgerEntry.Entry).
func ActorEntryKindOf(entry string) ActorEntryKind {
	switch entry {
	case "processed":
		return ActorReceived
	case EntryStep:
		return ActorRecorded
	case EntryWithdrawn:
		return ActorWithdrawn
	default:
		return ActorSent
	}
}

// ActorEntry is one entry of an agent's own ledger.
type ActorEntry struct {
	Index int64          // the agent's own sequence, from 1
	Kind  ActorEntryKind // received | recorded | withdrawn | sent
	// Entry is the session ledger row it is (LedgerEntry.Entry): processed,
	// step, message, outbox or event.
	Entry string
	// Type is the message kind (received, a sent message), the outbox
	// entry's kind, the event's kind, or "step" (recorded).
	Type  string
	Epoch int64 // the epoch of the commit that wrote it
	Step  int   // the step of the commit that wrote it
	Pos   int64 // its session-wide position
	Seq   int64 // the message's seq, for a received or sent message; 0 otherwise
	// Body is the message's or outbox entry's payload, the event's payload,
	// or the step's entries.
	Body json.RawMessage
	// From and To: a message's sender ("" for a client) and addressee; an
	// outbox entry's agent (whose outbox; a supervisor may write a root's); an
	// event's or a step's agent.
	From, To string
	At       time.Time // when it was written (a received message: when it was consumed)
	// Recorded is the whole step row of a recorded entry (its entries,
	// consumed seqs, cost, final); nil otherwise.
	Recorded *TurnStep
}

// ActorIndexRow is how a store keeps one owned row's index: the agent, its
// index, and where the row is (its position and session ledger entry), with
// the commit that wrote it. The body is the row's own; a reader joins it.
type ActorIndexRow struct {
	AgentID string
	Index   int64
	Pos     int64
	Entry   string // processed | step | withdrawn | message | outbox | event
	Epoch   int64
	Step    int
}

// ActorLedgers is the store capability behind a LedgerReader:
// Ledger.ActorLedger.
type ActorLedgers interface {
	// ActorLedger is up to limit entries (limit <= 0: every one) of agentID's
	// own ledger, starting at index from (inclusive): forward in index order
	// (from <= 0 starts at 1), or backward (from <= 0 starts at the head).
	// An agent that is not of sessionID, or does not exist, reads as empty.
	// One seek on the (agent, index) key, however long the session.
	ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]ActorEntry, error)
}

// LedgerReader reads one agent's own ledger by its index: what a behavior
// is handed at the seam (Activation.Ledger).
type LedgerReader interface {
	// Head is the index of the newest entry; 0 when there is none.
	Head(ctx context.Context) (int64, error)
	// From iterates forward from index (inclusive) to the head as it is
	// when each page is read; index <= 0 starts at 1.
	From(ctx context.Context, index int64) LedgerIterator
	// Back iterates backward from index (inclusive) to 1; index <= 0
	// starts at the head.
	Back(ctx context.Context, from int64) LedgerIterator
}

// LedgerIterator yields entries one at a time, reading the store a page at
// a time under the hood. Next returns false (and a nil error) when there are
// no more; an error ends the iteration (a later Next retries the page).
type LedgerIterator interface {
	Next(ctx context.Context) (ActorEntry, bool, error)
}

// LedgerPage is how many entries a LedgerReader's iterator reads per call.
const LedgerPage = 200

// LedgerFirstPage is the first read of a walk back from the head, which
// doubles on each read after it up to the reader's page: such a walk
// usually needs a few entries (the agent loop's history reads its own epoch
// and the one before when the context cache holds the rest, K-60), and a
// whole page read for them is decoded and kept for nothing.
const LedgerFirstPage = 16

// NewLedgerReader is the LedgerReader of agentID (of sessionID) over a
// store's ActorLedger.
func NewLedgerReader(store ActorLedgers, sessionID, agentID string) LedgerReader {
	return NewLedgerReaderPaged(store, sessionID, agentID, LedgerPage)
}

// NewLedgerReaderPaged is NewLedgerReader reading page entries per call
// (page <= 0: LedgerPage).
func NewLedgerReaderPaged(store ActorLedgers, sessionID, agentID string, page int) LedgerReader {
	if page <= 0 {
		page = LedgerPage
	}
	return actorReader{store: store, session: sessionID, agent: agentID, page: page}
}

// ReadAll drains an iterator.
func ReadAll(ctx context.Context, it LedgerIterator) ([]ActorEntry, error) {
	var out []ActorEntry
	for {
		e, ok, err := it.Next(ctx)
		if err != nil {
			return out, err
		}
		if !ok {
			return out, nil
		}
		out = append(out, e)
	}
}

type actorReader struct {
	store          ActorLedgers
	session, agent string
	page           int
}

func (r actorReader) Head(ctx context.Context) (int64, error) {
	es, err := r.store.ActorLedger(ctx, r.session, r.agent, 0, 1, true)
	if err != nil || len(es) == 0 {
		return 0, err
	}
	return es[0].Index, nil
}

func (r actorReader) From(_ context.Context, index int64) LedgerIterator {
	if index <= 0 {
		index = 1
	}
	return &actorIter{r: r, next: index, size: r.page}
}

func (r actorReader) Back(_ context.Context, from int64) LedgerIterator {
	size := r.page
	if from <= 0 {
		size = min(LedgerFirstPage, r.page) // from the head: small, then doubling
	}
	return &actorIter{r: r, next: from, backward: true, size: size}
}

type actorIter struct {
	r        actorReader
	next     int64 // the index the next page starts at (backward: <= 0 = the head)
	backward bool
	size     int // the next read's limit
	buf      []ActorEntry
	done     bool
}

func (it *actorIter) Next(ctx context.Context) (ActorEntry, bool, error) {
	if len(it.buf) == 0 && !it.done {
		page, err := it.r.store.ActorLedger(ctx, it.r.session, it.r.agent, it.next, it.size, it.backward)
		if err != nil {
			return ActorEntry{}, false, err
		}
		it.buf = page
		if len(page) < it.size {
			it.done = true
		}
		it.size = min(it.size*2, it.r.page)
		if n := len(page); n > 0 {
			last := page[n-1].Index
			if it.backward {
				it.next = last - 1
				if it.next < 1 {
					it.done = true
				}
			} else {
				it.next = last + 1
			}
		}
	}
	if len(it.buf) == 0 {
		return ActorEntry{}, false, nil
	}
	e := it.buf[0]
	it.buf = it.buf[1:]
	return e, true, nil
}
