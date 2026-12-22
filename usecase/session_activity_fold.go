package usecase

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The activity walk as a fold (docs/2026-11-13-design-activity-assembler.md §4, step
// 4): the walk's state (assembler: each actor's open activity and facts,
// the turns, the acts, the claims of steps, the pending model texts, the
// open calls) kept between a session's books and advanced write by write
// over the Ledger's rows the rows' fold (ledgerFold, step 3) commits, and
// each activity settled again only when the walk touched it or the current
// state it reads moved.
//
// Nothing a book holds is ever changed (decision 10). The walk's state is
// the fold's working state, written under its mutex by the one assembly in
// flight and read by nobody else; what a book serves is a settled copy of
// each activity (settledCopy), made at the head it was settled at under the
// state it was settled for, and shared by every later book until a write or
// a state change makes it settle again. An older book keeps the copies it
// was given, so it serves exactly what it served, with no lock.
//
// What a later write changes of an earlier act (a call's result, its
// answer or approval, a held call telling it asked, a join's end, a door's
// refusal counted, a served call's inline turns, a pending text becoming
// the reply, a crash's retry, the totals) the walk applies to its working
// state as the reference does, and marks the activity holding the act
// (walkTrack.markAct): it is settled again at the next book and copied, at
// that book's head. What the current state changes (finish's reads: held
// calls as needs, the parks, the retries, receiving now and the epoch, a
// started child's first activity, an idle actor's acts) is applied at each
// book to a copy of the activities it touches (an overlay), never to the
// walk's state; the copy settled is cached by the overlay's inputs
// (overlayKey), so a state that moves back serves what it served. The
// grades are not the fold's: they are placed at read time over a book's
// copies of the activities they judge, from what the book captured when it
// was settled (bookJudge, step 6), with no lock of the walk's; neither the
// walk's state nor its settled copies know of them.
//
// The fold serves a book only at its own head (the rows' fold's, a write's
// end) and for a read that agrees with every read it walked with on what
// the walk read of the session (consistent): else it walks again from the
// first row (rebuild), or the book is the reference's (the head's open
// write, an older head). A rebuild is counted.

// walkFold is a session's walk folded to the rows' fold's head.
type walkFold struct {
	mu sync.Mutex
	m  *assembler
	t  *walkTrack
	// head is the last ledger row walked (a write's end), nrows the
	// Ledger's rows walked
	head  int64
	nrows int
	// broken says a row the fold cannot number as the reference does (a
	// step row with no step): every book is the reference's
	broken bool
	// what the walk read of the session: an actor's and a participant's
	// fixed fields (walkPrint, personPrint) as every read it walked with
	// named them, each actor's close it walked
	actors, people map[string]string
	closes         map[string]int64
	// out is each activity's settled copy and the overlay it was settled
	// under; overlaid the activities whose copy an overlay touched (a key
	// that is not ""), looked at again at every book
	out      map[*activityB]settled
	overlaid map[*activityB]bool
	// strs is the bytes of the strings the settled copies hold (the sum
	// of out's sizes), kept as activities settle: what the books' estimate
	// counts of them
	strs int64
	// counts: the books it served, the writes it walked, its walks from the
	// first row after the first (a read that disagreed, a late index), the
	// books it left to the reference, the activities it settled at its
	// books (a placement of grades settles its judged copies again with no
	// lock of the walk's, and is not counted here)
	served, writes, rebuilds, refs, settles, relinks int
	// steps is the walk's step rows as judge reads them (judgeStep), to its
	// head, appended at each book and never changed in place: a book keeps a
	// capped prefix of it (bookJudge), so a later book's appends are past
	// every older book's end; a rebuild or a drop starts a new list
	steps []judgeStep
	// shape is the version of the fold the last book was made at, which
	// the next is made from (settle): the settled activities in a list kept
	// by chunk, the indexes a book reads by key, each a stack of maps
	shape foldShape
	// falls is where its fallbacks are counted by cause (the books'; nil:
	// not counted)
	falls *walkFalls
}

// settled is an activity's settled copy and its overlay's key.
type settled struct {
	key  string
	ab   *activityB
	size int64 // activityStrings of ab
}

// walkTrack is what a fold's walk records as it passes: the activities it
// touched, where each act is, each actor's first activity, the actors and
// participants it looked for and did not find, a late index.
type walkTrack struct {
	dirty        map[*activityB]bool
	actAB        map[*Act]*activityB
	first        map[string]*activityB
	missedActors map[string]bool
	missedPeople map[string]bool
	// head is the fold's head before the write being walked; stepped says
	// the write's index met a step row; late that a row indexes something
	// an earlier write's walk read without it (an HTTP exchange of an
	// earlier write's step)
	head          int64
	stepped, late bool
	// unfired is, by a scheduled message's seq whose firing row the walk
	// has not met, where the walk read its schedule's name as none: a
	// firing row met after the message was consumed names them (fire).
	// An entry whose firing never comes (a node that died between the post
	// and the firing's append) stays: a firing may come at any later write
	// and still names an activity long closed, so no settle may drop it.
	// It is bounded by the session's scheduled messages consumed with no
	// firing row, and dies with the walk's state (a rebuild's new track,
	// the guard's drop, the fold's book evicted or forgotten).
	unfired map[int64][]firedSite
	// what the walk changed of the book's own since the last book: the
	// turns its steps touched, the serves and the join answers it made
	// (the next version's additions: settle reads and clears them)
	turns  map[turnKey]bool
	serves map[int64]LedgerServes
	joins  map[int64]string
}

// firedSite is a place the walk read a schedule's firing (assembler.fired)
// and found none: a cause of ab's (its index), a batch entry of act's (its
// index), or act's heard fact.
type firedSite struct {
	ab           *activityB
	act          *Act
	cause, batch int
	heard        bool
}

// unfired records where the fold's walk read seq's schedule as none (the
// reference's walk records nothing: it indexes every row before it walks).
func (m *assembler) unfired(seq int64, at firedSite) {
	if m.track == nil {
		return
	}
	if _, ok := m.fired[seq]; ok {
		return
	}
	m.track.unfired[seq] = append(m.track.unfired[seq], at)
}

// fire names seq's schedule where the walk read it as none, as the
// reference's walk would have read it with the firing row indexed first,
// and marks the activities it changed: a firing recorded after the turn
// that consumed its message (FireSchedule posts, then appends the firing in
// a write of its own) is folded at its own row, not by walking again from
// the first. Each slice is replaced, never written in place: a settled copy
// a book holds shares the walk's.
func (t *walkTrack) fire(seq int64, schedule string) {
	for _, at := range t.unfired[seq] {
		switch {
		case at.ab != nil && at.cause < len(at.ab.a.Causes):
			at.ab.a.Causes = slices.Clone(at.ab.a.Causes)
			at.ab.a.Causes[at.cause].Schedule = schedule
			t.dirty[at.ab] = true
		case at.act != nil && at.heard:
			at.act.extras = slices.Clone(at.act.extras)
			for i := range at.act.extras {
				if x := &at.act.extras[i]; x.kind == extraHeard && x.schedule {
					x.key = schedule
				}
			}
			t.markAct(at.act)
		case at.act != nil && at.batch >= 0 && at.batch < len(at.act.Batch):
			at.act.Batch = slices.Clone(at.act.Batch)
			at.act.Batch[at.batch].Schedule = schedule
			t.markAct(at.act)
		}
	}
	delete(t.unfired, seq)
}

func newWalkTrack() *walkTrack {
	return &walkTrack{dirty: map[*activityB]bool{}, actAB: map[*Act]*activityB{}, first: map[string]*activityB{},
		missedActors: map[string]bool{}, missedPeople: map[string]bool{}, unfired: map[int64][]firedSite{},
		turns: map[turnKey]bool{}, serves: map[int64]LedgerServes{}, joins: map[int64]string{}}
}

func (t *walkTrack) consumed(m *assembler, seq int64) bool {
	p, ok := m.processed[seq]
	return ok && p.Pos <= t.head
}

func (t *walkTrack) missActor(id string)  { t.missedActors[id] = true }
func (t *walkTrack) missPerson(id string) { t.missedPeople[id] = true }

func (t *walkTrack) markAct(a *Act) {
	if ab := t.actAB[a]; ab != nil {
		t.dirty[ab] = true
	}
}

func (t *walkTrack) placeAct(ab *activityB, a *Act) {
	t.actAB[a] = ab
	t.dirty[ab] = true
}

// walkPrint is what the walk reads of an actor that never changes once it
// exists; personPrint a participant's. A time is its instant (UnixNano),
// never its print: one instant read in another Location, or with a
// monotonic reading one read had and another not, is the same.
func walkPrint(a domain.Agent) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s|%s|%d|%s|%s", a.ID, a.DisplayName(), a.ParentID, a.DefinitionURN, a.Path, a.InstanceKey, int64(a.Idle), instantOf(a.MaxLifetimeAt), instantOf(a.CreatedAt))
}

