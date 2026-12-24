//go:build integration

package usecase

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The grades' overlay's bound (step 6): placing grades over a fold's book
// costs the judged activities' settle and the grades' windows, not the
// session; and view/activity of a graded session end to end, before (the
// reference's walk per read) and after.

// gradedLong is the judged capture's refund repeated to about n rows (one
// activity a copy), and per of grades over the last k activities before
// its last few copies: each grade a turn's window of its actor.
type gradedLong struct {
	in     ledgerInput
	epochs [][]int64 // each epoch's step positions, in order
}

func newGradedLong(t testing.TB, n int) gradedLong {
	in := *capturedNamed(t, "judged")
	grown := repeatedLedger(in, func(e domain.LedgerEntry) bool { return e.Pos == 3 || e.Pos >= 6 }, n)
	grown.grades = nil
	at := map[int64]int{}
	var epochs [][]int64
	for _, e := range grown.rows {
		if e.Entry == domain.EntryStep && e.Step != nil {
			i, ok := at[e.Step.Epoch]
			if !ok {
				i = len(epochs)
				at[e.Step.Epoch] = i
				epochs = append(epochs, nil)
			}
			epochs[i] = append(epochs[i], e.Pos)
		}
	}
	return gradedLong{in: grown, epochs: epochs}
}

// grades is g grades over the turns ending before pos, newest first: each
// one turn's steps of the actor.
func (l gradedLong) grades(g int, before int64) []LedgerGrade {
	var out []LedgerGrade
	actor := l.in.agents[0].ID
	v, th := 0.8, 0.7
	for i := len(l.epochs) - 1; i >= 0 && len(out) < g; i-- {
		steps := l.epochs[i]
		if steps[len(steps)-1] >= before {
			continue
		}
		out = append(out, LedgerGrade{Eval: "e", Version: 1, Actors: []string{actor}, FromPos: steps[0], ToPos: steps[len(steps)-1],
			Value: &v, Threshold: &th, ID: fmt.Sprintf("g-%d", steps[0]), At: l.in.now})
	}
	return out
}

// overlayCost is the median, over runs heads each a copy past the last, of
// what placing grades over the fold's book at that head allocates: the
// placement alone (bookJudge.place, from the book alone) and the whole
// (withGrades: the digest, the placement, the swapped list).
type overlayCost struct{ judgeMallocs, judgeBytes, wholeMallocs, wholeBytes uint64 }

func measureOverlay(t testing.TB, l gradedLong, at, g, runs int) overlayCost {
	r := l.in.opsRead(l.in.agents, l.in.stuck, l.in.now)
	fold := testFold()
	ends := writeEnds(l.in.rows)
	i := 0
	for i < len(ends) && ends[i] < at {
		i++
	}
	grades := l.grades(g, l.in.rows[ends[i]].Pos)
	if len(grades) < g {
		t.Fatalf("%d grades asked, %d turns", g, len(grades))
	}
	var jm, jb, wm, wb []uint64
	for k := 0; k < runs+1; k++ {
		rows := l.in.rows[:ends[i+k*4]+1] // the head moving: four writes a run
		v, lrows, _ := fold.advance(r, rows)
		b, _ := fold.walk.book(r, rows, v, lrows)
		if b == nil {
			t.Fatal("the fold did not serve the head")
		}
		var a, c runtime.MemStats
		runtime.ReadMemStats(&a)
		judged, ok := b.judge.placeOver(b.activities(), b.turn, b.agentKeys, grades)
		runtime.ReadMemStats(&c)
		if !ok || len(judged) == 0 {
			t.Fatal("nothing placed")
		}
		b.graded = &gradedCache{} // cold
		var d, e runtime.MemStats
		runtime.ReadMemStats(&d)
		if g, _ := b.withGrades(grades); g == nil {
			t.Fatal("not placed")
		}
		runtime.ReadMemStats(&e)
		if k == 0 {
			continue // warm the runtime
		}
		jm, jb = append(jm, c.Mallocs-a.Mallocs), append(jb, c.TotalAlloc-a.TotalAlloc)
		wm, wb = append(wm, e.Mallocs-d.Mallocs), append(wb, e.TotalAlloc-d.TotalAlloc)
	}
	med := func(xs []uint64) uint64 { slices.Sort(xs); return xs[len(xs)/2] }
	return overlayCost{med(jm), med(jb), med(wm), med(wb)}
}

