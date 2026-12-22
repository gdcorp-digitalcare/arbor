package match

import (
	"slices"

	"github.com/loaapp/arbor/domain"
)

// Stream is the matcher fed a ledger an entry at a time, as a session
// commits it (a monitor's reader): Feed yields the slices the entry
// completed, End the ones the end of the read settles. Fed a whole ledger
// and ended, it yields what Match does (in the order they were known, not
// Match's order). Not safe for concurrent use.
type Stream struct {
	m       Matcher
	t       *tracker
	root    node
	best    *Slice // once: the first match so far, not yet given
	given   bool   // once: the first match is given
	windows []*widening
}

// Stream starts a stream of the matcher over a session's ledger; as finds
// its actors (an actor it does not know matches nothing).
func (m Matcher) Stream(as Actors) *Stream {
	t := &tracker{as: as, turns: map[string]*sturn{}, calls: map[[2]string]*scall{}, arrivals: map[int64]domain.LedgerEntry{}}
	s := &Stream{m: m, t: t}
	s.root = t.build(m.When)
	return s
}

// Feed reads the next entry (in position order) and yields the slices
// complete with it.
func (s *Stream) Feed(e domain.LedgerEntry) []Slice {
	s.t.feed(e)
	return s.cycle()
}

// End ends the read: closed says the session has closed. It yields what
// the end settles: a close's slice, a not that can no longer happen, a
// window that reached the end (partial when the session is open). A
// stream is not fed after it ends.
func (s *Stream) End(closed bool) []Slice {
	s.t.end(closed)
	return s.cycle()
}

// cycle settles what the read so far settles.
func (s *Stream) cycle() []Slice {
	nat := s.root.step()
	if s.m.Once {
		for _, x := range nat {
			if !s.given && (s.best == nil || less(x, *s.best)) {
				b := x
				s.best = &b
			}
		}
		nat = nil
		if !s.given && s.best != nil && s.root.openFrom() > s.best.From {
			nat, s.given = []Slice{*s.best}, true
		}
	}
	for _, x := range nat {
		s.windows = append(s.windows, s.t.widening(x, s.m.extendOf()))
	}
	var out []Slice
	keep := s.windows[:0]
	for _, w := range s.windows {
		if got, ok := s.t.settle(w); ok {
			out = append(out, got)
		} else {
			keep = append(keep, w)
		}
	}
	s.windows = keep
	return out
}

// ---- the ledger as it is read ----

// row is what the stream keeps of every entry: its position, whose commit
// it is in (commitOf), the actor of a step row, whether it ends a write.
type row struct {
	pos    int64
	commit string
	step   string
	isStep bool
	end    bool
}

// tracker follows the ledger: the open write, each actor's open turn, the
// calls awaiting their results, the messages that arrived; at each write's
// end it hands its leaves what completed.
type tracker struct {
	as       Actors
	rows     []row
	lastEnd  int64
	write    *swrite
	turns    map[string]*sturn
	calls    map[[2]string]*scall
	arrivals map[int64]domain.LedgerEntry
	leaves   []*leaf
	ended    bool
	closed   bool
}

type swrite struct {
	from, fork int64
	step       *domain.TurnStep
	agent      string
	hasStep    bool
	caps       []string
}

type sturn struct {
	agent    string
	from     int64
	fork     int64
	consumed []domain.LedgerEntry
}

type scall struct {
	name       string
	from, fork int64
}

// what a write's end completed
type event struct {
	kind     int
	slice    Slice
	name     string
	labels   map[string]string
	consumed []domain.LedgerEntry
}

const (
	evTurn = iota
	evCall
	evLabels
	evCap
	evClose
)

func (t *tracker) feed(e domain.LedgerEntry) {
	r := row{pos: e.Pos, commit: commitOf(e), end: e.ForkPoint}
	r.step, r.isStep = stepAgent(e)
	t.rows = append(t.rows, r)
	if t.write == nil {
		t.write = &swrite{from: e.Pos, fork: t.lastEnd}
	}
	w := t.write
	switch {
	case r.isStep && !w.hasStep:
		w.hasStep, w.step, w.agent = true, e.Step, r.step
	case isCap(e):
		w.caps = append(w.caps, e.FromAgent)
	case e.Entry == "message":
		t.arrivals[e.Seq] = e
	}
	if e.ForkPoint {
		t.endWrite(e.Pos)
	}
}