// instantOf is t's instant as a print ("" for the zero time).
func instantOf(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return strconv.FormatInt(t.UnixNano(), 10)
}

func personPrint(p domain.Participant) string {
	return p.Subject + "|" + p.Name + "|" + p.Role + "|" + string(p.Audience)
}

// book is the book at v's head for r, from the fold, with no grades (nil:
// the reference's walk serves it, for a book holding the head's open
// write, an older head than the fold's, or rows it cannot number). The
// second result is what the read says it was served by (ready's).
func (w *walkFold) book(r sessionRead, rows []domain.LedgerEntry, v *foldView, lrows []LedgerRow) (*activityBook, ViewServed) {
	w.mu.Lock()
	defer w.mu.Unlock()
	ok, served := w.ready(r, rows, v, lrows)
	if !ok {
		return nil, served
	}
	return w.settle(r, v, lrows), served
}

// drop lets the walk's state go (the books' guard: a session whose book
// with it would be over the whole budget): the next walk, if any, is a
// first walk from the first row. The books that hold its settled copies
// keep them (nothing they hold is the walk's working state); its counts
// and broken stay.
func (w *walkFold) drop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.m, w.t, w.steps, w.shape = nil, nil, nil, foldShape{}
	w.actors, w.people, w.closes = nil, nil, nil
	w.out, w.overlaid, w.strs = nil, nil, 0
	w.head, w.nrows = 0, 0
}

