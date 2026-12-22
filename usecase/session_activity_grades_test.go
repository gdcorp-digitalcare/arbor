package usecase

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Grades as an overlay (docs/2026-11-13-design-activity-assembler.md §7, step 6) held
// to the reference: the grades placed over a fold's book (graded) are the
// reference's walk with them, at every cut of every graded input under
// every state, as the grades move at one head, and through a forward read
// that follows them; the judged acts' keys hold; a warm read places
// nothing again and is never the reference's.

// builtGradeCases is the judged capture's refund (an activity of two turns,
// a call held across them) twice more, so the one actor has four
// activities, with a grade for each case of the overlay:
//
//   - the capture's two, on a closed activity (its first) and on the next;
//   - g-open-mid, a window ending at the first step of the third activity's
//     first turn: at the cut after it the activity is open, and the act is
//     inserted before the acts of its later steps;
//   - g-two-a (the whole third activity, a threshold met) and g-two-b (its
//     second turn, no threshold, no verdict): two grades on one activity,
//     the first appended after its last act;
//   - g-nostep, a window holding no step of its actor (a wake's message
//     row alone): appended to its actor's activity begun before it, the
//     act's position its window's end;
//   - two grades with no id over the fourth activity's first turn (no
//     value): keys grade:<eval>@<version>:<from>-<to> and its .1;
//   - g-fail, the fourth activity's second turn, a threshold not met;
//   - g-whole, the whole session (no actor), on the session's last.
func builtGradeCases(t testing.TB) *ledgerInput {
	in := *capturedNamed(t, "judged")
	tail := func(e domain.LedgerEntry) bool { return e.Pos == 3 || e.Pos >= 6 }
	n := 0
	for _, e := range in.rows {
		if tail(e) {
			n++
		}
	}
	out := repeatedLedger(in, tail, len(in.rows)+2*n)
	out.name, out.view, out.actors = "built-grades-cases", nil, nil
	agent := out.agents[0].ID
	steps := map[int64][]int64{}
	for _, e := range out.rows {
		if e.Entry == domain.EntryStep && e.Step != nil {
			steps[e.Step.Epoch] = append(steps[e.Step.Epoch], e.Pos)
		}
	}
	first := func(epoch int64) int64 { return steps[epoch][0] }
	last := func(epoch int64) int64 { return steps[epoch][len(steps[epoch])-1] }
	var wake int64
	for _, e := range out.rows {
		if wake == 0 && e.Entry == "message" && e.Kind == "wake" && e.Pos > first(4) {
			wake = e.Pos
		}
	}
	at := out.rows[len(out.rows)-1].At
	v := func(x float64) *float64 { return &x }
	one := []string{agent}
	out.grades = append(append([]LedgerGrade(nil), out.grades...),
		LedgerGrade{Eval: "open-mid", Version: 1, Actors: one, FromPos: first(4), ToPos: first(4), Value: v(0.9), Threshold: v(0.7), ID: "g-open-mid", At: at.Add(1 * time.Minute)},
		LedgerGrade{Eval: "two", Version: 1, Actors: one, FromPos: first(4), ToPos: last(5), Value: v(0.8), Threshold: v(0.7), ID: "g-two-a", At: at.Add(2 * time.Minute)},
		LedgerGrade{Eval: "two", Version: 2, Actors: one, FromPos: first(5), ToPos: last(5), Value: v(0.3), ID: "g-two-b", At: at.Add(3 * time.Minute)},
		LedgerGrade{Eval: "nostep", Version: 1, Actors: one, FromPos: wake, ToPos: wake, Value: v(1), ID: "g-nostep", At: at.Add(4 * time.Minute)},
		LedgerGrade{Eval: "noid", Version: 1, Actors: one, FromPos: first(6), ToPos: last(6)},
		LedgerGrade{Eval: "noid", Version: 1, Actors: one, FromPos: first(6), ToPos: last(6)},
		LedgerGrade{Eval: "fail", Version: 1, Actors: one, FromPos: first(7), ToPos: last(7), Value: v(0.2), Threshold: v(0.7), ID: "g-fail", At: at.Add(5 * time.Minute)},
		LedgerGrade{Eval: "whole", Version: 1, FromPos: 1, ToPos: out.rows[len(out.rows)-1].Pos, Value: v(0.5), Threshold: v(0.5), ID: "g-whole", At: at.Add(6 * time.Minute)})
	return &out
}