// endWrite closes the open write at end and hands the leaves what it
// completed.
func (t *tracker) endWrite(end int64) {
	w := t.write
	t.write, t.lastEnd = nil, end
	var evs []event
	fork := w.fork
	if w.hasStep {
		x := w.agent
		tr := t.turns[x]
		if tr == nil {
			tr = &sturn{agent: x, from: w.from, fork: w.fork}
			t.turns[x] = tr
		}
		fork = tr.fork
		f := factsOf(w.step)
		if w.step != nil {
			for _, seq := range w.step.Processed {
				if a, ok := t.arrivals[seq]; ok {
					tr.consumed = append(tr.consumed, a)
				}
			}
		}
		for _, c := range f.calls {
			t.calls[[2]string{x, c[0]}] = &scall{name: c[1], from: w.from, fork: tr.fork}
		}
		for _, id := range f.results {
			if c, ok := t.calls[[2]string{x, id}]; ok {
				evs = append(evs, event{kind: evCall, name: c.name, slice: Slice{From: c.from, To: end, Fork: c.fork, Actors: []string{x}}})
				delete(t.calls, [2]string{x, id})
			}
		}
		if f.labels != nil {
			evs = append(evs, event{kind: evLabels, labels: f.labels, slice: Slice{From: w.from, To: end, Fork: tr.fork, Actors: []string{x}}})
		}
		if w.step != nil && w.step.Final {
			evs = append(evs, event{kind: evTurn, consumed: tr.consumed, slice: Slice{From: tr.from, To: end, Fork: tr.fork, Actors: []string{x}}})
			delete(t.turns, x)
		}
	}
	for _, y := range w.caps {
		evs = append(evs, event{kind: evCap, slice: Slice{From: w.from, To: end, Fork: fork, Actors: []string{y}}})
	}
	for _, l := range t.leaves {
		for _, ev := range evs {
			l.offer(ev)
		}
	}
}

// end ends the read: the close's slice to the leaves that want it.
func (t *tracker) end(closed bool) {
	t.ended, t.closed = true, closed
	if !closed || len(t.rows) == 0 {
		return
	}
	ev := event{kind: evClose, slice: Slice{From: t.rows[0].pos, To: t.rows[len(t.rows)-1].pos}}
	for _, l := range t.leaves {
		l.offer(ev)
	}
}

// ---- the tree ----

// node is a condition being read: step takes what its children
// completed and yields the slices it now knows; openFrom is the least
// From any slice it may still yield can have (none: it yields no more
// that starts at or before what has been read).
type node interface {
	step() []Slice
	openFrom() int64
	seen() []Slice
}

// build is the condition's node.
func (t *tracker) build(c Condition) node {
	switch {
	case len(c.Or) > 0:
		o := &orNode{}
		for _, x := range c.Or {
			o.kids = append(o.kids, t.build(x))
		}
		return o
	case len(c.And) > 0:
		a := &andNode{first: t.build(c.And[0])}
		for _, x := range c.And[1:] {
			if x.Not != nil {
				a.ops = append(a.ops, operandNode{n: t.build(*x.Not), not: true})
			} else {
				a.ops = append(a.ops, operandNode{n: t.build(x)})
			}
		}
		return a
	}
	l := &leaf{t: t, c: c}
	t.leaves = append(t.leaves, l)
	return l
}

// all is a node's slices so far, each once.
type all struct{ slices []Slice }

func (a *all) add(ss []Slice) []Slice {
	var fresh []Slice
	for _, s := range ss {
		dup := false
		for _, x := range a.slices {
			dup = dup || same(x, s)
		}
		if !dup {
			a.slices = append(a.slices, s)
			fresh = append(fresh, s)
		}
	}
	return fresh
}

func (a *all) seen() []Slice { return a.slices }

// leaf is a condition of the vocabulary.
type leaf struct {
	all
	t     *tracker
	c     Condition
	fresh []Slice
}

func (l *leaf) offer(ev event) {
	c, as := l.c, l.t.as
	keep := false
	switch {
	case c.ActorRan != nil:
		keep = ev.kind == evTurn && as.is(ev.slice.Actors[0], c.ActorRan.Definition)
	case c.MessageArrived != nil:
		if ev.kind == evTurn && as.isRoot(ev.slice.Actors[0], c.MessageArrived.Root) {
			for _, m := range ev.consumed {
				keep = keep || m.Kind == c.MessageArrived.Kind && m.ToAgent == ev.slice.Actors[0]
			}
		}
	case c.ToolCalled != nil:
		keep = ev.kind == evCall && ev.name == c.ToolCalled.Name
	case c.LabelSet != nil:
		v, ok := ev.labels[c.LabelSet.Key]
		keep = ev.kind == evLabels && ok && v == c.LabelSet.Value
	case c.CapFired != nil:
		keep = ev.kind == evCap
	case c.SessionClosed != nil:
		keep = ev.kind == evClose
	}
	if keep {
		l.fresh = append(l.fresh, ev.slice)
	}
}

func (l *leaf) step() []Slice {
	out := l.add(l.fresh)
	l.fresh = nil
	return out
}

func (l *leaf) openFrom() int64 {
	t, c := l.t, l.c
	if t.ended {
		return none
	}
	least := int64(none)
	switch {
	case c.ActorRan != nil:
		for _, tr := range t.turns {
			if t.as.is(tr.agent, c.ActorRan.Definition) {
				least = min(least, tr.from)
			}
		}
	case c.MessageArrived != nil:
		for _, tr := range t.turns {
			if t.as.isRoot(tr.agent, c.MessageArrived.Root) {
				least = min(least, tr.from)
			}
		}
	case c.ToolCalled != nil:
		for _, call := range t.calls {
			if call.name == c.ToolCalled.Name {
				least = min(least, call.from)
			}
		}
	case c.SessionClosed != nil:
		// the close's slice starts at the first row
		if len(t.rows) > 0 {
			return t.rows[0].pos
		}
		return 0
	}
	return least
}