// countTo counts its fallbacks into f (the books').
func (w *walkFold) countTo(f *walkFalls) {
	w.mu.Lock()
	w.falls = f
	w.mu.Unlock()
}

// fall counts one fallback of cause c: a walk again from the first row (a
// rebuild) or a book left to the reference's walk; what the read it serves
// says (walkFalls.count).
func (w *walkFold) fall(c bookCause) ViewServed {
	if c.rebuild() {
		w.rebuilds++
	} else {
		w.refs++
	}
	return w.falls.count(c)
}

// ready folds the walk on to v's head for r: false when the fold cannot
// serve it (the reference's book does). The caller holds mu. Every branch
// that walks the fold again from the first row or leaves the book to the
// reference's walk is counted by its cause (walkFalls), and the count is
// what the read says it was served by (ViewServed): the fold's, a first
// walk and a rebuild among them, or the reference's with the cause.
func (w *walkFold) ready(r sessionRead, rows []domain.LedgerEntry, v *foldView, lrows []LedgerRow) (bool, ViewServed) {
	switch {
	case w.broken:
		// a step row with no step met before: every later book
		return false, w.fall(bookBroken)
	case v.layer != nil || len(lrows) != v.n:
		// rows past the last write's end (the rows' fold's layer; lrows
		// longer than the fold's rows is that layer, by construction). A
		// store's read never ends inside a write (a write is one
		// transaction and its last row is its end, LedgerEntry.ForkPoint,
		// which every store and the archive keep), so outside the harness's
		// cuts inside writes this stays zero; counted all the same, the
		// cheap proof
		return false, w.fall(bookOpenWrite)
	case v.head < w.head:
		// a book at an older head than the fold's: the books' path never
		// asks one (a session's next book folds on from its kept fold's
		// head, under the session's single flight, and the rows' fold's
		// head only grows); a caller folding an older view does
		return false, w.fall(bookOlderHead)
	}
	end := sort.Search(len(rows), func(i int) bool { return rows[i].Pos > v.head })
	for _, e := range rows[sort.Search(len(rows), func(i int) bool { return rows[i].Pos > w.head }):end] {
		if e.Entry == domain.EntryStep && e.Step == nil {
			// no store makes one (each builds a step row with its step;
			// an import skips a step row with none; the archive keeps the
			// step), so this is a guard, counted
			w.broken = true
			return false, w.fall(bookBroken)
		}
	}
	served := servedByFold()
	switch {
	case w.m == nil:
		w.rebuild(r, rows[:end], v, lrows) // the first walk: no fallback
	case !w.consistent(r):
		served = w.fall(bookInconsistent)
		w.rebuild(r, rows[:end], v, lrows)
	default:
		if !w.advance(r, rows[:end], v, lrows) {
			served = w.fall(bookLate)
			w.rebuild(r, rows[:end], v, lrows)
		}
	}
	w.served++
	return true, served
}

