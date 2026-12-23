package usecase

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"testing"

	"github.com/loaapp/arbor/domain"
)

// The Ledger's rows on the long ledger (docs/2026-11-13-design-activity-assembler.md
// §6, step 3): the reference's pass over every row, and view/ledger read
// forward after one new write at the head (the head moving: the book made
// again), at 10,000 and 100,000 rows.
func BenchmarkTheLedgerRows(b *testing.B) {
	for _, n := range []int{10_000, 100_000} {
		in := longLedger(b, n)
		r := in.opsRead(in.agents, in.stuck, in.now)
		steps := numberSteps(in.rows, countSteps(in.rows))
		b.Run(fmt.Sprintf("rows=%d/reference", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				r.ledgerRows(in.rows, steps)
			}
		})
		b.Run(fmt.Sprintf("rows=%d/fold-one-write", n), func(b *testing.B) {
			h := newFoldHead(in, b.N+1)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				h.next()
			}
		})
		b.Run(fmt.Sprintf("rows=%d/ledger-head-moving", n), func(b *testing.B) {
			grown := repeatedLedger(in, func(e domain.LedgerEntry) bool { return e.Pos > in.rows[len(in.rows)-5].Pos-1 }, len(in.rows)+5*(b.N+1))
			x := &booksSession{s: in.s, agents: in.agents, rows: in.rows}
			node := &booksNode{sessions: map[string]*booksSession{in.s.ID: x}}
			books := NewActivityBooks(0)
			books.Floor = BookFloor{}
			u := node.views(books)
			u.LedgerCap = 1 << 30 // the kept book is measured here, not the cold read's cap (S3b)
			ctx := context.Background()
			c := booksOps(in.s)
			if _, err := u.Ledger(ctx, c, LedgerViewQuery{}); err != nil {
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
				if _, err := u.Ledger(ctx, c, LedgerViewQuery{After: &after}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// foldHead is a fold kept at the head of a long ledger that a write at a
// time grows past: next folds the next write into it and serves what a
// forward read from the head before it serves of the rows (the rows past
// the head and the earlier ones they change, each as served).
type foldHead struct {
	r     sessionRead
	fold  *ledgerFold
	rows  []domain.LedgerEntry // every write to come
	at    int                  // the rows folded
	books int                  // the book's rows
}

func newFoldHead(in ledgerInput, writes int) *foldHead {
	grown := repeatedLedger(in, func(e domain.LedgerEntry) bool { return e.Pos > in.rows[len(in.rows)-5].Pos-1 }, len(in.rows)+5*(writes+1))
	h := &foldHead{r: in.opsRead(in.agents, in.stuck, in.now), fold: testFold(), rows: grown.rows, at: len(in.rows)}
	_, lrows, _ := h.fold.advance(h.r, h.rows[:h.at])
	h.books = len(lrows)
	return h
}

func (h *foldHead) next() int {
	seen := h.rows[h.at : h.at+5]
	h.at += 5
	v, lrows, _ := h.fold.advance(h.r, h.rows[:h.at])
	book := &activityBook{rows: lrows, fold: v}
	v.index(book)
	served := 0
	for _, i := range slices.Concat(book.resent(seen, h.books), []int{}) {
		_ = linkable(book.servedRow(i))
		served++
	}
	for i := h.books; i < len(lrows); i++ {
		_ = linkable(book.servedRow(i))
		served++
	}
	h.books = len(lrows)
	return served
}

// The bound on the rows' part of a read at a moving head (§6, for step 3):
// folding one new write into the kept fold of a long ledger and serving a
// forward read's rows from it allocates for the write, not the session: at
// 10,000 rows within 1.5 times what it does at 1,000, and under a figure
// that one pass of the reference over the 1,000 rows breaks. The activities
// still assemble again at a moved head in this step, so a whole read is not
// yet bounded; this holds the fold alone. The bytes are a run's median (a
// slice or a map of the fold's doubling now and then is the session's
// length once, not a write's), and under the race detector only the count.
func TestTheFoldOfANewWriteAllocatesForTheWrite(t *testing.T) {
	const maxAllocs, maxBytes = 1_000, 64 << 10 // measured: see the log
	const runs = 40
	figures := map[int][2]float64{}
	for _, n := range []int{1_000, 10_000} {
		in := longLedger(t, n)
		h := newFoldHead(in, 2*runs+2)
		if h.next() == 0 {
			t.Fatal("a write serves no row")
		}
		allocs := testing.AllocsPerRun(runs, func() { h.next() })
		var each []uint64
		for i := 0; i < runs; i++ {
			var a, b runtime.MemStats
			runtime.ReadMemStats(&a)
			h.next()
			runtime.ReadMemStats(&b)
			each = append(each, b.TotalAlloc-a.TotalAlloc)
		}
		slices.Sort(each)
		bytes := each[len(each)/2]
		figures[n] = [2]float64{allocs, float64(bytes)}
		t.Logf("rows=%d: %.0f allocs, %d bytes (median) a write", len(in.rows), allocs, bytes)
		if allocs > maxAllocs {
			t.Errorf("rows=%d: %.0f allocs a write: past %d", n, allocs, maxAllocs)
		}
		if !raceEnabled && bytes > maxBytes {
			t.Errorf("rows=%d: %d bytes a write: past %d", n, bytes, maxBytes)
		}
		if n == 1_000 {
			r := in.opsRead(in.agents, in.stuck, in.now)
			pass := testing.AllocsPerRun(1, func() { r.ledgerRows(in.rows, numberSteps(in.rows, countSteps(in.rows))) })
			t.Logf("rows=%d: the reference's pass, %.0f allocs", n, pass)
			if pass <= maxAllocs {
				t.Errorf("the reference's pass at 1,000 rows allocates %.0f, inside the bound %d: the bound proves nothing", pass, maxAllocs)
			}
		}
	}
	if a, b := figures[1_000][0], figures[10_000][0]; b > 1.5*a {
		t.Errorf("allocs a write: %.0f at 10,000 rows, past 1.5 times the %.0f at 1,000", b, a)
	}
	if a, b := figures[1_000][1], figures[10_000][1]; !raceEnabled && b > 1.5*a {
		t.Errorf("bytes a write: %.0f at 10,000 rows, past 1.5 times the %.0f at 1,000", b, a)
	}
}

// The ledger rows a kept book's next assembly folds: only those past its
// fold's head, the whole ledger only for the first book; and what it
// serves is what a node with no books serves.
func TestAKeptBookFoldsOnlyTheNewRows(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	ended := func() { // the head's write ended, as a commit's does
		x := node.sessions[s.ID]
		x.rows[len(x.rows)-1].ForkPoint = true
	}
	ended()
	books := NewActivityBooks(0)
	u := node.views(books)
	u.LedgerCap = 1 << 30 // the kept book is measured here, not the cold read's cap (S3b)
	ctx := context.Background()
	if _, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{}); err != nil {
		t.Fatal(err)
	}
	all := len(node.sessions[s.ID].rows)
	if got := books.folded.Load(); got != int64(all) {
		t.Fatalf("the first book folded %d rows, want the ledger's %d", got, all)
	}
	for i := 0; i < 3; i++ {
		node.grow(s.ID) // one write of three rows: a message, its consumption, a step
		ended()
		before := books.folded.Load()
		after := int64(0)
		got, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{After: &after})
		if err != nil {
			t.Fatal(err)
		}
		if d := books.folded.Load() - before; d != 3 {
			t.Fatalf("a book at a head three rows on folded %d rows", d)
		}
		want, err := node.views(nil).Ledger(ctx, booksOps(s), LedgerViewQuery{After: &after})
		if err != nil {
			t.Fatal(err)
		}
		// each says its own path (S25), the one thing the two differ in by
		// design; the content is compared without it
		if got.Served != (ViewServed{By: ServedByFold}) || want.Served != (ViewServed{By: ServedByReference}) {
			t.Fatalf("served: the books %+v, no books %+v", got.Served, want.Served)
		}
		got.Served, want.Served = ViewServed{}, ViewServed{}
		if g, w := jsonOf(t, got), jsonOf(t, want); g != w {
			t.Fatalf("the folded book serves:\n%s\nno books serve:\n%s", g, w)
		}
	}
}
