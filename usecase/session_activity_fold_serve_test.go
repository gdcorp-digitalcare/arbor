//go:build integration

package usecase

import (
	"slices"

	"github.com/loaapp/arbor/domain"
)

// The fold served from itself, with no book made (the tests' own reader of
// the fold: the long walks hold it to the reference's newest page, and the
// bound measures a write with it). Nothing in the node calls it.

// serve is the newest page of limit activities at v's head for r and the
// activities settled again for it (what changed since the fold's last
// book: a forward read's own), from the fold alone: only the activities
// the walk touched or the overlay reads are looked at, and no book is made
// (ok false: the fold cannot serve the head). With grades, every activity
// is looked at (the grades are placed over every copy, bookJudge.place).
func (w *walkFold) serve(r sessionRead, rows []domain.LedgerEntry, grades []LedgerGrade, v *foldView, lrows []LedgerRow, limit int) (page, again []Activity, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ok, _ := w.ready(r, rows, v, lrows); !ok { // a page of activities: it carries no served
		return nil, nil, false
	}
	ov, all := w.pageOverlay(r, grades)
	// settled again: a copy that is not the one the fold held before (an
	// idle actor's is settled at every book, and never held)
	prev := make(map[*activityB]*activityB, len(w.out))
	for ab, s := range w.out {
		prev[ab] = s.ab
	}
	outs := map[*activityB]*activityB{}
	page = []Activity{}
	if len(grades) > 0 {
		// the grades as view/activity places them (bookJudge.place), over
		// every activity's copy in order, from what a book settled now
		// would capture
		copies := make([]*activityB, len(all))
		for i, ab := range all {
			copies[i] = w.output(ov, ab)
			outs[ab] = copies[i]
		}
		w.t.dirty = map[*activityB]bool{}
		judged, ok := w.judgeOf(r).place(copies, w.m.book.turns, w.m.agentTurns, grades)
		if !ok {
			return nil, nil, false
		}
		for i, c := range judged {
			outs[all[i]] = c
		}
		for _, ab := range all[max(len(all)-limit, 0):] {
			page = append(page, outs[ab].public())
		}
	} else {
		look := func(ab *activityB) {
			if _, ok := outs[ab]; !ok {
				outs[ab] = w.output(ov, ab)
			}
		}
		for ab := range w.t.dirty {
			look(ab)
		}
		for ab := range w.overlaid {
			look(ab)
		}
		for _, ab := range ov.last {
			look(ab)
		}
		for ab := range ov.needKey {
			look(ab)
		}
		for ab := range ov.running {
			look(ab)
		}
		for ab := range ov.stKey {
			look(ab)
		}
		w.t.dirty = map[*activityB]bool{}
		// the newest page: the fold's activities and the idle actors' in order,
		// from the end (one of the idle's sorts after the fold's at its position)
		folded, syn := w.m.book.all, ov.syn
		for len(page) < limit && (len(folded) > 0 || len(syn) > 0) {
			var ab *activityB
			if len(syn) > 0 && (len(folded) == 0 || syn[len(syn)-1].firstPos >= folded[len(folded)-1].firstPos) {
				ab, syn = syn[len(syn)-1], syn[:len(syn)-1]
			} else {
				ab, folded = folded[len(folded)-1], folded[:len(folded)-1]
			}
			o := outs[ab]
			if o == nil {
				o = w.out[ab].ab
			}
			page = append(page, o.public())
		}
		slices.Reverse(page)
	}
	for ab, o := range outs {
		if p, ok := prev[ab]; !ok || p != o {
			again = append(again, o.public())
		}
	}
	return page, again, true
}

// pageOverlay is overlayOf for serve: with no grades, the idle actors'
// activities are each its actor's last and the fold's own are not ordered
// (the page is read from the end); with grades, overlayOf's (the grades are
// placed over every activity's copy in order).
func (w *walkFold) pageOverlay(r sessionRead, grades []LedgerGrade) (overlay, []*activityB) {
	if len(grades) > 0 {
		return w.overlayOf(r)
	}
	ov := w.newOverlay(r)
	for _, ab := range ov.syn {
		ov.last[ab.a.Actor] = ab
	}
	w.readState(r, &ov)
	return ov, nil
}
