//go:build measure

package usecase

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/loaapp/arbor/domain"
)

type estimateShape struct {
	name string
	mk   func(n int) ledgerInput
}

func estimateShapes(t testing.TB) []estimateShape {
	return []estimateShape{
		{"long ledger", func(n int) ledgerInput { return longLedger(t, n) }},
		{"small turns (k=1)", func(n int) ledgerInput { return shapedLedger(n, 1, 0) }},
		{"tool-heavy (k=3)", func(n int) ledgerInput { return shapedLedger(n, 3, 0) }},
		{"tiny steps (k=12)", func(n int) ledgerInput { return shapedLedger(n, 12, 0) }},
		{"large payloads (k=1 pad=20000)", func(n int) ledgerInput { return shapedLedger(n/20, 1, 20_000) }},
		{"large payloads (k=3 pad=50000)", func(n int) ledgerInput { return shapedLedger(n/20, 3, 50_000) }},
		{"k=2 pad=0", func(n int) ledgerInput { return shapedLedger(n, 2, 0) }},
		{"k=5 pad=0", func(n int) ledgerInput { return shapedLedger(n, 5, 0) }},
		{"k=1 pad=500", func(n int) ledgerInput { return shapedLedger(n, 1, 500) }},
		{"k=2 pad=2000", func(n int) ledgerInput { return shapedLedger(n/2, 2, 2000) }},
		{"k=6 pad=5000", func(n int) ledgerInput { return shapedLedger(n/5, 6, 5000) }},
		{"k=4 pad=200", func(n int) ledgerInput { return shapedLedger(n, 4, 200) }},
	}
}

// TestMeasureFit prints, for each shape and size, the drivers and the
// deterministic sizes of the walk's fold book and the guard's, as columns
// for the fit of the estimate's constants.
func TestMeasureFit(t *testing.T) {
	for _, sh := range estimateShapes(t) {
		for _, n := range []int{4_000, 12_000} {
			in := sh.mk(n)
			in.rows = detach(in.rows)
			r := in.opsRead(in.agents, in.stuck, in.now)
			e := keptBook(r, in.rows)
			raw, steps := bookShape(in.rows)
			c, ok := e.fold.walk.counts(int64(len(in.agents)), int64(len(in.rows)), steps, raw)
			if !ok {
				t.Fatal("no walk")
			}
			z := newSizer()
			z.add(e)
			g := keptReferenceBook(r, in.rows)
			gc := referenceCounts(g.book, int64(len(in.agents)), int64(len(in.rows)), steps, raw)
			zg := newSizer()
			zg.add(g)
			t.Logf("FIT fold %q rows %d steps %d raw %d acts %d activities %d turns %d strs %d size %d", sh.name, c.rows, c.steps, c.raw, c.acts, c.activities, int64(0), c.strs, z.Bytes())
			t.Logf("FIT guard %q rows %d steps %d raw %d acts %d activities %d turns %d strs %d size %d", sh.name, gc.rows, gc.steps, gc.raw, gc.acts, gc.activities, int64(0), gc.strs, zg.Bytes())
			runtime.KeepAlive(e)
			runtime.KeepAlive(g)
		}
	}
	_ = fmt.Sprint
	_ = domain.LedgerEntry{}
}

// detach is rows as a store hands them out: each its own bytes (nothing
// shared with the fixture's other rows).
func detach(rows []domain.LedgerEntry) []domain.LedgerEntry {
	raw, err := json.Marshal(rows)
	if err != nil {
		panic(err)
	}
	var out []domain.LedgerEntry
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(err)
	}
	return out
}

// TestMeasureFixedAndActors: the part of a book that is not the rows': the
// captured fixtures' (few rows, so the fixed part dominates) and the long ledger
// with many actors in its session.
func TestMeasureFixedAndActors(t *testing.T) {
	for _, in := range capturedInputs(t) {
		in.rows = detach(in.rows)
		r := in.opsRead(in.agents, in.stuck, in.now)
		e := keptBook(r, in.rows)
		g := keptReferenceBook(r, in.rows)
		raw, steps := bookShape(in.rows)
		c, _ := e.fold.walk.counts(int64(len(in.agents)), int64(len(in.rows)), steps, raw)
		gc := referenceCounts(g.book, int64(len(in.agents)), int64(len(in.rows)), steps, raw)
		t.Logf("FIXED %-24s rows %3d actors %2d: fold size %7d counted %7d; guard size %7d counted %7d", in.name, len(in.rows), len(in.agents),
			newSizer().add(e).Bytes(), c.folded(), newSizer().add(g).Bytes(), gc.guarded())
	}
	base := longLedger(t, 2000)
	for _, actors := range []int{2, 50, 400} {
		in := base
		in.agents = append([]domain.Agent(nil), base.agents...)
		for i := len(in.agents); i < actors; i++ {
			a := in.agents[0]
			a.ID = fmt.Sprintf("extra-%d", i)
			a.Path = "/" + a.ID
			in.agents = append(in.agents, a)
		}
		in.rows = detach(in.rows)
		r := in.opsRead(in.agents, in.stuck, in.now)
		e := keptBook(r, in.rows)
		g := keptReferenceBook(r, in.rows)
		t.Logf("ACTORS %d: fold size %d, guard size %d", len(in.agents), newSizer().add(e).Bytes(), newSizer().add(g).Bytes())
	}
}

