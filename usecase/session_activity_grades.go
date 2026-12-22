package usecase

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// Grades as an overlay (docs/2026-11-13-design-activity-assembler.md §7, step 6): a
// session's grades are module state, not ledger rows, so the walk's fold
// and the copies it settles know nothing of them. At a read of
// view/activity they are placed over the book it is served, from that book
// alone: the reference's judge, run over what the book captured of the walk
// when it was settled (bookJudge: the step rows to its head, each actor's
// open facts, the read), puts each judged act where the reference puts it
// (into a copy of the book's copy of the activity), and each activity a
// grade judged is settled again on that copy, since what settle derives
// reads the judged acts (an act's steps, its position and words; the
// activity's position, its being bookkeeping alone, and the end of an
// activity with no turn of its own). Every other activity is the book's own
// copy. No lock of the walk's is taken, and the walk moving on (another
// reader's book, a rebuild, a drop) changes nothing a book captured: its
// steps are a prefix of a list the walk only appends to, its facts and its
// copies its own. What it costs: the grades' windows, the judged
// activities' settle, and a list of the book's activities with those
// copies swapped in; cached on the book by the grades it was placed for, so
// a second read at the same head and grades costs a digest of them.

// bookJudge is what a book of the walk's fold keeps to place grades over
// its copies, all of it settled when the book was (never changed after):
// the read it was settled for; the walk's step rows to its head (a capped
// prefix of walkFold.steps, which the walk only appends to and drops whole);
// each actor's open facts as settle read them then (an activity's outcome,
// its expecting and its end, for its actor's last).
//
// What it keeps reachable: each judgeStep's owner is a walk's activity, as
// each settled copy's from is (and a claim by another activity's act, its
// owner and settled maps' values), so a book held after the walk dropped or
// rebuilt its state (walkFold.drop, a rebuild) keeps those activities, with
// their acts, turns and maps, alive until the book goes. Those are the
// activities the book's own copies were settled from, so it roughly doubles
// what such a book holds of its activities for as long as it outlives its
// walk. The books' estimate (bookCounts.folded) does not count it as a separate
// term: it counts the walk's state of a kept entry once, and a book that
// outlives its walk is either that entry's (its walk dropped only by the
// guard, which replaces the entry with the guard's book at once) or held by
// a reader alone (outside the bound, as every book not kept is). Measured
// on the long ledger at 10,000 rows, a book held past its walk's drop keeps
// 9.7 MB of the walk's activities alive, about 970 bytes a row (of the
// 3,000 a row the estimate counts for a kept entry with its walk).
type bookJudge struct {
	r     sessionRead
	steps []judgeStep
	facts map[string]lastFacts
}

// lastFacts is an actor's outstanding facts as settle reads them
// (assembler.openFacts): its activity not over, and, when it is not, who
// it waits on.
type lastFacts struct {
	open, others bool
	expecting    []ActivityExpected
}

// judgeOf is the bookJudge of the book settled now for r. The caller holds
// mu.
func (w *walkFold) judgeOf(r sessionRead) *bookJudge {
	m := w.m
	for i := len(w.steps); i < len(m.stepRows); i++ {
		pos := m.stepRows[i]
		s := judgeStep{pos: pos}
		if lr := m.lrows[pos]; lr != nil {
			s.step, s.epoch, s.agent, s.at = lr.SessionStep, lr.Epoch, lr.Agent, lr.At
			if ab := m.stepOf[lr.SessionStep]; ab != nil {
				s.owner, s.first, s.changed = ab, ab.firstPos, ab.changed[lr.SessionStep]
			}
		} else {
			s.step = -1 // no row: judge skips it, as the reference's walk does
		}
		w.steps = append(w.steps, s)
	}
	facts := make(map[string]lastFacts, len(m.facts))
	for agent, f := range m.facts {
		x := lastFacts{open: f.open()}
		if x.open {
			x.expecting, x.others = m.expecting(f)
		}
		facts[agent] = x
	}
	return &bookJudge{r: r, steps: w.steps[:len(w.steps):len(w.steps)], facts: facts}
}

// posOf is the position of a session step's row (0: none).
func (j *bookJudge) posOf(step int64) int64 {
	if i := j.stepIndex(step); i >= 0 {
		return j.steps[i].pos
	}
	return 0
}

