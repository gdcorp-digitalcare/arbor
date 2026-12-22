package usecase

import (
	"iter"
	"maps"
	"slices"
	"sort"
)

// The book as a version of the fold (docs/2026-11-13-design-activity-assembler.md §9,
// step 5): what a book of the walk's fold holds is immutable and shared
// with the books before and after it, so a book at a moved head is made of
// what moved. The activities are a list in chunks of which a head copies
// the ones it changed (actList), and each index a book reads by key is a
// stack of maps of which a head adds one and merges the small ones
// (layers); nothing a published version holds is written again. The
// reference's book holds the same things as plain slices and maps.

// listChunk is how many activities a chunk of an actList holds.
const listChunk = 128

// idleAct is an idle actor's activity in a book's list, at index i of the
// whole list (the book's own: the next book's idle activities are its).
type idleAct struct {
	i  int
	ab *activityB
}

// actList is a book's activities in the order they begin: the fold's, in
// chunks that a version shares with the version before it, the idle
// actors' among them (extra, each at its index); or the reference's, a
// plain slice (flat).
type actList struct {
	flat   []*activityB
	chunks [][]*activityB
	n      int // the activities of chunks
	extra  []idleAct
}

func listOf(flat []*activityB) actList { return actList{flat: flat} }

func (l actList) base() int {
	if l.flat != nil {
		return len(l.flat)
	}
	return l.n
}

func (l actList) baseAt(i int) *activityB {
	if l.flat != nil {
		return l.flat[i]
	}
	return l.chunks[i/listChunk][i%listChunk]
}

// Len is how many activities the list holds.
func (l actList) Len() int { return l.base() + len(l.extra) }

// At is the activity at index i.
func (l actList) At(i int) *activityB {
	k := sort.Search(len(l.extra), func(j int) bool { return l.extra[j].i >= i })
	if k < len(l.extra) && l.extra[k].i == i {
		return l.extra[k].ab
	}
	return l.baseAt(i - k)
}

// Each is the activities in order with their indexes.
func (l actList) Each() iter.Seq2[int, *activityB] {
	return func(yield func(int, *activityB) bool) {
		for i, n := 0, l.Len(); i < n; i++ {
			if !yield(i, l.At(i)) {
				return
			}
		}
	}
}

// Slice is the activities as a new slice.
func (l actList) Slice() []*activityB {
	out := make([]*activityB, 0, l.Len())
	for _, ab := range l.Each() {
		out = append(out, ab)
	}
	return out
}

// withBase is the list of its own chunks with the activities at set's
// indexes (of chunks) replaced and add after them: a chunk it changes is
// copied, every other is shared. The idle activities are not kept.
func (l actList) withBase(set map[int]*activityB, add []*activityB) actList {
	chunks := slices.Clone(l.chunks)
	copied := map[int]bool{}
	own := func(c int) []*activityB {
		if !copied[c] {
			chunks[c] = slices.Clone(chunks[c])
			copied[c] = true
		}
		return chunks[c]
	}
	for i, ab := range set {
		own(i / listChunk)[i%listChunk] = ab
	}
	n := l.n
	for _, ab := range add {
		c := n / listChunk
		if c == len(chunks) {
			chunks = append(chunks, make([]*activityB, 0, listChunk))
			copied[c] = true
		}
		chunks[c] = append(own(c), ab)
		n++
	}
	return actList{chunks: chunks, n: n}
}

// withIdle is the list with the idle actors' activities (in the order
// finish begins them) among its own, each after those that begin at or
// before it, as withIdle puts them.
func (l actList) withIdle(syn []*activityB) actList {
	if len(syn) == 0 {
		return l
	}
	var ex []idleAct
	for _, ab := range syn {
		j := sort.Search(l.base(), func(i int) bool { return l.baseAt(i).firstPos > ab.firstPos })
		for _, e := range ex {
			if e.ab.firstPos <= ab.firstPos {
				j++
			}
		}
		for k := range ex {
			if ex[k].i >= j {
				ex[k].i++
			}
		}
		k := sort.Search(len(ex), func(k int) bool { return ex[k].i >= j })
		ex = slices.Insert(ex, k, idleAct{j, ab})
	}
	l.extra = ex
	return l
}

// replaced is the list with the activities at set's indexes (of the whole
// list) swapped, everything else shared.
func (l actList) replaced(set map[int]*activityB) actList {
	if l.flat != nil {
		flat := slices.Clone(l.flat)
		for i, ab := range set {
			flat[i] = ab
		}
		return actList{flat: flat}
	}
	base := map[int]*activityB{}
	out := l
	for i, ab := range set {
		k := sort.Search(len(l.extra), func(j int) bool { return l.extra[j].i >= i })
		if k < len(l.extra) && l.extra[k].i == i {
			if &out.extra[0] == &l.extra[0] {
				out.extra = slices.Clone(l.extra)
			}
			out.extra[k].ab = ab
			continue
		}
		base[i-k] = ab
	}
	if len(base) > 0 {
		b := l.withBase(base, nil)
		out.chunks = b.chunks
	}
	return out
}

// layers is an index a book reads by key: maps, the newest first looked at,
// that are never written once a version holds them. A version adds its own
// changes as a map (with) and merges the newest into the one below while it
// is at least half its size, so a key is found in a few maps and a change
// is copied about log n times in all.
type layers[K comparable, V any] struct{ ls []map[K]V }

// plainLayers is a map as the one layer of an index (the reference's).
func plainLayers[K comparable, V any](m map[K]V) layers[K, V] {
	return layers[K, V]{ls: []map[K]V{m}}
}

