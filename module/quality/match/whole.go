package match

import (
	"math"
	"slices"
	"sort"

	"github.com/loaapp/arbor/domain"
)

// Match is every slice the matcher finds in a whole ledger: the session's
// entries in position order (a live read or an archive file's), its
// actors, and whether the session has closed (the close is no row of the
// ledger: the session's status says it). It reads the ledger as a whole,
// looking ahead where it needs to, and agrees with Stream fed the same
// entries one at a time and then ended (TestTheStreamAgreesWithTheWholeMatch):
// the slices in the order of Slice's From, To and actors.
//
// The ledger's writes are told by their last rows (domain.LedgerEntry
// ForkPoint, which every store marks): a write that has not ended (no
// marked row yet) holds nothing that matches.
func (m Matcher) Match(as Actors, entries []domain.LedgerEntry, closed bool) []Slice {
	w := readWhole(as, entries, closed)
	nat := unique(w.eval(m.When))
	if m.Once && len(nat) > 0 {
		nat = nat[:1]
	}
	out := make([]Slice, 0, len(nat))
	for _, s := range nat {
		out = append(out, w.widen(s, m.extendOf()))
	}
	return out
}

// whole is a ledger read whole: its rows, its writes, its steps and turns.
type whole struct {
	as     Actors
	closed bool
	rows   []domain.LedgerEntry
	writes []wwrite
	steps  []wstep
	turns  []wturn
	// arrivals by seq: the messages the ledger holds
	arrivals map[int64]domain.LedgerEntry
}

// wwrite is one write: rows[i0..i1], its fork (the end of the write before
// it), whether it ended, and its step (-1 none).
type wwrite struct {
	i0, i1   int
	from, to int64
	fork     int64
	ended    bool
	step     int
}

// wstep is a step of an ended write, and the turn it is in.
type wstep struct {
	write int
	agent string
	st    *domain.TurnStep
	f     facts
	turn  int
}

// wturn is an actor's turn: its steps, its extent, its fork, whether its
// final step's write ended.
type wturn struct {
	agent    string
	steps    []int
	from, to int64
	fork     int64
	done     bool
}

func readWhole(as Actors, entries []domain.LedgerEntry, closed bool) *whole {
	w := &whole{as: as, closed: closed, arrivals: map[int64]domain.LedgerEntry{}}
	w.rows = append([]domain.LedgerEntry(nil), entries...)
	sort.SliceStable(w.rows, func(i, j int) bool { return w.rows[i].Pos < w.rows[j].Pos })
	var fork int64
	for i := 0; i < len(w.rows); {
		j := i
		for j < len(w.rows)-1 && !w.rows[j].ForkPoint {
			j++
		}
		wr := wwrite{i0: i, i1: j, from: w.rows[i].Pos, to: w.rows[j].Pos, fork: fork, ended: w.rows[j].ForkPoint, step: -1}
		if wr.ended {
			fork = wr.to
		}
		w.writes = append(w.writes, wr)
		i = j + 1
	}
	for _, e := range w.rows {
		if e.Entry == "message" {
			w.arrivals[e.Seq] = e
		}
	}
	// the steps of the ended writes, and the turns they make: an actor's
	// steps up to and including a final one
	open := map[string]int{}
	for wi := range w.writes {
		wr := &w.writes[wi]
		if !wr.ended {
			continue
		}
		for i := wr.i0; i <= wr.i1; i++ {
			agent, ok := stepAgent(w.rows[i])
			if !ok {
				continue
			}
			wr.step = len(w.steps)
			ti, has := open[agent]
			if !has {
				ti = len(w.turns)
				w.turns = append(w.turns, wturn{agent: agent, from: wr.from, fork: wr.fork})
				open[agent] = ti
			}
			st := w.rows[i].Step
			w.steps = append(w.steps, wstep{write: wi, agent: agent, st: st, f: factsOf(st), turn: ti})
			w.turns[ti].steps = append(w.turns[ti].steps, wr.step)
			w.turns[ti].to = wr.to
			if st != nil && st.Final {
				w.turns[ti].done = true
				delete(open, agent)
			}
			break
		}
	}
	return w
}