// gradedInputs is every input with grades: the capture with them, and the
// built ledgers with them.
func gradedInputs(t testing.TB) []*ledgerInput {
	var out []*ledgerInput
	for _, in := range walkInputs(t) {
		if len(in.grades) > 0 {
			out = append(out, in)
		}
	}
	return out
}

// judgedAct is the judged act of grade key k in as, with its activity's
// index and its own (nil: none).
func judgedAct(as []Activity, k string) (*Act, int, int) {
	for i, a := range as {
		for j := range a.Acts {
			if a.Acts[j].Kind == ActJudged && a.Acts[j].Key == k {
				return &a.Acts[j], i, j
			}
		}
	}
	return nil, -1, -1
}

// The built ledger makes each case it is built for, as the reference reads
// it (and the overlay, held to the reference below, so too).
func TestTheBuiltGradeLedgerMakesWhatItIsBuiltFor(t *testing.T) {
	in := builtGradeCases(t)
	r := in.opsRead(in.agents, in.stuck, in.now)
	as := shownActivities(r.walkOver(in.rows, in.grades, nil, nil).book)
	require.Len(t, as, 4, "four activities of the one actor")
	mid, i, j := judgedAct(as, "grade:g-open-mid")
	require.NotNil(t, mid)
	require.Less(t, j, len(as[i].Acts)-1, "inserted before later acts")
	require.True(t, *mid.Passed)
	_, a, ja := judgedAct(as, "grade:g-two-a")
	two, b, _ := judgedAct(as, "grade:g-two-b")
	require.Equal(t, a, b, "two grades on one activity")
	require.Equal(t, i, a, "the open-mid's activity too")
	require.Nil(t, two.Passed, "no threshold, no verdict")
	require.Nil(t, two.Threshold)
	nostep, k, jn := judgedAct(as, "grade:g-nostep")
	require.NotNil(t, nostep)
	require.Zero(t, nostep.SessionStep, "no step of its actor in its window")
	require.Equal(t, nostep.Grade.ToPos, nostep.Pos, "its position its window's end")
	require.Equal(t, len(as[k].Acts)-1, jn, "appended")
	require.Less(t, ja, jn)
	var noid []string
	for _, act := range as[3].Acts {
		if act.Kind == ActJudged && act.Eval == "noid" {
			noid = append(noid, act.Key)
			require.Nil(t, act.Score)
		}
	}
	require.Len(t, noid, 2)
	require.True(t, strings.HasPrefix(noid[0], "grade:noid@1:"), noid[0])
	require.Equal(t, noid[0]+".1", noid[1])
	fail, _, _ := judgedAct(as, "grade:g-fail")
	require.False(t, *fail.Passed)
	whole, w, _ := judgedAct(as, "grade:g-whole")
	require.True(t, whole.Window.Whole)
	require.Equal(t, 3, w, "the session's last")
	closed, c, _ := judgedAct(as, "grade:"+in.grades[0].ID)
	require.NotNil(t, closed)
	require.NotNil(t, as[c].EndedAt, "the capture's first grade judges a closed activity")
	// at the cut after the open-mid's window, its activity is open
	cut := in.rows[:sort.Search(len(in.rows), func(x int) bool { return in.rows[x].Pos >= mid.Grade.ToPos })+1]
	for !cut[len(cut)-1].ForkPoint {
		cut = in.rows[:len(cut)+1]
	}
	early := shownActivities(r.walkOver(cut, gradesTo(in.grades, cut[len(cut)-1].Pos), nil, nil).book)
	m, ei, _ := judgedAct(early, "grade:g-open-mid")
	require.NotNil(t, m)
	require.Nil(t, early[ei].EndedAt, "open at the cut")
}

