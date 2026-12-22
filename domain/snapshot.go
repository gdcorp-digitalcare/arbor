package domain

import (
	"context"
	"time"
)

// SnapshotQuery selects what a SessionSnapshot reads of each of the sessions
// it names, besides the session row, its actors and its ledger head, which it
// always reads. Each part is read in the same snapshot as the rest, across the
// sessions too: a commit is in a snapshot whole or not at all, whichever
// parts and sessions show it. The parts below apply to every session named
// (a position, a limit and a window are each session's own).
//
// The result holds one SessionSnapshot for every distinct id that names a
// session, in the order the ids first appear. An id that names no session is
// absent from the result, not an error; the call is not_found.session (naming
// the first id) only when none of the ids names a session, which is what a
// single id has always answered, and no ids at all is req.invalid.params
// (field session_ids). A reader of many sessions that wants to know which are
// missing compares the result with its ids.
type SnapshotQuery struct {
	SessionIDs []string
	// Ledger reads the session ledger past AfterPos, at most Limit rows (0:
	// every one), as LedgerSince reads it.
	Ledger   bool
	AfterPos int64
	Limit    int
	// Steps reads the session's steps, in position order. With Ledger they
	// are the steps of the rows read: those whose positions are in
	// (AfterPos, the last row's position], taken from the rows themselves
	// (a "step" row carries its step), so none when no row was read and
	// never more than the rows; without it, every step of the session (or
	// the window below), read by position. A step's position is the position of its own
	// row (TurnStep.Pos), so a reader that pages the ledger by position is
	// given every step once, whatever the steps' times (docs/read-write.md
	// W8).
	Steps bool
	// StepsCommittedSince narrows Steps to the steps committed after an
	// instant. StepLimit keeps at most that many (0: every one), the
	// highest positions, still read in position order: a view of what a
	// session did lately (the activity figures) wants its newest steps, never
	// its first. The window is a window of time, never a cursor. Zero: no
	// window.
	StepsCommittedSince time.Time
	StepLimit           int
	// EventKinds reads every ledger event of these kinds, in position order
	// (none named: no events are read).
	EventKinds []string
	// Wakes reads every unprocessed wake message addressed to an actor of
	// the session, due or not, by seq: a pending retry is one
	// (PendingRetryOf).
	Wakes bool
	// Outside reads the session's exchange with the outside past
	// OutsideAfter, at most OutsideLimit (0: every one), as OutsideSince
	// reads it.
	Outside      bool
	OutsideAfter int64
	OutsideLimit int
	// Bindings reads the session's bindings, by id.
	Bindings bool
}

// Sessions is the distinct ids q names, in the order they first appear, or
// req.invalid.params (field session_ids) when it names none. Every store reads
// the ids as this answers them, so the result's order and its absent ids are
// the same everywhere.
func (q SnapshotQuery) Sessions() ([]string, error) {
	if len(q.SessionIDs) == 0 {
		return nil, Invalid("a session read names at least one session", FieldDetail("session_ids", "required", "at least one id"))
	}
	seen := make(map[string]struct{}, len(q.SessionIDs))
	ids := make([]string, 0, len(q.SessionIDs))
	for _, id := range q.SessionIDs {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, nil
}

// SnapshotReader is what reads session snapshots: the one method of Ledger a
// reader of snapshots needs, so a consumer takes the smaller interface.
type SnapshotReader interface {
	SessionSnapshot(ctx context.Context, q SnapshotQuery) ([]SessionSnapshot, error)
}

// SessionSnapshotOf reads one session's snapshot: q names exactly one id
// (anything else is req.invalid.params), and a session that does not exist is
// not_found.session, as it is for every store's SessionSnapshot of a single
// id. It is the call of a reader of one session.
func SessionSnapshotOf(ctx context.Context, r SnapshotReader, q SnapshotQuery) (SessionSnapshot, error) {
	if len(q.SessionIDs) != 1 {
		return SessionSnapshot{}, Invalid("a session read of one session names exactly one id", FieldDetail("session_ids", "required", "one id"))
	}
	snaps, err := r.SessionSnapshot(ctx, q)
	if err != nil {
		return SessionSnapshot{}, err
	}
	if len(snaps) == 0 {
		return SessionSnapshot{}, NotFound("session", q.SessionIDs[0])
	}
	return snaps[0], nil
}

// SessionSnapshot is one session read whole at one ledger position
// (Ledger.SessionSnapshot): the session row and its actors as they were at
// Head, and what the query asked for of the rest. Nothing in it is newer
// than Head and nothing at or below Head is missing from what it holds.
type SessionSnapshot struct {
	Session Session
	Agents  []Agent // in creation order
	// Head is the session's ledger head at the read: the highest position
	// any row of the session holds (an arrival, a consumption, an outbox
	// entry, a fact, a step, an actor's close); 0 for a session without one.
	Head     int64
	Entries  []LedgerEntry
	Steps    []TurnStep
	Events   []LedgerEntry
	Wakes    []Message
	Outside  []OutsideEntry
	Bindings []Binding
}

// StepsOfRows is q's steps when q reads the ledger: the step of every
// "step" row of entries (the rows the same snapshot read), in their
// order, each at its row's position, narrowed by StepsCommittedSince and
// StepLimit (the newest StepLimit of them, still in position order). Every store's SessionSnapshot takes them so, never by a read
// of its own: the steps of a page are exactly those of its rows.
func (q SnapshotQuery) StepsOfRows(entries []LedgerEntry) []TurnStep {
	var out []TurnStep
	for _, e := range entries {
		if e.Entry != EntryStep || e.Step == nil {
			continue
		}
		if !q.StepsCommittedSince.IsZero() && !e.Step.CommittedAt.After(q.StepsCommittedSince) {
			continue
		}
		st := *e.Step
		if st.Pos == 0 {
			st.Pos = e.Pos
		}
		out = append(out, st)
	}
	if q.StepLimit > 0 && len(out) > q.StepLimit {
		out = out[len(out)-q.StepLimit:]
	}
	return out
}