// The bound: with the head moving, placing ten grades over the fold's book
// at 10,000 rows allocates within 1.5 times what it does at 1,000, in count
// and bytes for the placement and in count for the whole (whose swapped
// list is the book's activities' pointers, as the read's own list of them
// is), under a stated ceiling; and the figure a thousand grades give.
func TestTheGradesOverlayAllocatesForTheJudgedActivities(t *testing.T) {
	small, large := newGradedLong(t, 1_000+400), newGradedLong(t, 10_000+400)
	s := measureOverlay(t, small, 1_000, 10, 9)
	l := measureOverlay(t, large, 10_000, 10, 9)
	t.Logf("ten grades, the placement: %d allocations and %d bytes at 1,000 rows, %d and %d at 10,000", s.judgeMallocs, s.judgeBytes, l.judgeMallocs, l.judgeBytes)
	t.Logf("ten grades, the whole: %d allocations and %d bytes at 1,000 rows, %d and %d at 10,000", s.wholeMallocs, s.wholeBytes, l.wholeMallocs, l.wholeBytes)
	within := func(name string, a, b uint64) {
		if float64(b) > 1.5*float64(a) {
			t.Errorf("%s: %d at 10,000 rows, past 1.5 times %d at 1,000", name, b, a)
		}
	}
	within("the placement's allocations", s.judgeMallocs, l.judgeMallocs)
	within("the placement's bytes", s.judgeBytes, l.judgeBytes)
	within("the whole's allocations", s.wholeMallocs, l.wholeMallocs)
	if l.wholeMallocs > 3_000 || l.judgeBytes > 1<<20 {
		t.Errorf("ten grades at 10,000 rows: %d allocations, %d bytes placed, over 3,000 and 1 MB", l.wholeMallocs, l.judgeBytes)
	}
	many := newGradedLong(t, 20_000)
	m := measureOverlay(t, many, 18_000, 1_000, 3)
	t.Logf("a thousand grades at 18,000 rows: the placement %d allocations and %d bytes, the whole %d and %d", m.judgeMallocs, m.judgeBytes, m.wholeMallocs, m.wholeBytes)
}

// BenchmarkTheGradedActivityHeadMoving is view/activity of a graded session
// (ten grades over its first turns) end to end through the books, one
// write at the head and then a forward read, under the node's own budget:
// at 10,000 rows the fold's book with the grades placed over it (the
// reference's walk with them at every read before step 6), at 100,000 the
// guard's (a session too large for the walk's fold).
func BenchmarkTheGradedActivityHeadMoving(b *testing.B) {
	for _, n := range []int{10_000, 100_000} {
		in := longLedger(b, n)
		b.Run(fmt.Sprintf("rows=%d", n), func(b *testing.B) {
			grown := repeatedLedger(in, oneTurnsTurnTail(in), len(in.rows)+5*(b.N+1))
			x := &booksSession{s: in.s, agents: in.agents, rows: in.rows}
			var grades []LedgerGrade
			v, th := 0.8, 0.7
			for _, e := range in.rows {
				if e.Entry == domain.EntryStep && e.Step != nil && len(grades) < 10 {
					grades = append(grades, LedgerGrade{Eval: "e", Version: 1, Actors: []string{e.Step.AgentID}, FromPos: e.Pos, ToPos: e.Pos,
						Value: &v, Threshold: &th, ID: fmt.Sprintf("g-%d", e.Pos), At: time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)})
				}
			}
			node := &booksNode{sessions: map[string]*booksSession{in.s.ID: x}, grades: grades}
			books := NewActivityBooks(DefaultBooksBudget)
			books.Floor = BookFloor{}
			u := node.views(books)
			u.LedgerCap = 1 << 30 // the kept book is measured here, not the cold read's cap (S3b)
			ctx := context.Background()
			c := booksOps(in.s)
			if _, err := u.Activity(ctx, c, ActivityViewQuery{}); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				node.mu.Lock()
				after := x.rows[len(x.rows)-1].Pos
				x.rows = grown.rows[:len(in.rows)+5*(i+1)]
				node.mu.Unlock()
				b.StartTimer()
				if _, err := u.Activity(ctx, c, ActivityViewQuery{After: &after}); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			f := books.Reflect()
			b.ReportMetric(float64(f.Reference.Grades)/float64(b.N+1), "reference/read")
			if f.Reference.Oversized > 0 {
				b.ReportMetric(float64(f.Reference.Oversized)/float64(b.N+1), "guarded/read")
			}
		})
	}
}