// The overlay is the reference's walk with the grades at every cut (every
// row) of every graded input under every state of the grid and the lagging
// read, each book placed over once and never the reference's.
func TestWalkTheGradesOverlayAtEveryCut(t *testing.T) {
	var cuts, placed atomic.Int64
	for _, in := range gradedInputs(t) {
		for _, st := range walkGrid() {
			t.Run(in.name+"/"+st.name, func(t *testing.T) {
				t.Parallel()
				s := everyCut(t, in, st)
				cuts.Add(int64(len(in.rows)))
				placed.Add(int64(s.judged))
				inside := len(in.rows) - len(writeEnds(in.rows))
				require.Equal(t, inside, s.refs, "the reference's at the cuts inside a write alone (open_write)")
				graded := 0
				for _, e := range writeEnds(in.rows) {
					if len(gradesTo(in.grades, in.rows[e].Pos)) > 0 {
						graded++
					}
				}
				require.Equal(t, graded, s.judged, "the grades placed over every book at a write's end with a grade")
			})
		}
	}
	t.Cleanup(func() { t.Logf("%d cuts, the grades placed over %d books", cuts.Load(), placed.Load()) })
}

// gradeSets is the grades a page may hold at one head as they move with no
// row (none, one, two, the first replaced on its key, the first removed,
// none again), from grades (the window's): the grades axis.
func gradeSets(grades []LedgerGrade) [][]LedgerGrade {
	if len(grades) == 0 {
		return nil
	}
	g1 := grades[0]
	re := g1
	v := 0.05
	re.Value, re.At = &v, g1.At.Add(time.Hour)
	sets := [][]LedgerGrade{nil, {g1}}
	if len(grades) > 1 {
		g2 := grades[1]
		sets = append(sets, []LedgerGrade{g1, g2}, []LedgerGrade{re, g2}, []LedgerGrade{g2})
	} else {
		sets = append(sets, []LedgerGrade{re})
	}
	sets = append(sets, grades, nil)
	return sets
}

// hasJudged says the activity holds a judged act.
func hasJudged(a Activity) bool {
	for _, act := range a.Acts {
		if act.Kind == ActJudged {
			return true
		}
	}
	return false
}

// The grades axis: at every write's end of every graded input under every
// state, one book, its grades moved between reads with no row (none, one,
// two, one replaced, one removed, every grade, none): each read is the
// reference's walk with those grades, an activity no grade judges is the
// book's own copy, and from one read to the next only the activities
// holding a judged act in either changed.
func TestWalkTheGradesAxis(t *testing.T) {
	var reads atomic.Int64
	for _, in := range gradedInputs(t) {
		for _, st := range walkGrid() {
			t.Run(in.name+"/"+st.name, func(t *testing.T) {
				t.Parallel()
				fold := testFold()
				for _, e := range writeEnds(in.rows) {
					rows := in.rows[:e+1]
					r := in.readAt(st, rows)
					v, lrows, _ := fold.advance(r, rows)
					b, _ := fold.walk.book(r, rows, v, lrows)
					require.NotNil(t, b)
					var falls walkFalls
					var prev []Activity
					for k, set := range gradeSets(gradesTo(in.grades, rows[e].Pos)) {
						g := r.graded(rows, b, set, &falls)
						if d := bookDiff(r.walkOver(rows, set, nil, nil).book, g); len(d) > 0 {
							t.Fatalf("%s, state %s, at pos %d, set %d (%d grades):\n  %s", in.name, st.name, rows[e].Pos, k, len(set), strings.Join(d, "\n  "))
						}
						got := shownActivities(g)
						for i, ab := range g.activities().Each() {
							if ab != b.activities().At(i) {
								require.True(t, hasJudged(ab.public()), "%s at %d: %s copied with no judged act", in.name, rows[e].Pos, ab.a.ID)
							}
						}
						if prev != nil {
							require.Len(t, got, len(prev))
							for i := range got {
								if jsonOfAny(got[i]) != jsonOfAny(prev[i]) {
									require.True(t, hasJudged(got[i]) || hasJudged(prev[i]), "%s at %d, set %d: %s changed with no judged act", in.name, rows[e].Pos, k, got[i].ID)
								}
							}
						}
						prev = got
						reads.Add(1)
					}
					require.Zero(t, falls.grades.Load(), "never the reference's")
				}
			})
		}
	}
	t.Cleanup(func() { t.Logf("%d reads as the grades moved, each the reference's", reads.Load()) })
}

