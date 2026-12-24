package usecase

import (
	"context"
	"sort"

	"github.com/loaapp/arbor/domain"
)

// The forward read of view/ledger (S17, ?after=<pos>): what a page already
// served needs to stay current. Within one session positions become
// visible in order on every store (docs/read-write.md §2, §3.2, §4.4), so a
// read strictly past a position misses nothing; committed rows never
// change, but what an earlier row derives from later ones does (a call's
// state, open, result and result step; a mark's open), as does a running
// turn's summary. A forward read answers three things, each computed over
// the whole ledger in hand (the books' rows), never the page alone:
//
//  1. every step whose write reaches past after, oldest first, at most
//     limit of them (whole writes; a write holds one step at most);
//  2. every earlier row a new row resolves or answers, sent again whole
//     (resentRows);
//  3. the turns of those rows, whole and current.
//
// Newer is always set: the end of the last write returned when more were
// held back (More), else the session's head as read, or after itself when
// the head is not past it; its State the print of the state the rows were
// overlaid with. When the state the caller sent is not that one (or it
// sent none), the read also sends again the rows whose served fields read
// current state (overlaidRows) and each actor's newest turn, whatever
// their position: what a lapsed lease, a held call or a park changed with
// no row of its own.

// ledgerForward is view/ledger read forward from after. The rows come from
// the book (activityBook.rows, built over the whole ledger at its
// assembly), copied where the read links them; the earlier rows to send
// again are found through its index, so a read costs what it returns, not
// the session's length.
func (u SessionViews) ledgerForward(ctx context.Context, r sessionRead, all []domain.LedgerEntry, book *activityBook, after int64, state string, limit int, off int64) (SessionLedgerView, error) {
	out := SessionLedgerView{AsOf: r.now, Head: r.head(), Labels: r.labels(), Steps: SessionSteps{Count: r.get.Session.Meter.Get(domain.CounterSteps)},
		Rows: []LedgerRow{}, Turns: []LedgerTurn{}, Grades: []LedgerGrade{}}
	rows := book.rows
	end := func(i int) int64 { return writeEnd(all, rows[i]) }
	first := sort.Search(len(rows), func(i int) bool { return end(i) > after })
	fresh := rows[first:] // as their writes made them: served below
	newer := &LedgerNewer{After: max(after, r.seenTo(all))}
	if len(fresh) > limit {
		fresh = fresh[:limit]
		newer = &LedgerNewer{After: end(first + limit - 1), More: true}
	}
	lo := sort.Search(len(all), func(i int) bool { return all[i].Pos > after })
	hi := sort.Search(len(all), func(i int) bool { return all[i].Pos > newer.After })
	seen := all[lo:max(lo, hi)] // the rows the read covers past after
	steps := make(map[int64]int64, len(fresh))
	for _, row := range fresh {
		steps[row.Pos] = row.SessionStep + off
	}
	grades, err := u.ledgerGrades(ctx, r, seen, steps)
	if err != nil {
		return SessionLedgerView{}, err
	}
	newer.State = viewState(r.print, grades)
	resent := mergeSorted(book.resent(seen, first), book.turnRows(fresh, first))
	var turns map[turnKey]bool
	if movedSince(state, newer.State).overlay {
		resent = mergeSorted(resent, book.overlaidRows(r, first))
		turns = book.newestTurns(after)
	}
	for _, i := range resent {
		out.Rows = append(out.Rows, linkable(book.servedRow(i)))
	}
	for i := range fresh {
		out.Rows = append(out.Rows, linkable(book.servedRow(first+i)))
	}
	for i := range out.Rows {
		out.Rows[i].SessionStep += off // a windowed book counts from 1
	}
	book.linkRowsAt(out.Rows, off)
	out.Turns = book.turnsOf(out.Rows, r.byID, turns)
	for i := range out.Turns {
		out.Turns[i].FirstStep += off
		out.Turns[i].LastStep += off
	}
	out.Actors = r.lanes(seen, steps)
	out.Newer = newer
	out.Grades = grades
	return out, nil
}

// linkable is a copy of a book's row that linkRows may change: what it
// sets through a pointer or into a slice (the woke's serves, a consumed
// message's answer) is the copy's own.
func linkable(row LedgerRow) LedgerRow {
	if row.Woke != nil {
		w := *row.Woke
		row.Woke = &w
	}
	row.Consumed = append(make([]LedgerConsumed, 0, len(row.Consumed)), row.Consumed...)
	return row
}

