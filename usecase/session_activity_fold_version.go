package usecase

import (
	"sort"

	"github.com/loaapp/arbor/domain"
)

// foldShape is the version of the walk's fold the last book was made at
// (session_activity_persist.go): the settled copy of each of the walk's
// activities in order, and every index a book reads by key as it stood.
// The next book is made from it with what changed since (settle), never
// from every activity again; a rebuild or a drop starts a new one.
type foldShape struct {
	list       actList
	idx        map[*activityB]int    // a walk activity's index in list
	lastOf     map[string]*activityB // an actor's newest walk activity
	turns      layers[turnKey, *bookTurn]
	turnOf     layers[turnKey, *activityB]
	orderAt    layers[turnKey, int]
	agentTurns layers[string, []turnKey]
	direct     layers[int64, RowActivity]
	served     layers[int64, servedLink]
	serves     layers[int64, LedgerServes]
	joins      layers[int64, string]
	// nOrder is how many of the walk's turns the indexes name; openInl the
	// inline actors' turns with no end, settled again at every book (their
	// outcome reads the current state)
	nOrder  int
	openInl map[turnKey]bool
}

func newFoldShape() foldShape {
	return foldShape{idx: map[*activityB]int{}, lastOf: map[string]*activityB{}, openInl: map[turnKey]bool{}}
}

// settle is the book at the fold's head for r: the settled copy of every
// activity, in order, and the links and turns of the book over them. The
// activities the walk touched or the overlay reads are settled again and the
// rest are the copies of the book before it, so the book is the version
// before it with what moved; nothing of the version before it is written.
// The book keeps what placing grades over its copies reads of the walk
// (judgeOf), so a placement needs the book alone.
func (w *walkFold) settle(r sessionRead, v *foldView, lrows []LedgerRow) *activityBook {
	m, sh := w.m, &w.shape
	ov := w.newOverlay(r)
	n0 := sh.list.base()
	for i := n0; i < len(m.book.all); i++ {
		ab := m.book.all[i]
		sh.idx[ab], sh.lastOf[ab.a.Actor] = i, ab
	}
	for agent, ab := range sh.lastOf {
		ov.last[agent] = ab
	}
	for _, ab := range ov.syn {
		if cur := ov.last[ab.a.Actor]; cur == nil || ab.firstPos >= cur.firstPos {
			ov.last[ab.a.Actor] = ab
		}
	}
	w.readState(r, &ov)
	// settled again: what the walk touched, what an overlay touched before
	// or touches now, each actor's last; and every new activity
	changes := map[int]*activityB{}
	done := map[*activityB]bool{}
	look := func(ab *activityB) {
		i, ok := sh.idx[ab]
		if done[ab] || !ok || i >= n0 {
			return
		}
		done[ab] = true
		if out := w.output(ov, ab); sh.list.baseAt(i) != out {
			changes[i] = out
		}
	}
	for _, set := range []map[*activityB]bool{w.t.dirty, w.overlaid} {
		for _, ab := range sortedActs(set) {
			look(ab)
		}
	}
	for _, ab := range ov.last {
		look(ab)
	}
	for ab := range ov.running {
		look(ab)
	}
	for ab := range ov.needKey {
		look(ab)
	}
	for ab := range ov.stKey {
		look(ab)
	}
	adds := make([]*activityB, 0, len(m.book.all)-n0)
	for _, ab := range m.book.all[n0:] {
		adds = append(adds, w.output(ov, ab))
	}
	idle := make([]*activityB, len(ov.syn))
	for i, ab := range ov.syn {
		idle[i] = w.output(ov, ab)
	}
	w.t.dirty = map[*activityB]bool{}
	// the indexes the changes move
	var news []indexed
	for i, c := range changes {
		news = append(news, indexed{i, c})
	}
	sort.Slice(news, func(a, b int) bool { return news[a].i < news[b].i })
	// a copy that leaves out a link or a claim its old one made takes the
	// links of every activity again (the walk's old pass: a claim the first
	// claimant gave up is another's)
	relink := false
	for _, nc := range news {
		relink = relink || w.retracts(r, nc.i, sh.list.baseAt(nc.i), nc.c)
	}
	for j, c := range adds {
		news = append(news, indexed{n0 + j, c})
	}
	sh.list = sh.list.withBase(changes, adds)
	p := w.pass(r, sh.turns, sh.served)
	if relink {
		w.relinks++
		p = w.pass(r, sh.turns, layers[int64, servedLink]{})
	}
	for _, nc := range news {
		for _, t := range nc.c.turns {
			k := turnKey{t.agent, t.Epoch}
			p.turns[k], p.turnOf[k] = t, nc.c
		}
	}
	w.inlineTurns(r, p, relink)
	dOrder, dAgents := map[turnKey]int{}, map[string][]turnKey{}
	for i := sh.nOrder; i < len(m.book.order); i++ {
		k := m.book.order[i]
		ks := m.agentTurns[k.agent]
		dOrder[k], dAgents[k.agent] = i, ks[:len(ks):len(ks)]
	}
	sh.nOrder = len(m.book.order)
	if relink {
		for i := 0; i < sh.list.base(); i++ {
			p.link(i, sh.list.baseAt(i))
		}
		sh.direct, sh.served = layers[int64, RowActivity]{}.with(p.direct), layers[int64, servedLink]{}.with(p.served)
	} else {
		for _, nc := range news {
			p.link(nc.i, nc.c)
		}
		sh.direct, sh.served = sh.direct.with(p.direct), sh.served.with(p.served)
	}
	sh.turns, sh.turnOf = sh.turns.with(p.turns), sh.turnOf.with(p.turnOf)
	sh.orderAt, sh.agentTurns = sh.orderAt.with(dOrder), sh.agentTurns.with(dAgents)
	sh.serves, sh.joins = sh.serves.with(w.t.serves), sh.joins.with(w.t.joins)
	w.t.turns, w.t.serves, w.t.joins = map[turnKey]bool{}, map[int64]LedgerServes{}, map[int64]string{}

	// the idle actors' activities are this book's alone: their links and
	// the claims they make are laid over the version, never kept
	top := w.pass(r, sh.turns, sh.served)
	for i, ab := range idle {
		top.link(1<<30+i, ab)
	}
	pv := &bookVersion{list: sh.list.withIdle(idle), turns: sh.turns.over(top.turns), turnOf: sh.turnOf.over(top.turnOf),
		orderAt: sh.orderAt, agentTurns: sh.agentTurns, direct: sh.direct.over(top.direct), served: sh.served.over(top.served),
		serves: sh.serves, joins: sh.joins}
	f := r.c.ReadFilter(r.get.Agents)
	b := &activityBook{pv: pv, actors: r.activityActors(), order: m.book.order[:len(m.book.order):len(m.book.order)], reaches: f.Reaches}
	b.rows, b.fold = lrows, v
	v.index(b)
	b.judge, b.graded = w.judgeOf(r), &gradedCache{}
	return b
}

