package usecase

import "github.com/loaapp/arbor/domain"

// The walk's fold's seams for the tests: its counts.

// testFold is a rows' fold as the books make it (newLedgerFold): the fold
// the tests hold to the reference, grades placed over its books' copies as
// view/activity places them (graded).
func testFold() *ledgerFold { return newLedgerFold() }

// walkStats is the fold's counts (the tests' seam); judged, the grades'
// placements, is no count of the walk's (a placement reads only its book):
// the tests that count them fill it (assembledOverCounted).
type walkStats struct{ served, writes, rebuilds, refs, settles, judged int }

func (w *walkFold) stats() walkStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return walkStats{w.served, w.writes, w.rebuilds, w.refs, w.settles, 0}
}

// assembledOverGraded is assembledOver with grades placed over its book as
// view/activity places them (graded, counted nowhere), or the reference's
// walk with them where the fold cannot serve the book.
func (r sessionRead) assembledOverGraded(rows []domain.LedgerEntry, grades []LedgerGrade, v *foldView, lrows []LedgerRow) *assembler {
	return r.assembledOverCounted(rows, grades, v, lrows, nil)
}

// assembledOverCounted is assembledOverGraded, counting into placed (nil:
// not counted) each placement made afresh over the fold's book.
func (r sessionRead) assembledOverCounted(rows []domain.LedgerEntry, grades []LedgerGrade, v *foldView, lrows []LedgerRow, placed *int) *assembler {
	m := r.assembledOver(rows, v, lrows)
	if len(grades) == 0 {
		return m
	}
	b := m.book
	if b.judge != nil {
		g, now := b.withGrades(grades)
		if g != nil {
			if now && placed != nil {
				*placed++
			}
			return &assembler{r: r, book: g}
		}
	}
	served := b.served
	m = r.walkOver(rows, grades, v, lrows)
	m.book.served = served
	return m
}