// consistent says r names the actors and participants the walk read as
// every read it walked with named them: none it read gone or changed, none
// it looked for and missed now there, and each close at or before the
// fold's head the one it walked.
func (w *walkFold) consistent(r sessionRead) bool {
	for id, p := range w.actors {
		if a, ok := r.byID[id]; !ok || walkPrint(a) != p {
			return false
		}
	}
	for _, a := range r.get.Agents {
		if _, ok := w.actors[a.ID]; !ok && w.t.missedActors[a.ID] {
			return false
		}
		if p := a.ClosedPos; p > 0 && p <= w.head && w.closes[a.ID] != p {
			return false
		}
	}
	for id, p := range w.closes {
		if r.byID[id].ClosedPos != p {
			return false
		}
	}
	seen := map[string]bool{}
	for _, p := range r.get.Session.Participants {
		seen[p.ID] = true
		if old, ok := w.people[p.ID]; ok && old != personPrint(p) || !ok && w.t.missedPeople[p.ID] {
			return false
		}
	}
	for id := range w.people {
		if !seen[id] {
			return false
		}
	}
	return true
}

// know records what r names of the session, after a walk with it.
func (w *walkFold) know(r sessionRead) {
	for _, a := range r.get.Agents {
		w.actors[a.ID] = walkPrint(a)
		if p := a.ClosedPos; p > 0 && p <= w.head {
			w.closes[a.ID] = p
		}
	}
	for _, p := range r.get.Session.Participants {
		w.people[p.ID] = personPrint(p)
	}
}

// rebuild walks rows (to the fold's head) from the first row, as the
// reference does: every row indexed, then every row walked.
func (w *walkFold) rebuild(r sessionRead, rows []domain.LedgerEntry, v *foldView, lrows []LedgerRow) {
	m := r.newAssembler()
	w.m, w.t, w.steps, w.shape = m, newWalkTrack(), nil, newFoldShape()
	m.track = w.t
	w.actors, w.people, w.closes = map[string]string{}, map[string]string{}, map[string]int64{}
	w.out, w.overlaid, w.strs = map[*activityB]settled{}, map[*activityB]bool{}, 0
	m.steps = numberSteps(rows, countSteps(rows))
	m.stepPos = make(map[int64]int64, len(m.steps))
	for pos, n := range m.steps {
		m.stepPos[n] = pos
	}
	w.head, w.nrows = 0, 0
	w.rowsOf(r, v, lrows)
	m.indexRows(rows)
	m.walkRows(rows)
	w.t.late = false
	if len(rows) > 0 {
		w.head = rows[len(rows)-1].Pos
	}
	w.writes += len(writeEndsOf(rows))
	w.know(r)
}

