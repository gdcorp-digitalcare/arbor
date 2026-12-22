package usecase

import (
	"sync/atomic"

	"github.com/loaapp/arbor/telemetry"
)

// ViewServed says which path served a read of view/ledger or view/activity
// (S25): By is "fold" or "reference", and Cause, on a reference read only,
// why (one of the causes the node counts under books.reference).
//
// It is a hint about what the next read of the session will cost, and no
// more: a reader may follow on every frame (read forward as often as it
// likes) while By is "fold", and keeps to at most one forward read a
// second while it is "reference". It is not a contract about the node's
// internals, and a reader that ignores it is still correct.
type ViewServed struct {
	By    string `json:"by"`
	Cause string `json:"cause,omitempty"`
}

// The paths a view's read is served by (ViewServed.By).
const (
	ServedByFold      = "fold"
	ServedByReference = "reference"
)

// bookCause is one of the activity walk's fallbacks (walkFalls): the one
// list both the counters (domain.NodeBooks' Rebuilds and Reference, the
// node's books.rebuilds and books.reference) and a view's ViewServed are
// made from, so a cause counted is a cause served. Its name is the
// telemetry's (telemetry.BooksCause…).
type bookCause uint8

const (
	bookLate bookCause = iota
	bookInconsistent
	bookOpenWrite
	bookOlderHead
	bookBroken
	bookFiltered
	bookGrades
	bookGradesNoJudge
	bookGradesNotPlaced
	bookOversized
	bookCauses // how many: not a cause
)

// name is the cause as the node's metrics and a view's served name it.
func (c bookCause) name() string {
	switch c {
	case bookLate:
		return telemetry.BooksCauseLate
	case bookInconsistent:
		return telemetry.BooksCauseInconsistent
	case bookOpenWrite:
		return telemetry.BooksCauseOpenWrite
	case bookOlderHead:
		return telemetry.BooksCauseOlderHead
	case bookBroken:
		return telemetry.BooksCauseBroken
	case bookFiltered:
		return telemetry.BooksCauseFiltered
	case bookGrades:
		return telemetry.BooksCauseGrades
	case bookGradesNoJudge:
		return telemetry.BooksCauseGradesNoJudge
	case bookGradesNotPlaced:
		return telemetry.BooksCauseGradesNotPlaced
	case bookOversized:
		return telemetry.BooksCauseOversized
	}
	return ""
}

// rebuild says the cause walks the fold again from the first row
// (books.rebuilds) rather than leaving the book to the reference's walk
// (books.reference).
func (c bookCause) rebuild() bool { return c == bookLate || c == bookInconsistent }

// served is what a read whose book took this fallback says: a rebuild is
// still the fold's path (a one-off whole walk, after which the fold goes
// on from its head), every other cause the reference's, named.
func (c bookCause) served() ViewServed {
	if c.rebuild() {
		return ViewServed{By: ServedByFold}
	}
	return ViewServed{By: ServedByReference, Cause: c.name()}
}

// of is the counter of cause c.
func (f *walkFalls) of(c bookCause) *atomic.Int64 {
	switch c {
	case bookLate:
		return &f.late
	case bookInconsistent:
		return &f.inconsistent
	case bookOpenWrite:
		return &f.openWrite
	case bookOlderHead:
		return &f.olderHead
	case bookBroken:
		return &f.broken
	case bookFiltered:
		return &f.filtered
	case bookGrades:
		return &f.grades
	case bookGradesNoJudge:
		return &f.gradesNoJudge
	case bookGradesNotPlaced:
		return &f.gradesNotPlaced
	case bookOversized:
		return &f.oversized
	}
	return nil
}

// count counts one fallback of cause c (f nil: none counted, the walk of a
// fold no books hold) and is what the read it served says: the counter and
// the field taken in one call, so neither is decided by a second rule.
func (f *walkFalls) count(c bookCause) ViewServed {
	if f != nil {
		f.of(c).Add(1)
	}
	return c.served()
}

// servedByFold is a read the fold served without a fallback.
func servedByFold() ViewServed { return ViewServed{By: ServedByFold} }