type indexed struct {
	i int
	c *activityB
}

// sortedActs is the activities of set in the order they begin.
func sortedActs(set map[*activityB]bool) []*activityB {
	out := make([]*activityB, 0, len(set))
	for ab := range set {
		out = append(out, ab)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].firstPos < out[j].firstPos })
	return out
}

// versionPass is what a book adds to the version before it: the turns, the
// activities that hold them and the links, with the claims on an inline
// actor's turns an activity makes.
type versionPass struct {
	w      *walkFold
	r      sessionRead
	base   layers[turnKey, *bookTurn]
	kept   layers[int64, servedLink] // the served links of the version it adds to
	claims map[turnKey]bool          // the turns an activity's acts serve, claimed or not yet
	turns  map[turnKey]*bookTurn
	turnOf map[turnKey]*activityB
	direct map[int64]RowActivity
	served map[int64]servedLink
}

func (w *walkFold) pass(r sessionRead, base layers[turnKey, *bookTurn], kept layers[int64, servedLink]) *versionPass {
	return &versionPass{w: w, r: r, base: base, kept: kept, claims: map[turnKey]bool{}, turns: map[turnKey]*bookTurn{}, turnOf: map[turnKey]*activityB{},
		direct: map[int64]RowActivity{}, served: map[int64]servedLink{}}
}

func (p *versionPass) turn(k turnKey) *bookTurn {
	if t, ok := p.turns[k]; ok {
		return t
	}
	t, _ := p.base.get(k)
	return t
}