// changedAt says session step s, held by the walk's activity owner,
// changed its actor's state (false: owner does not hold it).
func (j *bookJudge) changedAt(owner *activityB, s int64) bool {
	if i := j.stepIndex(s); i >= 0 && j.steps[i].owner == owner {
		return j.steps[i].changed
	}
	return false
}

// stepIndex is the index of session step n among the steps (-1: none):
// the steps are numbered in order from 1, so the n-th, checked; else a
// search by number.
func (j *bookJudge) stepIndex(n int64) int {
	if n <= 0 {
		return -1
	}
	if i := int(n - 1); i < len(j.steps) && j.steps[i].step == n {
		return i
	}
	i := sort.Search(len(j.steps), func(i int) bool { return j.steps[i].step >= n })
	if i < len(j.steps) && j.steps[i].step == n {
		return i
	}
	return -1
}

// bookSteps is a book's steps as judge reads them (gradeSteps), with its
// copies in order: a step's holder is the book's copy of the walk's
// activity holding it. missed says a holder was not found (not reached:
// every step a book captured is held by an activity the book copied).
type bookSteps struct {
	steps  []judgeStep
	all    actList
	missed bool
}

func (s *bookSteps) window(from, to int64, f func(judgeStep)) {
	i := sort.Search(len(s.steps), func(i int) bool { return s.steps[i].pos >= from })
	for _, st := range s.steps[i:] {
		if st.pos > to {
			break
		}
		if st.step < 0 {
			continue
		}
		f(st)
	}
}

func (s *bookSteps) holder(st judgeStep) *activityB {
	if i := copyIndex(s.all, st.owner, st.first); i >= 0 {
		return s.all.At(i)
	}
	s.missed = true
	return nil
}

// place is grades placed over a book's copies (all, in order; turns and
// agentTurns the book's) as the reference's judge places them, from j
// alone, and each activity a grade judged settled again on a copy of the
// book's copy: the copies by their index in all (false: a judged
// activity's copy was not found; not reached). Nothing of the book's is
// changed, and nothing of the walk's is read. Its settles are not counted
// in the walk's (walkFold.settles counts the fold's own, at its books).
func (j *bookJudge) place(all []*activityB, turns map[turnKey]*bookTurn, agentTurns map[string][]turnKey, grades []LedgerGrade) (map[int]*activityB, bool) {
	return j.placeOver(listOf(all), func(k turnKey) *bookTurn { return turns[k] }, func(a string) []turnKey { return agentTurns[a] }, grades)
}

// placeOver is place over a book's activities and its turns, read by key.
func (j *bookJudge) placeOver(all actList, turn func(turnKey) *bookTurn, keys func(string) []turnKey, grades []LedgerGrade) (map[int]*activityB, bool) {
	src := &bookSteps{steps: j.steps, all: all}
	m := &assembler{r: j.r, judging: j, book: &activityBook{}, turnBy: turn, keysOf: keys}
	temps := map[*activityB]*activityB{}
	var order []*activityB
	m.judge(grades, src, all.Slice, func(c *activityB) *activityB {
		t := temps[c]
		if t == nil {
			t = settleCopy(c)
			temps[c] = t
			order = append(order, c)
		}
		return t
	})
	if src.missed {
		return nil, false
	}
	out := make(map[int]*activityB, len(order))
	for _, c := range order {
		i := copyIndex(all, c.from, c.firstPos)
		if i < 0 || all.At(i) != c {
			return nil, false
		}
		t := temps[c]
		m.settle(t, lastOfActor(all, i))
		out[i] = t
	}
	return out, true
}

// lastOfActor says all[i] is its actor's last activity in all (the
// overlay's last: every activity in order, the last of each actor's).
func lastOfActor(all actList, i int) bool {
	actor := all.At(i).a.Actor
	for j, n := i+1, all.Len(); j < n; j++ {
		if all.At(j).a.Actor == actor {
			return false
		}
	}
	return true
}