// orNode is the union of its kids.
type orNode struct {
	all
	kids []node
}

func (o *orNode) step() []Slice {
	var got []Slice
	for _, k := range o.kids {
		got = append(got, k.step()...)
	}
	return o.add(got)
}

func (o *orNode) openFrom() int64 {
	least := int64(none)
	for _, k := range o.kids {
		least = min(least, k.openFrom())
	}
	return least
}

// andNode is its first operand's slices where every other operand holds:
// a slice of it overlaps (or, for a not, none does and none can).
type andNode struct {
	all
	first   node
	ops     []operandNode
	pending []Slice
}

type operandNode struct {
	n   node
	not bool
}

func (a *andNode) step() []Slice {
	a.pending = append(a.pending, a.first.step()...)
	for _, op := range a.ops {
		op.n.step()
	}
	var out []Slice
	keep := a.pending[:0]
	for _, s := range a.pending {
		switch a.decide(s) {
		case yes:
			out = append(out, s)
		case maybe:
			keep = append(keep, s)
		}
	}
	a.pending = keep
	return a.add(out)
}

const (
	no = iota
	yes
	maybe
)

// decide says whether s holds every operand, does not, or cannot be told
// yet: an operand's slice that would overlap it may still come (one that
// starts at or before s ends).
func (a *andNode) decide(s Slice) int {
	verdict := yes
	for _, op := range a.ops {
		hit := slices.ContainsFunc(op.n.seen(), func(b Slice) bool { return overlaps(s, b) })
		settled := hit || op.n.openFrom() > s.To
		switch {
		case !settled:
			verdict = maybe
		case hit == op.not:
			return no
		}
	}
	return verdict
}

func (a *andNode) openFrom() int64 {
	least := a.first.openFrom()
	for _, s := range a.pending {
		least = min(least, s.From)
	}
	return least
}

// ---- the window ----

// widening is a natural slice whose window is being read to its end.
type widening struct {
	s      Slice
	win    Window
	parent string // subtree: the parent whose next step ends it ("" a root's: the close)
	next   int    // the index of the first row past the natural slice
}

func (t *tracker) widening(s Slice, win Window) *widening {
	w := &widening{s: s, win: win}
	if win.Extend == ExtendSubtree && len(s.Actors) > 0 {
		a, _ := t.as(s.Actors[0])
		w.parent = a.Parent
	}
	for w.next < len(t.rows) && t.rows[w.next].pos <= s.To {
		w.next++
	}
	return w
}

// settle is the widening's window once it is known: at once for none, at
// the parent's next commit, past the N-th step's write, at the end of the
// read.
func (t *tracker) settle(w *widening) (Slice, bool) {
	s := w.s
	switch w.win.Extend {
	case "":
		return s, true
	case ExtendSubtree:
		if len(s.Actors) == 0 {
			return s, true
		}
		if w.parent != "" {
			for i := w.next; i < len(t.rows); i++ {
				if t.rows[i].commit == w.parent {
					s.To = t.rows[i-1].pos
					return t.subtree(s), true
				}
			}
		}
		if !t.ended {
			return Slice{}, false
		}
		return t.subtree(t.toEnd(s)), true
	case ExtendSteps:
		s.Actors = append([]string(nil), s.Actors...)
		n := 0
		for i := w.next; i < len(t.rows); i++ {
			r := t.rows[i]
			if !r.isStep {
				continue
			}
			n++
			if !slices.Contains(s.Actors, r.step) {
				s.Actors = append(s.Actors, r.step)
			}
			if n < w.win.Steps {
				continue
			}
			for j := i; j < len(t.rows); j++ {
				if t.rows[j].end {
					s.To = t.rows[j].pos
					return s, true
				}
			}
			break
		}
		if !t.ended {
			return Slice{}, false
		}
		return t.toEnd(s), true
	case ExtendClose:
		if !t.ended {
			return Slice{}, false
		}
		return t.toEnd(s), true
	}
	return s, true
}

func (t *tracker) toEnd(s Slice) Slice {
	if len(t.rows) > 0 {
		s.To = t.rows[len(t.rows)-1].pos
	}
	s.Partial = !t.closed
	return s
}

// subtree is s's actors: its first, and every descendant that stepped in
// its window.
func (t *tracker) subtree(s Slice) Slice {
	x := s.Actors[0]
	s.Actors = []string{x}
	for _, r := range t.rows {
		if r.isStep && r.pos >= s.From && r.pos <= s.To && r.step != x && t.as.under(r.step, x) && !slices.Contains(s.Actors, r.step) {
			s.Actors = append(s.Actors, r.step)
		}
	}
	return s
}
