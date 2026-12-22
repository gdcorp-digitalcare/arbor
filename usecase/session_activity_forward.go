package usecase

import (
	"sort"

	"github.com/loaapp/arbor/domain"
)

// The forward read of view/activity (S17, ?after=<pos>): what a page
// already served needs to stay current, cut from the activities the read
// assembled (the book's, or the graded assembly's), never a second pass.
// An activity's pos is its newest step or event row's (S18), but what the
// rest of that row's write holds (a send, the outbox's reply, a spawn,
// the rows up to its fork point) is told in the same activity, so an
// activity is past after when the write its pos is in ends past it (the
// ledger forward read's rule for a step's row, writeEnd); each is sent
// whole and as it stands, in the view's order (the order they began), and
// the page swaps it in by id.
//
// What an earlier activity tells may also come from a later row it does
// not count in its pos: a call's result recorded in a later turn, a held
// call's answer, a park closed by an unpark or its actor's next turn. Those
// activities are sent again too: the activities of the earlier rows the
// Ledger's forward read sends again (activityBook.resent over the rows the
// read covers, each row's activity by the book's link), the newest
// activity at after of every actor a covered event row is of, and the
// activity holding the started act of a child whose first activity is new
// (the act names it). Any other activity with nothing past after is not
// sent.
//
// limit bounds the activities sent. When more are past after, the ones
// whose writes end first go first (every one ending at the cut's
// position with them, so a tie is never split): each sent activity's rows
// then end at or before Newer.After, and every one held back has a row
// past it, so the read from Newer.After sends it; nothing is skipped and
// nothing sent reaches past the position the page is told it has read to.
//
// Newer is always set: the cut's position when activities were held back
// (More), else the head as served (the held book's under the floor), or
// after itself when the head is not past it; its State the print of what
// the activities were overlaid with (viewState). overlaid is the
// activities a state the caller sent that is not that one asks to be sent
// again (overlaidActivities: none when it is the same), whatever their
// position.

// activityForward is out (the view's fields beside its activities, as
// the read made them) with the activities of shown past after; all is the
// ledger b was assembled from.
func activityForward(out SessionActivityView, all []domain.LedgerEntry, b *activityBook, shown []*activityB, after int64, limit int, head int64, state string, overlaid map[string]bool) SessionActivityView {
	var fresh []*activityB
	ends := map[*activityB]int64{}
	for _, ab := range shown {
		if end := posWriteEnd(all, ab.a.Pos); end > after {
			fresh = append(fresh, ab)
			ends[ab] = end
		}
	}
	out.Newer = &LedgerNewer{After: max(after, head), State: state}
	if len(fresh) > limit {
		pos := make([]int64, 0, len(fresh))
		for _, ab := range fresh {
			pos = append(pos, ends[ab])
		}
		sort.Slice(pos, func(i, j int) bool { return pos[i] < pos[j] })
		cut := pos[limit-1]
		kept := fresh[:0:0]
		for _, ab := range fresh {
			if ends[ab] <= cut {
				kept = append(kept, ab)
			}
		}
		if len(kept) < len(fresh) {
			fresh = kept
			out.Newer = &LedgerNewer{After: cut, State: state, More: true}
		}
	}
	send := map[*activityB]bool{}
	for _, ab := range fresh {
		send[ab] = true
	}
	// the earlier activities the rows the read covers change
	lo := sort.Search(len(all), func(i int) bool { return all[i].Pos > after })
	for lo > 0 && lo < len(all) && !all[lo-1].ForkPoint {
		lo-- // a write read in part before: whole, since its rest may tell its step's act
	}
	hi := sort.Search(len(all), func(i int) bool { return all[i].Pos > out.Newer.After })
	seen := all[lo:max(lo, hi)]
	resent := map[string]bool{}
	for id := range overlaid {
		resent[id] = true
	}
	steps := map[string]map[int64]bool{} // an actor's steps among those rows
	for _, i := range b.resent(seen, len(b.rows)) {
		row := b.rows[i]
		if l, ok := b.linkOf(row.SessionStep); ok {
			resent[l.ID] = true // the act that tells the step
		}
		if steps[row.Agent] == nil {
			steps[row.Agent] = map[int64]bool{}
		}
		steps[row.Agent][row.SessionStep] = true
	}
	// each actor's activity that was its newest at after, when a row of the
	// actor's the read covers may close it with no step of its own (an
	// unpark, a park, a crash) or end its being the actor's last (a step
	// that begins its next activity: what the actor's state made of the
	// last one, running, parked, failed, is gone from it); and the activity
	// that started a child whose first activity is new (its started act
	// names it)
	named := map[string]bool{}
	for _, e := range seen {
		if e.FromAgent != "" {
			named[e.FromAgent] = true
		}
		if e.Entry == domain.EntryStep && e.Step != nil {
			named[e.Step.AgentID] = true
		}
	}
	for _, ab := range fresh {
		named[ab.a.Actor] = true // a new activity of its (an inline child's acts while it is idle)
	}
	newest := map[string]*activityB{}
	firsts := map[string]bool{}
	for _, ab := range b.activities().Each() {
		for n := range steps[ab.a.Actor] {
			if _, ok := ab.stepTurn[n]; ok {
				resent[ab.a.ID] = true // the activity the step is in, whose acts it may tell (a step's lesser facts)
			}
		}
		if named[ab.a.Actor] && ab.firstPos <= after {
			newest[ab.a.Actor] = ab
		}
		if ab.a.N == 1 && send[ab] && ab.firstPos > after {
			firsts[ab.a.Actor] = true
		}
	}
	for _, ab := range newest {
		resent[ab.a.ID] = true
	}
	if len(firsts) > 0 {
		for _, ab := range b.activities().Each() {
			for _, act := range ab.acts {
				if act.Kind == ActStarted && firsts[act.To] {
					resent[ab.a.ID] = true
				}
			}
		}
	}
	for _, ab := range shown {
		if _, held := ends[ab]; held && !send[ab] {
			continue // held back past the cut: the read from newer sends it
		}
		if send[ab] || resent[ab.a.ID] {
			out.Activities = append(out.Activities, ab.public())
		}
	}
	return out
}

// posWriteEnd is the position the write holding the row at pos ends at:
// the first fork point at or past it, else the last row (a head whose
// write has not ended).
func posWriteEnd(all []domain.LedgerEntry, pos int64) int64 {
	i := sort.Search(len(all), func(i int) bool { return all[i].Pos >= pos })
	for ; i < len(all); i++ {
		if all[i].ForkPoint {
			return all[i].Pos
		}
	}
	return headOf(all, pos)
}