// settleCopy is a book's copy c as settle may write it: its acts, their
// failures and served copied, its turns copied, its claims naming the new
// acts (a claim by another activity's act kept as it is, compared only);
// everything settle reads and never writes (its steps, the steps' turns,
// its causes) shared with c.
func settleCopy(c *activityB) *activityB {
	t := *c
	t.turns = make([]*bookTurn, len(c.turns))
	for i, bt := range c.turns {
		x := *bt
		x.steps = x.steps[:len(x.steps):len(x.steps)]
		t.turns[i] = &x
	}
	t.acts = make([]*Act, len(c.acts))
	copies := make(map[*Act]*Act, len(c.acts))
	for i, a := range c.acts {
		x := *a
		if a.Served != nil {
			s := *a.Served
			x.Served = &s
		}
		if a.Failure != nil {
			f := *a.Failure
			x.Failure = &f
		}
		t.acts[i], copies[a] = &x, &x
	}
	t.owner = make(map[int64]*Act, len(c.owner))
	for n, a := range c.owner {
		if x := copies[a]; x != nil {
			a = x
		}
		t.owner[n] = a
	}
	t.settled = nil
	return &t
}

// gradedCache is the last book with grades placed over a book (key: the
// grades' digest, gradesKey). Two readers at once may both place them; both
// are the same book.
//
// bytes is its estimate (gradedBytesOf), charged to the books' bound when
// it is stored: charge (set by the books when the book is kept; nil: a
// book no books hold) adds a change of it to the kept entry's estimate and
// the books' total, evicting other books as a put does, and says false
// when it cannot fit (the graded book is then served and not cached).
// unkeyed (set with charge) counts a placement whose grades have no digest
// (gradesKey). The lock order: mu first, then the books' (charge takes
// ActivityBooks.mu while mu is held); nothing that holds the books' lock
// takes mu.
type gradedCache struct {
	mu      sync.Mutex
	key     string
	book    *activityBook
	bytes   int64
	charge  func(delta int64) bool
	unkeyed *atomic.Int64
}

// gradesKey is the digest of grades as they are given: every field and
// their order (judge places them in order, so an order is part of what it
// makes). Not the state print's half (gradesChain): that one is sorted,
// drops a page's step fields and is cut to 32 bits, enough to tell a page
// its grades moved, not to name a cached book. The key is at least as fine:
// whenever the print's half moves, so does the key (the grades differ as
// given), so a cached book is never served for grades a forward read was
// told moved; order alone or a page's fields move the key alone, which
// costs a placement again (TestTheGradedCacheKeyIsAtLeastAsFineAsTheStatePrint);
// the node hands grades in one order for one set (the root's
// sessionGrades), so from the node only a changed set moves it. false: the
// grades do not encode (a score that is not a finite number), and have no
// digest: nothing is cached or served from the cache for them.
func gradesKey(grades []LedgerGrade) (string, bool) {
	raw, err := json.Marshal(grades)
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), true
}

// graded is b with grades placed over it: the fold's overlay where b is a
// book of the walk's fold (it carries a bookJudge), from b alone and with
// no lock of the walk's, so no reader of a book waits on the fold and none
// finds it moved; else the reference's walk with the grades (over the
// Ledger's rows b holds when it has a fold's, else from the first row),
// counted by why (falls nil: not counted), one cause a read:
//   - a filtered caller's book (its own, for what it may read): already
//     counted as filtered by ledgerBook, and served so, not counted again;
//   - the guard's book (a session too large for the walk's fold), or a node
//     with no books: grades;
//   - a book the fold's own fallback made (open_write, older_head, broken:
//     no read of the node's reaches them), which carries nothing to place
//     grades over: grades_no_judge;
//   - a placement that could not find a judged activity's copy in its book
//     (not reached): grades_not_placed.
func (r sessionRead) graded(rows []domain.LedgerEntry, b *activityBook, grades []LedgerGrade, falls *walkFalls) *activityBook {
	if b.gradesKey != "" {
		if k, ok := gradesKey(grades); ok && k == b.gradesKey {
			// the guard's walk already placed these grades (one walk): the
			// cause is counted as the second walk counted it
			c := *b
			c.served = falls.count(bookGrades)
			return &c
		}
	}
	g, _ := b.withGrades(grades)
	if g != nil {
		return g
	}
	if falls != nil {
		falls.walks.Add(1) // each way out of here walks the ledger
	}
	if !r.c.ReadFilter(r.get.Agents).Whole() {
		g = r.assemble(rows, grades)
		g.served = b.served // counted once, as filtered
		return g
	}
	cause := bookGrades
	switch {
	case falls == nil, b.served.Cause == telemetry.BooksCauseOversized:
	case b.judge != nil:
		cause = bookGradesNotPlaced
	default:
		cause = bookGradesNoJudge
	}
	if b.fold != nil {
		g = r.walkOver(rows, grades, b.fold, b.rows).book
	} else {
		g = r.assemble(rows, grades)
	}
	g.served = falls.count(cause)
	return g
}