// gradeVariants is the grades a read at a prefix may hold beside the
// window's (c.grades): none, the first removed, the first replaced, one
// arrived (a whole-session grade to the cut), each once.
func gradeVariants(c prefixCase) [][]LedgerGrade {
	at := c.rows[len(c.rows)-1].At
	v := 0.6
	arrived := LedgerGrade{Eval: "arrived", Version: 1, FromPos: 1, ToPos: c.cut, Value: &v, ID: fmt.Sprintf("g-arrived-%d", c.cut), At: at.Add(time.Hour)}
	out := [][]LedgerGrade{c.grades, nil, append(append([]LedgerGrade(nil), c.grades...), arrived)}
	if len(c.grades) > 0 {
		re := c.grades[0]
		w := 0.01
		re.Value, re.At = &w, re.At.Add(2*time.Hour)
		out = append(out, c.grades[1:], append([]LedgerGrade{re}, c.grades[1:]...))
	}
	seen := map[string]bool{}
	var uniq [][]LedgerGrade
	for _, g := range out {
		if k, _ := gradesKey(g); !seen[k] {
			seen[k] = true
			uniq = append(uniq, g)
		}
	}
	return uniq
}

// The forward read with the grades moving between reads: from every (prefix,
// state, grades) of a graded input to the next prefix under the same state
// (from the window's grades to any, and from any to the window's), and at
// one prefix from any grades to any other, a forward read of either view
// from the earlier read's newer, applied to the earlier whole read as the
// console's handoff tells the page, is the whole read at the later one (the
// state print's property, the grades as a third axis; view/activity told
// what moved as SessionViews.Activity tells it: gradedMoveDiff).
func TestWalkAForwardReadFollowsTheGrades(t *testing.T) {
	var total atomic.Int64
	for _, in := range gradedInputs(t) {
		for s, cs := range prefixCases(in) {
			t.Run(fmt.Sprintf("%s/%d", in.name, s), func(t *testing.T) {
				t.Parallel()
				moves := 0
				fold := testFold()
				var before []*stateCase
				for _, c := range cs {
					var now []*stateCase
					for _, g := range gradeVariants(c) {
						x := c
						x.grades = g
						sc, _ := makeStateCase(t, x, fold)
						now = append(now, sc)
					}
					var pairs [][2]*stateCase
					for i, to := range now {
						for j, from := range before {
							if i == 0 || j == 0 { // the window's grades (the variants' first) on one side
								pairs = append(pairs, [2]*stateCase{from, to})
							}
						}
						for _, from := range now {
							if from != to {
								pairs = append(pairs, [2]*stateCase{from, to})
							}
						}
					}
					for _, m := range pairs {
						if d := gradedMoveDiff(t, m[0], m[1]); len(d) > 0 {
							t.Fatalf("from %s (%d grades)\n  to %s (%d grades):\n  %s", m[0].prefixCase, len(m[0].grades), m[1].prefixCase, len(m[1].grades), strings.Join(d, "\n  "))
						}
					}
					moves += len(pairs)
					before = now
				}
				total.Add(int64(moves))
			})
		}
	}
	t.Cleanup(func() { t.Logf("%d moves with the grades moving, no exception", total.Load()) })
}

// A judged act's key holds: at every write's end of every graded input under
// every state, the overlay's keys are unique within each activity, a judged
// act's is its grade's (grade:<id>, or its eval, version and window), and an
// act's key at a prefix is there at every longer one.
func TestWalkAJudgedActsKeyHoldsAsTheLedgerGrows(t *testing.T) {
	for _, in := range gradedInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			for _, cs := range prefixCases(in) {
				fold := testFold()
				seen := map[string]bool{}
				for _, c := range cs {
					v, lrows, _ := fold.advance(c.r, c.rows)
					as := shownActivities(c.r.assembledOverGraded(c.rows, c.grades, v, lrows).book)
					now := map[string]bool{}
					for _, a := range as {
						in := map[string]bool{}
						for _, act := range a.Acts {
							require.False(t, in[act.Key], "%s: %s twice in %s", c, act.Key, a.ID)
							in[act.Key], now[act.Key] = true, true
							if act.Kind == ActJudged {
								want := "grade:" + act.Grade.ID
								if act.Grade.ID == "" {
									want = fmt.Sprintf("grade:%s@%d:%d-%d", act.Eval, act.Version, act.Grade.FromPos, act.Grade.ToPos)
								}
								require.True(t, act.Key == want || strings.HasPrefix(act.Key, want+"."), "%s: judged key %s, its grade's %s", c, act.Key, want)
							}
						}
					}
					for k := range seen {
						require.True(t, now[k], "%s: %s gone at a longer prefix", c, k)
					}
					seen = now
				}
			}
		})
	}
}