// ledgerGrades is the session's grade windows in steps of rows.
func (u SessionViews) ledgerGrades(ctx context.Context, r sessionRead, rows []domain.LedgerEntry, steps map[int64]int64) ([]LedgerGrade, error) {
	out := []LedgerGrade{}
	if u.Grades == nil {
		return out, nil
	}
	gs, err := u.Grades(ctx, r.get.Session.App, r.get.Session.ID)
	if err != nil {
		return nil, err
	}
	for _, g := range gs {
		g.FromStep, g.ToStep = stepAt(rows, steps, g.FromPos), stepAt(rows, steps, g.ToPos)
		out = append(out, g)
	}
	return out, nil
}

// turnRows is the indexes in b.rows, below before, of the earlier steps no
// act claimed of the turns the rows are steps of: such a step is linked
// looking both ways in its turn (settle gives it to a neighbour's act), so
// a turn that grew may link it anew. A claimed step keeps its act.
func (b *activityBook) turnRows(rows []LedgerRow, before int) []int {
	var out []int
	done := map[turnKey]bool{}
	for _, row := range rows {
		k := turnKey{row.Agent, row.Epoch}
		if done[k] {
			continue
		}
		done[k] = true
		t := b.turn(k)
		if t == nil {
			continue
		}
		ab := b.turnAct(k)
		for _, n := range t.steps {
			if ab != nil && ab.owner[n] != nil {
				continue
			}
			if i := b.stepIndex(n); i >= 0 && i < before {
				out = append(out, i)
			}
		}
	}
	sort.Ints(out)
	return out
}

// mergeSorted is the union of two ascending lists of indexes, ascending.
func mergeSorted(a, b []int) []int {
	pick := make(map[int]bool, len(a)+len(b))
	for _, i := range a {
		pick[i] = true
	}
	for _, i := range b {
		pick[i] = true
	}
	return pickedIndexes(pick)
}

// headOf is the position of rows' last row (none: or).
func headOf(rows []domain.LedgerEntry, or int64) int64 {
	if len(rows) == 0 {
		return or
	}
	return rows[len(rows)-1].Pos
}

// writeEnd is the position a step row's write ends at: its fork point,
// else (a write that ran into the next step's, or the head's rows past the
// last write's end) the first fork point past it, or the last row.
func writeEnd(all []domain.LedgerEntry, row LedgerRow) int64 {
	if row.ForkPoint {
		return row.ForkAt
	}
	i := sort.Search(len(all), func(i int) bool { return all[i].Pos >= row.Pos })
	for ; i < len(all); i++ {
		if all[i].ForkPoint {
			return all[i].Pos
		}
	}
	return headOf(all, row.Pos)
}

// resent is the indexes in b.rows, below before, of the earlier rows the
// rows past a position (seen) change, oldest first: a row with a call or a
// held mark whose call id a seen row names (a step's call or result item,
// an event's or an outbox entry's call_id, a held call's note, a call's
// answer or timeout message), and a row with a mark that may still be open
// (held, park, failed) whose actor a seen row is of (a resume, a
// terminate, a later turn closes it). Every other earlier row is as it was
// served.
func (b *activityBook) resent(seen []domain.LedgerEntry, before int) []int {
	pick := map[int]bool{}
	add := func(is []int) {
		for _, i := range is {
			if i < before {
				pick[i] = true
			}
		}
	}
	name := func(id string) {
		if id != "" {
			add(b.callRows(id))
		}
	}
	agents := map[string]bool{}
	actor := func(id string) {
		if id != "" && !agents[id] {
			agents[id] = true
			add(b.markedRows(id))
		}
	}
	for _, e := range seen {
		actor(e.FromAgent)
		if e.Entry == domain.EntryStep && e.Step != nil {
			actor(e.Step.AgentID)
			for _, it := range stepItems(e.Step) {
				name(it.CallID)
			}
		}
		name(callIDOf(e.Payload))
		for _, ev := range heldFacts(e) {
			name(callIDOf(ev.Payload))
		}
		m := domain.Message{Kind: domain.MessageKind(e.Kind), Payload: e.Payload, FromAgent: e.FromAgent}
		if a, ok := domain.IsCallAnswer(m); ok {
			name(a.CallID)
		}
		if id, ok := domain.IsCallTimeout(m); ok {
			name(id)
		}
	}
	out := make([]int, 0, len(pick))
	for i := range pick {
		out = append(out, i)
	}
	sort.Ints(out)
	return out
}