// advance walks the writes of rows past the fold's head, each indexed
// whole and then walked; false when a write indexes what an earlier one's
// walk read without it (the fold walks again from the first row).
func (w *walkFold) advance(r sessionRead, rows []domain.LedgerEntry, v *foldView, lrows []LedgerRow) bool {
	m := w.m
	m.r = r
	f := r.c.ReadFilter(r.get.Agents)
	m.shows = func(agent string) bool { return f.Whole() && f.Reaches(agent) }
	from := sort.Search(len(rows), func(i int) bool { return rows[i].Pos > w.head })
	if from == len(rows) {
		return true
	}
	n := int64(len(m.stepPos))
	for _, e := range rows[from:] {
		if e.Entry == domain.EntryStep && e.Step != nil {
			n++
			m.steps[e.Pos], m.stepPos[n] = n, e.Pos
		}
	}
	w.rowsOf(r, v, lrows)
	start := from
	for i := from; i < len(rows); i++ {
		if !rows[i].ForkPoint && i < len(rows)-1 {
			continue
		}
		write := rows[start : i+1]
		w.t.head, w.t.stepped = w.head, false
		m.indexRows(write)
		if w.t.late {
			return false
		}
		m.walkRows(write)
		w.head = rows[i].Pos
		w.writes++
		start = i + 1
	}
	w.know(r)
	return true
}

// rowsOf puts the Ledger's rows past those the fold walked in the walk's
// map: each as its write made it, or served where the walk reads a field
// the read overlays (the close, the names a lookup missed); a missed name
// is recorded as the walk's own lookups are.
func (w *walkFold) rowsOf(r sessionRead, v *foldView, lrows []LedgerRow) {
	m := w.m
	for i := w.nrows; i < len(lrows); i++ {
		m.lrows[lrows[i].Pos] = &lrows[i]
	}
	for _, i := range v.walked(lrows) {
		if i < w.nrows {
			continue
		}
		row := v.served(lrows, i)
		m.lrows[row.Pos] = &row
		if v.isStale(i) {
			w.missedOf(r, row)
		}
	}
	w.nrows = len(lrows)
}

// missedOf records the actors and participants a stale row names that r
// does not.
func (w *walkFold) missedOf(r sessionRead, row LedgerRow) {
	actor := func(id string) {
		if _, ok := r.byID[id]; id != "" && !ok {
			w.t.missActor(id)
		}
	}
	actor(row.Agent)
	for _, s := range row.Sent {
		actor(s.ToAgent)
	}
	for _, mk := range row.Marks {
		actor(mk.ServedBy)
	}
	for _, c := range row.Consumed {
		if c.Speaker != nil && !hasParticipant(r.get.Session.Participants, c.Speaker.Participant) {
			w.t.missPerson(c.Speaker.Participant)
		}
	}
}

// writeEndsOf is the rows that end a write (and the last).
func writeEndsOf(rows []domain.LedgerEntry) []int64 {
	var out []int64
	for i, e := range rows {
		if e.ForkPoint || i == len(rows)-1 {
			out = append(out, e.Pos)
		}
	}
	return out
}

// overlay is what finish reads of the current state and the grades at one
// book, for the activities it touches.
type overlay struct {
	last      map[string]*activityB // each actor's last activity
	need      map[*Act]*ActivityNeed
	abNeed    map[*activityB]*ActivityNeed
	needKey   map[*activityB]string
	started   map[*Act]string // a started child's act -> the child's first activity
	stKey     map[*activityB]string
	running   map[*activityB]int64
	temps     map[*activityB]*activityB // the activities copied for this book
	synthetic map[*activityB]bool
	syn       []*activityB // the idle actors' activities, in the order finish begins them
}

// overlayOf is what finish reads of the current state at a book, for r
// (the grades aside: bookJudge.place), and the activities in order with an idle
// actor's waiting acts' among them.
func (w *walkFold) overlayOf(r sessionRead) (overlay, []*activityB) {
	ov := w.newOverlay(r)
	all := withIdle(w.m.book.all, ov.syn)
	for _, ab := range all {
		ov.last[ab.a.Actor] = ab
	}
	w.readState(r, &ov)
	return ov, all
}

// withIdle is the fold's activities in order with the idle actors'
// (syn, in the order finish begins them) among them, each after those
// that begin at or before it, as finish's sort puts them.
func withIdle(folded, syn []*activityB) []*activityB {
	all := append(make([]*activityB, 0, len(folded)+len(syn)), folded...)
	for _, ab := range syn {
		i := sort.Search(len(all), func(i int) bool { return all[i].firstPos > ab.firstPos })
		all = append(all[:i:i], append([]*activityB{ab}, all[i:]...)...)
	}
	return all
}