// TestMeasureRatios: the estimate against the deterministic size (sizer) and
// the heap (a GC-based reading with the book live) for every shape, the
// captured fixtures and the long ledger with many actors.
func TestMeasureRatios(t *testing.T) {
	type sample struct {
		name string
		in   func() ledgerInput
	}
	var ss []sample
	for _, sh := range estimateShapes(t) {
		sh := sh
		for _, n := range []int{4_000, 12_000} {
			n := n
			ss = append(ss, sample{fmt.Sprintf("%s n=%d", sh.name, n), func() ledgerInput { return sh.mk(n) }})
		}
	}
	for _, in := range capturedInputs(t) {
		in := in
		ss = append(ss, sample{"captured " + in.name, func() ledgerInput { return in }})
	}
	for _, sm := range ss {
		base := int64(heapInUse())
		in := sm.in()
		in.rows = detach(in.rows)
		r := in.opsRead(in.agents, in.stuck, in.now)
		e := keptBook(r, in.rows)
		heap := int64(heapInUse()) - base
		raw, steps := bookShape(in.rows)
		c, _ := e.fold.walk.counts(int64(len(in.agents)), int64(len(in.rows)), steps, raw)
		size := newSizer().add(e).Bytes()
		base = int64(heapInUse())
		in2 := in
		in2.rows = detach(in.rows)
		g := keptReferenceBook(r, in2.rows)
		gheap := int64(heapInUse()) - base
		gc := referenceCounts(g.book, int64(len(in.agents)), int64(len(in.rows)), steps, raw)
		gsize := newSizer().add(g).Bytes()
		t.Logf("RATIO %-44s rows %6d fold: est %9d sizer %9d (%.2f) heap %9d (%.2f) | guard: est %9d sizer %9d (%.2f) heap %9d (%.2f)", sm.name, len(in.rows),
			c.folded(), size, float64(c.folded())/float64(size), heap, float64(c.folded())/float64(heap),
			gc.guarded(), gsize, float64(gc.guarded())/float64(gsize), gheap, float64(gc.guarded())/float64(gheap))
		runtime.KeepAlive(e)
		runtime.KeepAlive(g)
	}
}

// TestMeasureEdges: how many rows of each shape fit the node's 256 MB budget,
// by the old estimate (12 KB + 3,000 bytes a row + twice the rows' bytes; the
// guard's 4 KB + 1,600 a row + twice), by the counted estimate, and by what
// the books keep (the sizer), from a session of 12,000 rows (the estimates and
// the sizer are linear in the rows past a few hundred).
func TestMeasureEdges(t *testing.T) {
	const budget = float64(DefaultBooksBudget)
	for _, sh := range estimateShapes(t) {
		in := sh.mk(12_000)
		in.rows = detach(in.rows)
		r := in.opsRead(in.agents, in.stuck, in.now)
		e := keptBook(r, in.rows)
		g := keptReferenceBook(r, in.rows)
		raw, steps := bookShape(in.rows)
		n := float64(len(in.rows))
		c, _ := e.fold.walk.counts(int64(len(in.agents)), int64(len(in.rows)), steps, raw)
		gc := referenceCounts(g.book, int64(len(in.agents)), int64(len(in.rows)), steps, raw)
		oldF := float64(12<<10) + n*3000 + 2*float64(raw)
		oldG := float64(4<<10) + n*1600 + 2*float64(raw)
		edge := func(total float64) int { return int(budget / (total / n)) }
		t.Logf("EDGE %-34s fold: old %7d new %7d kept %7d | guard: old %7d new %7d kept %7d (rows/estimates at 12,000 rows: %d)", sh.name,
			edge(oldF), edge(float64(c.folded())), edge(float64(newSizer().add(e).Bytes())),
			edge(oldG), edge(float64(gc.guarded())), edge(float64(newSizer().add(g).Bytes())), len(in.rows))
		runtime.KeepAlive(e)
		runtime.KeepAlive(g)
	}
}

// TestMeasureRatiosBySize: the estimate over what the books keep (the
// sizer) for each shape of estimateSamples at several sizes, to choose the
// size the default run holds them at. OB_ROWS=300,1000,2000,6000.
func TestMeasureRatiosBySize(t *testing.T) {
	for _, n := range measureSizes() {
		for _, s := range estimateSamples(t, n) {
			fold, guard, _, _, _, _ := estimateRatios(s)
			t.Logf("BYSIZE n=%-6d rows=%-6d %-34s fold %.3f guard %.3f", n, len(s.in.rows), s.name, fold, guard)
		}
	}
}

// measureSizes are the sizes OB_ROWS names (comma separated).
func measureSizes() []int {
	var out []int
	for _, f := range strings.Split(os.Getenv("OB_ROWS"), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		out = []int{1_000}
	}
	return out
}