func (l layers[K, V]) get(k K) (V, bool) {
	for i := len(l.ls) - 1; i >= 0; i-- {
		if v, ok := l.ls[i][k]; ok {
			return v, true
		}
	}
	var zero V
	return zero, false
}

// with is l and d, kept: d is the change of a version that others read.
func (l layers[K, V]) with(d map[K]V) layers[K, V] {
	if len(d) == 0 {
		return l
	}
	ls := append(l.ls[:len(l.ls):len(l.ls)], d)
	for len(ls) >= 2 && 2*len(ls[len(ls)-1]) >= len(ls[len(ls)-2]) {
		a, b := ls[len(ls)-2], ls[len(ls)-1]
		m := make(map[K]V, len(a)+len(b))
		maps.Copy(m, a)
		maps.Copy(m, b)
		ls = append(ls[:len(ls)-2:len(ls)-2], m)
	}
	return layers[K, V]{ls: ls}
}

// over is l and d for one book alone: d is not merged and l's own layers
// are not changed.
func (l layers[K, V]) over(d map[K]V) layers[K, V] {
	if len(d) == 0 {
		return l
	}
	return layers[K, V]{ls: append(l.ls[:len(l.ls):len(l.ls)], d)}
}

// each is every key once with its newest value.
func (l layers[K, V]) each(f func(K, V)) {
	if len(l.ls) == 1 {
		for k, v := range l.ls[0] {
			f(k, v)
		}
		return
	}
	seen := map[K]bool{}
	for i := len(l.ls) - 1; i >= 0; i-- {
		for k, v := range l.ls[i] {
			if !seen[k] {
				seen[k] = true
				f(k, v)
			}
		}
	}
}

// servedLink is a link an act of an activity makes to a step it serves
// (an inline actor's): at is the claimant's index in the list and act the act's in it, the first
// claimant's being the one kept.
type servedLink struct {
	at, act int
	ra      RowActivity
}

// before says l is claimed by an activity or an act no later than o's.
func (l servedLink) before(o servedLink) bool {
	return l.at < o.at || l.at == o.at && l.act <= o.act
}

// bookVersion is what a book of the walk's fold holds, as the version of
// the fold it was made at.
type bookVersion struct {
	list       actList
	turns      layers[turnKey, *bookTurn]
	turnOf     layers[turnKey, *activityB]
	orderAt    layers[turnKey, int]
	agentTurns layers[string, []turnKey]
	// direct is each step's link to the act that tells it (and a quiet
	// run's, to its activity), served the links an act makes to an inline
	// actor's steps, used for a step with no direct link
	direct layers[int64, RowActivity]
	served layers[int64, servedLink]
	serves layers[int64, LedgerServes]
	joins  layers[int64, string]
}

// activities is the book's activities in order.
func (b *activityBook) activities() actList {
	if b.pv != nil {
		return b.pv.list
	}
	return listOf(b.all)
}

// turn is the turn of an actor at an epoch (nil: none).
func (b *activityBook) turn(k turnKey) *bookTurn {
	if b.pv != nil {
		t, _ := b.pv.turns.get(k)
		return t
	}
	return b.turns[k]
}

// turnAct is the activity a turn is one of (nil: an inline actor's).
func (b *activityBook) turnAct(k turnKey) *activityB {
	if b.pv != nil {
		ab, _ := b.pv.turnOf.get(k)
		return ab
	}
	return b.turnOf[k]
}

// turnIndex is the index of a turn among the turns in the order they began.
func (b *activityBook) turnIndex(k turnKey) (int, bool) {
	if b.pv != nil {
		return b.pv.orderAt.get(k)
	}
	i, ok := b.orderAt[k]
	return i, ok
}

// agentKeys is an actor's turns that have a step, in the order they began.
func (b *activityBook) agentKeys(agent string) []turnKey {
	if b.pv != nil {
		ks, _ := b.pv.agentTurns.get(agent)
		return ks
	}
	return b.agentTurns[agent]
}

// eachAgent is every actor with its turns that have a step.
func (b *activityBook) eachAgent(f func(agent string, ks []turnKey)) {
	if b.pv != nil {
		b.pv.agentTurns.each(f)
		return
	}
	for a, ks := range b.agentTurns {
		f(a, ks)
	}
}

// agentCount is how many actors have a turn with a step (an upper bound).
func (b *activityBook) agentCount() int {
	if b.pv != nil {
		n := 0
		for _, m := range b.pv.agentTurns.ls {
			n += len(m)
		}
		return n
	}
	return len(b.agentTurns)
}

// linkOf is the act, or the activity, that tells a session step.
func (b *activityBook) linkOf(step int64) (RowActivity, bool) {
	if b.pv != nil {
		if l, ok := b.pv.direct.get(step); ok {
			return l, true
		}
		s, ok := b.pv.served.get(step)
		return s.ra, ok
	}
	l, ok := b.link[step]
	return l, ok
}

// servesOf is the hold a serving actor's turn's first step served.
func (b *activityBook) servesOf(step int64) (LedgerServes, bool) {
	if b.pv != nil {
		return b.pv.serves.get(step)
	}
	s, ok := b.serves[step]
	return s, ok
}

// joinOf is the join a child's report, by its message's seq, answered.
func (b *activityBook) joinOf(seq int64) (string, bool) {
	if b.pv != nil {
		return b.pv.joins.get(seq)
	}
	c, ok := b.joinAnswers[seq]
	return c, ok
}