// newOverlay is a book's overlay before the current state is read: each
// actor's open activity as its last, and an idle actor's waiting acts as an
// activity of its own where its next would begin (decision 4), in the order
// finish begins them; it is its actor's last (it sorts after the actor's
// own, begun before the acts).
func (w *walkFold) newOverlay(r sessionRead) overlay {
	m := w.m
	m.r = r
	ov := overlay{last: map[string]*activityB{}, need: map[*Act]*ActivityNeed{}, abNeed: map[*activityB]*ActivityNeed{}, needKey: map[*activityB]string{},
		started: map[*Act]string{}, stKey: map[*activityB]string{}, running: map[*activityB]int64{}, temps: map[*activityB]*activityB{},
		synthetic: map[*activityB]bool{}}
	for agent, f := range m.facts {
		if f.cur != nil {
			ov.last[agent] = f.cur
		}
	}
	for _, agent := range sortedKeys(m.waiting) {
		epoch, at, pos := m.idleStart(agent)
		n := 1
		if f := m.facts[agent]; f != nil {
			n = f.st.N + 1
		}
		ab := m.newActivity(agent, epoch, at, pos, n)
		ab.acts = append([]*Act(nil), m.waiting[agent]...)
		ov.synthetic[ab], ov.temps[ab] = true, ab
		ov.syn = append(ov.syn, ab)
	}
	return ov
}

// readState reads into ov what finish reads of the current state: the held
// calls as needs, a started child's first activity, the turns receiving now.
// ov.last is set.
func (w *walkFold) readState(r sessionRead, ov *overlay) {
	m := w.m
	for _, n := range m.needs() {
		ov.need[n.act] = n.need
		if ov.abNeed[n.ab] == nil {
			ov.abNeed[n.ab] = n.need
		}
		raw, _ := json.Marshal(n.need)
		ov.needKey[n.ab] += n.act.Key + "=" + string(raw) + ";"
	}
	firstOf := func(agent string) string {
		if ab := w.t.first[agent]; ab != nil {
			return ab.a.ID
		}
		if ab := ov.last[agent]; ab != nil && ov.synthetic[ab] {
			return ab.a.ID
		}
		return ""
	}
	for _, child := range sortedKeys(m.started) {
		a := m.started[child]
		if m.isInline(child) {
			continue
		}
		ov.started[a] = firstOf(child)
		if ab := w.t.actAB[a]; ab != nil {
			ov.stKey[ab] += a.Key + "=" + ov.started[a] + ";"
		}
	}
	for _, a := range r.get.Agents {
		if domain.Receiving(a, r.now) {
			if ab := m.turnOf[turnKey{a.ID, a.Epoch}]; ab != nil {
				ov.running[ab] = a.Epoch
			}
		}
	}
}

// output is ab's settled copy for this book: the one the fold holds when
// nothing the walk did or the overlay reads moved for it, else settled
// again (and held).
func (w *walkFold) output(ov overlay, ab *activityB) *activityB {
	last := ov.last[ab.a.Actor] == ab
	if ov.synthetic[ab] {
		return w.settled(ov, ab, last)
	}
	s, ok := w.out[ab]
	if ok && !w.t.dirty[ab] && !w.overlaid[ab] && !ov.touches(ab, last) {
		return s.ab // nothing it reads moved since it was settled
	}
	key := w.overlayKey(ov, ab, last)
	if ok && !w.t.dirty[ab] && s.key == key {
		return s.ab
	}
	out := w.settled(ov, ab, last)
	size := activityStrings(out)
	w.strs += size - s.size // s is zero when none was settled before
	w.out[ab] = settled{key, out, size}
	if key != "" {
		w.overlaid[ab] = true
	} else {
		delete(w.overlaid, ab)
	}
	return out
}

// touches says the overlay reads something of ab's current state.
func (ov overlay) touches(ab *activityB, last bool) bool {
	_, running := ov.running[ab]
	return last || running || ov.needKey[ab] != "" || ov.stKey[ab] != ""
}

