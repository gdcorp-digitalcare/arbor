package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// ReadLedger is the journal's read model of one session (model.md §2): the
// session and its agents as they are now, the ledger rows past a position,
// and the steps of those rows, all from one snapshot of the session
// (Ledger.SessionSnapshot): a commit is in the read whole or not at all;
// each entry that ends a write says so (LedgerEntry.ForkPoint, the store's,
// in the same snapshot): where a fork may be taken. It is a ledger
// reader's (domain.Caller.ReadsLedger: operators,
// services, and a participant whose role is granted ledger.read); anyone
// else reads the outbox (ReadOutbox, docs/2026-10-04-design-access.md §4 "Decided" 1)
// and is refused here, whatever route or in-process caller asks. The
// cursor, a position, is the caller's to keep, so a follower asks again
// with what it last saw; there is no other (docs/read-write.md W8).
//
// An archived session's ledger is served from its archive file
// (docs/2026-10-04-design-archive.md §4), in the same shape, paging and access rules.
type ReadLedger struct {
	Coord    domain.Ledger
	Archives ArchiveReader // nil: an archived session's ledger is unavailable
}

// ReadLedgerQuery selects what to read.
type ReadLedgerQuery struct {
	AfterPos int64 // ledger rows with a position past this, and their steps
	Limit    int   // rows per read; 0 = DefaultLedgerLimit
}

// DefaultLedgerLimit bounds the rows of a read when the query names none.
const DefaultLedgerLimit = 200

// ReadLedgerResult is one read.
type ReadLedgerResult struct {
	Session domain.Session
	Agents  []domain.Agent
	Entries []domain.LedgerEntry
	// Steps is the steps of Entries, in position order: those whose
	// positions are in (the query's AfterPos, LastPos], each the step of
	// its own "step" row, so a reader that pages by position is given
	// every step once, whatever the steps' commit times.
	Steps []domain.TurnStep
	Stuck // the parked agents' parks and the retrying agents' pending wakes
	// LastPos is the position of the last row this read fetched (the
	// query's own AfterPos when it fetched none): a follower's next
	// AfterPos. Fetched is how many ledger rows the read fetched: a
	// page-sized Fetched means more may follow.
	LastPos int64
	Fetched int
}

// Do runs the query for the caller, resolved against the session.
func (u ReadLedger) Do(ctx context.Context, c domain.Caller, q ReadLedgerQuery) (ReadLedgerResult, error) {
	if q.Limit < 0 || q.Limit > 1000 {
		return ReadLedgerResult{}, domain.Invalid("limit out of range", domain.FieldDetail("limit", "range", "0..1000"))
	}
	if q.Limit == 0 {
		q.Limit = DefaultLedgerLimit
	}
	session, err := callerSession(c)
	if err != nil {
		return ReadLedgerResult{}, err
	}
	// the caller judged against the session as it is now (a follower reads
	// again and again)
	admit := func(s domain.Session) error {
		if c = c.Against(s); !c.ReadsLedger() {
			return c.Refuse("the ledger is an operator's read, or a role's granted ledger.read; a participant reads the outbox")
		}
		return nil
	}
	snap, err := snapshotOf(ctx, u.Coord, u.Archives, stuckReads(domain.SnapshotQuery{SessionIDs: []string{session.ID},
		Ledger: true, AfterPos: q.AfterPos, Limit: q.Limit, Steps: true}), admit)
	if err != nil {
		return ReadLedgerResult{}, err
	}
	if err := admit(snap.Session); err != nil {
		return ReadLedgerResult{}, err
	}
	return ledgerPage(snap, c.ReadFilter(snap.Agents), q), nil
}

// ledgerPage is one read's result from the snapshot it was read in. The
// paging rule is the snapshot's: the steps are those of the page's rows,
// read by position in the same snapshot (domain.SnapshotQuery.Steps).
func ledgerPage(snap domain.SessionSnapshot, f domain.ReadFilter, q ReadLedgerQuery) ReadLedgerResult {
	res := ReadLedgerResult{Session: snap.Session, Agents: snap.Agents, Entries: snap.Entries, Steps: snap.Steps, Fetched: len(snap.Entries), Stuck: stuckOf(snap, f)}
	res.LastPos = q.AfterPos
	if len(snap.Entries) > 0 {
		res.LastPos = snap.Entries[len(snap.Entries)-1].Pos
	}
	return res
}