// A warm read of a graded session places nothing again: the second read at
// one head and one set of grades is the book the first placed, with no
// settle and no reference walk; new grades at the same head place them
// again, over the same book.
func TestAWarmReadOfAGradedSessionPlacesNothingAgain(t *testing.T) {
	in := builtGradeCases(t)
	x := &booksSession{s: in.s, agents: in.agents, rows: in.rows}
	node := &booksNode{sessions: map[string]*booksSession{in.s.ID: x}, grades: in.grades}
	books := NewActivityBooks(0)
	u := node.views(books)
	first := readActivity(t, u, in.s)
	require.Equal(t, foldServed, first.Served)
	e := books.get(in.s.ID, in.s.CreatedAt)
	walk := &e.fold.walk
	s0 := walk.stats()
	placed := e.book.graded.book // a placement afresh stores a book of its own here
	require.NotNil(t, placed)
	again := readActivity(t, u, in.s)
	assert.Equal(t, jsonOfAny(first.Activities), jsonOfAny(again.Activities))
	assert.Equal(t, s0, walk.stats(), "no settle, no placement, no book")
	assert.Same(t, placed, e.book.graded.book, "the placed book in hand")
	node.mu.Lock()
	node.grades = in.grades[:2]
	node.mu.Unlock()
	fewer := readActivity(t, u, in.s)
	assert.NotSame(t, placed, e.book.graded.book, "new grades: placed again")
	assert.NotNil(t, e.book.graded.book)
	assert.Equal(t, s0.served, walk.stats().served, "over the same book")
	assert.NotEqual(t, jsonOfAny(first.Activities), jsonOfAny(fewer.Activities))
	assert.Equal(t, domain.NodeBookReference{}, books.Reflect().Reference, "never the reference's")
	r := in.opsRead(in.agents, Stuck{}, time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)) // the views' clock
	require.Empty(t, activityDiff(shownActivities(r.walkOver(in.rows, in.grades[:2], nil, nil).book), fewer.Activities))
}

func readActivity(t *testing.T, u SessionViews, s domain.Session) SessionActivityView {
	t.Helper()
	v, err := u.Activity(t.Context(), booksOps(s), ActivityViewQuery{Limit: MaxActivityViewLimit})
	require.NoError(t, err)
	return v
}

// gradedMoveDiff is moveDiff with view/activity's forward read told what
// moved as SessionViews.Activity tells it (movedFor: a grade removed or
// replaced since the page's print resends every activity); moveDiff's own
// read tells the overlay and the grades' halves alone, which the state
// print's property, whose grades only grow, needs no more than.
func gradedMoveDiff(t testing.TB, from, to *stateCase) []string {
	var out []string
	var shown []*activityB
	for _, ab := range to.book.activities().Each() {
		if to.book.reaches(ab.a.Actor) {
			shown = append(shown, ab)
		}
	}
	fwd := activityForward(SessionActivityView{}, to.rows, to.book, shown, from.cut, MaxActivityViewLimit, to.r.seenTo(to.rows), to.state,
		to.book.overlaidActivities(to.r, movedFor(from.state, to.state, to.grades), from.cut))
	if fwd.Newer == nil || fwd.Newer.State != to.state {
		out = append(out, "activity: newer.state is not the read's")
	}
	if got := jsonOf(t, applyForward(from.activity, fwd.Activities)); got != to.activityJSON {
		var want, have []Activity
		_ = json.Unmarshal([]byte(to.activityJSON), &want)
		_ = json.Unmarshal([]byte(got), &have)
		d := activityDiff(want, have)
		if len(d) == 0 {
			d = []string{"(the JSON differs)"}
		}
		out = append(out, "activity:\n    "+strings.Join(d, "\n    "))
	}
	lf := to.ledgerFrom(t, from.cut, from.state)
	if lf.Newer == nil || lf.Newer.State != to.state {
		out = append(out, "ledger: newer.state is not the read's")
	}
	if got := jsonOf(t, applyLedger(from.ledger, lf, to.ledger.Turns)); got != to.ledgerJSON {
		out = append(out, "ledger: the applied page is not the whole read")
	}
	return out
}