// inlineTurns puts an inline actor's turns the walk touched, began or left
// open in p, each a copy of the walk's own with its outcome (an inline
// actor's turn is no activity's, so its activity is the one an act that
// serves it names, linked by the pass of that act's book).
func (w *walkFold) inlineTurns(r sessionRead, p *versionPass, fresh bool) {
	m, sh := w.m, &w.shape
	look := func(k turnKey) {
		wt := m.book.turns[k]
		if wt == nil || m.turnOf[k] != nil {
			return
		}
		c := *wt
		c.steps = c.steps[:len(c.steps):len(c.steps)]
		if prev, _ := sh.turns.get(k); prev != nil && !fresh {
			c.activity = prev.activity
		}
		if c.Outcome == "" {
			c.Outcome = OutcomeDone
			if c.EndedAt == nil && domain.Receiving(r.byID[c.agent], r.now) && r.byID[c.agent].Epoch == c.Epoch {
				c.Outcome = OutcomeRunning
			}
		}
		p.turns[k] = &c
		if c.EndedAt == nil {
			sh.openInl[k] = true
		} else {
			delete(sh.openInl, k)
		}
	}
	for k := range w.t.turns {
		look(k)
	}
	for i := sh.nOrder; i < len(m.book.order); i++ {
		look(m.book.order[i])
	}
	for k := range sh.openInl {
		look(k)
	}
	if fresh {
		for _, k := range m.book.order {
			look(k)
		}
	}
}

// link adds the links of the activity ab, the at-th in the list, to p: the
// act that tells each of its steps (and its quiet runs'), and the acts that
// serve an inline actor's steps, kept for the first claimant as the
// reference's pass over every activity in order does: a step another
// activity's act tells itself is that act's. An inline actor's turn that
// begins in the range an act serves is the act's activity's (the first
// act's), copied for it.
func (p *versionPass) link(at int, ab *activityB) {
	m := p.w.m
	for j, a := range ab.acts {
		for _, s := range ab.steps {
			if ab.settled[s] == a {
				p.direct[s] = RowActivity{ID: ab.a.ID, Key: a.Key}
			}
		}
		s := a.Served
		if s == nil || s.Steps == 0 {
			continue
		}
		for _, k := range m.agentTurns[s.Actor] {
			bt := p.turn(k)
			if bt == nil {
				continue
			}
			for _, st := range bt.steps {
				if st >= s.FromStep && st <= s.ToStep {
					l := servedLink{at, j, RowActivity{ID: ab.a.ID, Key: a.Key}}
					if cur, ok := p.servedOf(st); !ok || l.before(cur) {
						p.served[st] = l
					}
				}
			}
		}
		for _, k := range m.agentTurns[s.Actor] {
			if bt := p.turn(k); bt != nil && (bt.activity == "" || bt.activity == ab.a.ID) && bt.FirstStep >= s.FromStep && bt.FirstStep <= s.ToStep {
				p.claims[k] = true
				if bt.activity == "" {
					c := *bt
					c.activity = ab.a.ID
					p.turns[k] = &c
				}
			}
		}
	}
	for _, q := range ab.a.Quiet {
		for _, s := range ab.steps {
			if s >= q.Steps.From && s <= q.Steps.To && ab.settled[s] == nil {
				p.direct[s] = RowActivity{ID: ab.a.ID}
			}
		}
	}
}

// servedOf is the served link of a step, from the pass or the version it
// adds to.
func (p *versionPass) servedOf(step int64) (servedLink, bool) {
	if l, ok := p.served[step]; ok {
		return l, true
	}
	return p.kept.get(step)
}

// retracts says the new copy c of the activity at i leaves out a link, a
// served link or a claim on an inline actor's turn that its old copy o
// made (nothing a book keeps is taken back: the version it adds to would
// hold it).
func (w *walkFold) retracts(r sessionRead, i int, o, c *activityB) bool {
	po, pc := w.pass(r, w.shape.turns, w.shape.served), w.pass(r, w.shape.turns, w.shape.served)
	po.link(i, o)
	pc.link(i, c)
	for s := range po.direct {
		if _, ok := pc.direct[s]; !ok {
			return true
		}
	}
	for s := range po.served {
		if _, ok := pc.served[s]; !ok {
			return true
		}
	}
	for k := range po.claims {
		if !pc.claims[k] {
			return true
		}
	}
	return false
}