// eval is the natural slices of a condition, in order.
func (w *whole) eval(c Condition) []Slice {
	var out []Slice
	switch {
	case c.ActorRan != nil:
		for _, t := range w.turns {
			if t.done && w.as.is(t.agent, c.ActorRan.Definition) {
				out = append(out, Slice{From: t.from, To: t.to, Fork: t.fork, Actors: []string{t.agent}})
			}
		}
	case c.MessageArrived != nil:
		for _, t := range w.turns {
			if !t.done || !w.as.isRoot(t.agent, c.MessageArrived.Root) {
				continue
			}
			woke := false
			for _, si := range t.steps {
				if st := w.steps[si].st; st != nil {
					for _, seq := range st.Processed {
						if a, ok := w.arrivals[seq]; ok && a.Kind == c.MessageArrived.Kind && a.ToAgent == t.agent {
							woke = true
						}
					}
				}
			}
			if woke {
				out = append(out, Slice{From: t.from, To: t.to, Fork: t.fork, Actors: []string{t.agent}})
			}
		}
	case c.ToolCalled != nil:
		for si, s := range w.steps {
			for _, call := range s.f.calls {
				if call[1] != c.ToolCalled.Name {
					continue
				}
				// the first step of the actor's from this one on that took
				// the call's result
				for _, s2 := range w.steps[si:] {
					if s2.agent == s.agent && slices.Contains(s2.f.results, call[0]) {
						out = append(out, Slice{From: w.writes[s.write].from, To: w.writes[s2.write].to, Fork: w.turns[s.turn].fork, Actors: []string{s.agent}})
						break
					}
				}
			}
		}
	case c.LabelSet != nil:
		for _, s := range w.steps {
			if v, ok := s.f.labels[c.LabelSet.Key]; ok && v == c.LabelSet.Value {
				wr := w.writes[s.write]
				out = append(out, Slice{From: wr.from, To: wr.to, Fork: w.turns[s.turn].fork, Actors: []string{s.agent}})
			}
		}
	case c.CapFired != nil:
		for _, wr := range w.writes {
			if !wr.ended {
				continue
			}
			fork := wr.fork
			if wr.step >= 0 {
				fork = w.turns[w.steps[wr.step].turn].fork
			}
			for i := wr.i0; i <= wr.i1; i++ {
				if isCap(w.rows[i]) {
					out = append(out, Slice{From: wr.from, To: wr.to, Fork: fork, Actors: []string{w.rows[i].FromAgent}})
				}
			}
		}
	case c.SessionClosed != nil:
		if w.closed && len(w.rows) > 0 {
			out = append(out, Slice{From: w.rows[0].Pos, To: w.rows[len(w.rows)-1].Pos})
		}
	case len(c.Or) > 0:
		for _, x := range c.Or {
			out = append(out, w.eval(x)...)
		}
	case len(c.And) > 0:
		first := w.eval(c.And[0])
		type operand struct {
			not    bool
			slices []Slice
		}
		var ops []operand
		for _, x := range c.And[1:] {
			if x.Not != nil {
				ops = append(ops, operand{not: true, slices: w.eval(*x.Not)})
			} else {
				ops = append(ops, operand{slices: w.eval(x)})
			}
		}
		for _, s := range first {
			keep := true
			for _, op := range ops {
				hit := false
				for _, b := range op.slices {
					hit = hit || overlaps(s, b)
				}
				keep = keep && hit != op.not
			}
			if keep {
				out = append(out, s)
			}
		}
	}
	return unique(out)
}

// unique is the slices in order, each once.
func unique(ss []Slice) []Slice {
	sortSlices(ss)
	out := ss[:0:0]
	for _, s := range ss {
		if len(out) == 0 || !same(out[len(out)-1], s) {
			out = append(out, s)
		}
	}
	return out
}

// widen is a natural slice's window as the matcher's says.
func (w *whole) widen(s Slice, win Window) Slice {
	if len(w.rows) == 0 {
		return s
	}
	head := w.rows[len(w.rows)-1].Pos
	toEnd := func(s Slice) Slice {
		s.To, s.Partial = head, !w.closed
		return s
	}
	after := sort.Search(len(w.rows), func(i int) bool { return w.rows[i].Pos > s.To })
	switch win.Extend {
	case ExtendClose:
		return toEnd(s)
	case ExtendSubtree:
		if len(s.Actors) == 0 {
			return s
		}
		x := s.Actors[0]
		a, _ := w.as(x)
		out := Slice{}
		found := false
		if a.Parent != "" {
			for i := after; i < len(w.rows); i++ {
				if commitOf(w.rows[i]) == a.Parent {
					out, found = s, true
					out.To = w.rows[i-1].Pos
					break
				}
			}
		}
		if !found {
			out = toEnd(s)
		}
		out.Actors = []string{x}
		for _, e := range w.rows {
			if e.Pos < out.From || e.Pos > out.To {
				continue
			}
			if id, ok := stepAgent(e); ok && id != x && w.as.under(id, x) && !slices.Contains(out.Actors, id) {
				out.Actors = append(out.Actors, id)
			}
		}
		return out
	case ExtendSteps:
		out := s
		out.Actors = append([]string(nil), s.Actors...)
		n := 0
		for i := after; i < len(w.rows); i++ {
			id, ok := stepAgent(w.rows[i])
			if !ok {
				continue
			}
			n++
			if !slices.Contains(out.Actors, id) {
				out.Actors = append(out.Actors, id)
			}
			if n < win.Steps {
				continue
			}
			for j := i; j < len(w.rows); j++ {
				if w.rows[j].ForkPoint {
					out.To = w.rows[j].Pos
					return out
				}
			}
			break
		}
		return toEnd(out)
	}
	return s
}

// none is the open end of a bound: nothing can still start there.
const none = math.MaxInt64