// The two notions of "the grades changed": the graded cache's key
// (gradesKey: SHA-256 of the grades' JSON in the order given, since judge
// places them in order) is at least as fine as the state print's grades
// half (gradesPrint: the grades sorted, their page fields dropped, cut to
// 32 bits), so whenever the print's half moves the key moves, and a cached
// book is never served for grades a forward read was told moved. Over the
// grades axis (none, one, two, the first replaced, the first removed, all,
// none) with the orders it does not hold beside it (two reversed, all
// reversed) and a page's step fields set, for every pair of sets: the
// print's half differs ⇒ the key differs. The pairs whose key differs and
// whose print's half does not are the same grades in another order or with
// a page's fields alone; each costs a placement again (the cache misses)
// and nothing else: every placement is the reference's with its own order.
func TestTheGradedCacheKeyIsAtLeastAsFineAsTheStatePrint(t *testing.T) {
	in := builtGradeCases(t)
	all := in.grades
	require.GreaterOrEqual(t, len(all), 3)
	sets := gradeSets(all)
	rev := slices.Clone(all)
	slices.Reverse(rev)
	paged := slices.Clone(all)
	paged[0].FromStep, paged[0].ToStep = 3, 4 // a page's, never the grade's
	sets = append(sets, []LedgerGrade{all[1], all[0]}, rev, paged)
	same := func(a, b []LedgerGrade) bool { // the same grades, in any order, page fields aside
		key := func(gs []LedgerGrade) []string {
			var out []string
			for _, g := range gs {
				g.FromStep, g.ToStep = 0, 0
				out = append(out, jsonOfAny(g))
			}
			slices.Sort(out)
			return out
		}
		return slices.Equal(key(a), key(b))
	}
	var finer [][2]int
	for i, a := range sets {
		for j, b := range sets {
			ka, oka := gradesKey(a)
			kb, okb := gradesKey(b)
			require.True(t, oka && okb)
			pa, pb := gradesPrint(a), gradesPrint(b)
			if pa != pb {
				require.NotEqual(t, ka, kb, "sets %d and %d: the print's half moved and the key did not", i, j)
			}
			if ka != kb && pa == pb {
				require.True(t, same(a, b), "sets %d and %d: the key moved with the print's half still: only order or a page's fields may", i, j)
				finer = append(finer, [2]int{i, j})
			}
		}
	}
	require.NotEmpty(t, finer, "the orders and the page's fields move the key alone")
	// each such move is a placement again, the reference's with its order
	ends := writeEnds(in.rows)
	rows := in.rows[:ends[len(ends)-1]+1]
	r := in.opsRead(in.agents, in.stuck, in.now)
	fold := testFold()
	v, lrows, _ := fold.advance(r, rows)
	b, _ := fold.walk.book(r, rows, v, lrows)
	require.NotNil(t, b)
	differs := 0
	for _, p := range finer {
		x, y := sets[p[0]], sets[p[1]]
		gx, _ := b.withGrades(x)
		gy, placed := b.withGrades(y)
		require.NotNil(t, gx)
		require.NotNil(t, gy)
		assert.True(t, placed, "a key moved: placed again")
		for _, s := range []struct {
			g   *activityBook
			set []LedgerGrade
		}{{gx, x}, {gy, y}} {
			if d := bookDiff(r.walkOver(rows, s.set, nil, nil).book, s.g); len(d) > 0 {
				t.Fatalf("not the reference's with its order:\n  %s", strings.Join(d, "\n  "))
			}
		}
		if jsonOfAny(shownActivities(gx)) != jsonOfAny(shownActivities(gy)) {
			differs++
		}
	}
	t.Logf("%d pairs of %d sets: %d move the key and not the print's half (order, a page's fields); %d of those place differently (judge's order, the reference's too)",
		len(sets)*len(sets), len(sets), len(finer), differs)
}