// withGrades is b with grades placed over its copies (nil: b is not a
// fold's book, or the placement failed), and whether it placed them now
// (false: from the cache). The placement reads only b (bookJudge.place);
// its result is cached on b by the grades' digest, and the cache's bytes
// charged to the books' bound (gradedCache.charge); grades with no digest
// (gradesKey) are placed afresh at every read, never cached, and counted.
func (b *activityBook) withGrades(grades []LedgerGrade) (*activityBook, bool) {
	if b.judge == nil || b.graded == nil {
		return nil, false
	}
	key, keyed := gradesKey(grades)
	c := b.graded
	c.mu.Lock()
	if keyed && c.book != nil && c.key == key {
		g := c.book
		c.mu.Unlock()
		return g, false
	}
	if !keyed && c.unkeyed != nil {
		c.unkeyed.Add(1)
	}
	c.mu.Unlock()
	judged, ok := b.judge.placeOver(b.activities(), b.turn, b.agentKeys, grades)
	if !ok {
		return nil, false
	}
	g := b.swapped(judged)
	if !keyed {
		return g, true
	}
	size := gradedBytesOf(b.activities().Len(), judged)
	c.mu.Lock()
	if c.charge == nil || c.charge(size-c.bytes) {
		c.key, c.book, c.bytes = key, g, size
	}
	c.mu.Unlock()
	return g, true
}

// swapped is b with the activities at judged's indexes swapped for its
// copies: everything else of b's, shared (a judged act claims no step, so
// the links, the turns and their outcomes are b's). Its turnOf still names
// b's copies: view/ledger's forward read is the only reader, and view/ledger
// is never graded.
func (b *activityBook) swapped(judged map[int]*activityB) *activityBook {
	g := *b
	g.judge, g.graded = nil, nil
	g.pv, g.all = nil, nil
	if b.pv != nil {
		v := *b.pv
		v.list = v.list.replaced(judged)
		g.pv = &v
	} else {
		g.all = b.activities().replaced(judged).Slice()
	}
	return &g
}

// copyIndex is the index in all (copies in the order they begin) of the
// copy settled from the walk's activity ab, which begins at first (-1:
// none). ab is compared, never dereferenced.
func copyIndex(all actList, ab *activityB, first int64) int {
	n := all.Len()
	i := sort.Search(n, func(i int) bool { return all.At(i).firstPos >= first })
	for ; i < n && all.At(i).firstPos == first; i++ {
		if all.At(i).from == ab {
			return i
		}
	}
	for i, c := range all.Each() { // the order by first position is the fold's; never trusted blind
		if c.from == ab {
			return i
		}
	}
	return -1
}

// The graded cache's estimate (gradedBytesOf), fitted to the retained size
// TestTheBookEstimate measures for a graded long ledger: the swapped list's
// chunk table and the chunks it copies, and each judged copy: what a copy costs whatever
// its size, and an act's share (its struct, its words, its claims).
const (
	gradedCopyBytes = 3 << 10
	gradedActBytes  = 1 << 10
)

// gradedBytesOf estimates what a graded book over n activities with judged
// copies keeps beside the book it was placed over.
func gradedBytesOf(n int, judged map[int]*activityB) int64 {
	// the swapped list shares every chunk of the book's it does not touch
	// (actList.replaced): its table, and a copy of the chunk of each copy
	chunks := n/listChunk + 1
	size := int64(24*chunks) + int64(min(len(judged), chunks))*listChunk*8
	for _, ab := range judged {
		size += gradedCopyBytes + int64(len(ab.acts))*gradedActBytes
	}
	return size
}