// overlayKey is what an activity's settle reads of the current state (""
// when nothing: its copy is the walk's alone): as its actor's last, the
// actor's park, retry, receiving and what holds it open; a turn of its
// running; its needs; its started children's first activities.
func (w *walkFold) overlayKey(ov overlay, ab *activityB, last bool) string {
	var b strings.Builder
	if last {
		r, f := w.m.r, w.m.factsOf(ab.a.Actor)
		a := r.byID[ab.a.Actor]
		_, retry := r.get.Retries[a.ID]
		exp, others := w.m.expecting(f)
		fmt.Fprintf(&b, "last|%v|%v|%v|%v|%v|%v|%v;", a.Status == domain.AgentParked, r.get.Parks[a.ID].Resumable(), domain.Receiving(a, r.now), retry, f.open(), others, exp)
	}
	if e, ok := ov.running[ab]; ok {
		b.WriteString("running|" + strconv.FormatInt(e, 10) + ";")
	}
	b.WriteString(ov.needKey[ab])
	b.WriteString(ov.stKey[ab])
	return b.String()
}

// temp is the book's copy of ab to settle: its acts and turns its own, its
// pending text told (finish's flush), never the walk's.
func (w *walkFold) temp(ov overlay, ab *activityB) *activityB {
	if t := ov.temps[ab]; t != nil {
		return t
	}
	t := *ab
	t.acts = append([]*Act(nil), ab.acts...)
	t.turns = make([]*bookTurn, len(ab.turns))
	for i, bt := range ab.turns {
		c := *bt
		c.steps = c.steps[:len(c.steps):len(c.steps)]
		t.turns[i] = &c
	}
	t.owner = maps.Clone(ab.owner)
	m := w.m
	track := m.track
	m.track = nil
	m.flushPending(&t)
	m.track = track
	ov.temps[ab] = &t
	return &t
}

// settled settles the book's copy of ab and makes it what books hold: its
// acts copied with the overlay's needs and started activities, nothing in
// it shared with the walk's state that the walk changes later.
func (w *walkFold) settled(ov overlay, ab *activityB, last bool) *activityB {
	t := w.temp(ov, ab)
	t.a.Needs = ov.abNeed[ab]
	w.m.settle(t, last)
	w.settles++
	out := &activityB{a: t.a, turns: t.turns, steps: ab.steps[:len(ab.steps):len(ab.steps)], stepTurn: maps.Clone(ab.stepTurn),
		owner: t.owner, settled: t.settled, firstPos: t.firstPos, lastPos: t.lastPos, from: ab,
		// what settle reads of the activity beside its acts and turns, for a
		// placement of grades that settles a copy of this one again
		replied: t.replied}
	if len(t.waiting) > 0 { // none for most: a nil map reads as empty
		out.waiting = maps.Clone(t.waiting)
	}
	if f := t.a.Failure; f != nil {
		c := *f
		out.a.Failure = &c
	}
	out.a.Acts = nil
	out.acts = make([]*Act, len(t.acts))
	copies := make(map[*Act]*Act, len(t.acts))
	for i, a := range t.acts {
		c := *a
		if a.Served != nil {
			s := *a.Served
			c.Served = &s
		}
		if a.Failure != nil {
			f := *a.Failure
			c.Failure = &f
		}
		if n, ok := ov.need[a]; ok {
			c.Needs = n
		}
		if id, ok := ov.started[a]; ok {
			c.Activity = id
		}
		out.acts[i] = &c
		copies[a] = &c
	}
	// the claims name the copies (the links compare them with its acts); a
	// claim by an act of another activity (a call's result, its answer, in
	// a later turn's step) is kept as it is: the walk's own *Act, which the
	// next fold changes under the walk's mutex while books holding this copy
	// are read with no lock. It is compared (linkActivities: is the owner one
	// of this activity's acts), never dereferenced; a dereference through
	// out.settled or out.owner would be a data race
	for n, a := range out.settled {
		if c := copies[a]; c != nil {
			out.settled[n] = c
		}
	}
	for n, a := range out.owner {
		if c := copies[a]; c != nil {
			out.owner[n] = c
		}
	}
	return out
}
