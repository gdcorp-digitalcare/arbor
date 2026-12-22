package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The books' estimates of a session as the node holds it: what a book of the
// walk's fold over its rows is estimated at once counted (the entry's bytes
// after a read through books that keep it), what the guard's book is, and
// what the guard decides from before the walk (expected). The tests that put
// a budget at "just fits" or "one byte under" read them here.

// foldedBytes is the estimate of the session's book of the walk's fold.
func (b *booksNode) foldedBytes(id string) int64 {
	books := NewActivityBooks(1 << 40)
	books.Floor = BookFloor{}
	u := b.views(books)
	b.mu.Lock()
	s := b.sessions[id].s
	b.mu.Unlock()
	if _, err := u.Activity(context.Background(), booksOps(s), ActivityViewQuery{}); err != nil {
		panic(err)
	}
	e, _ := books.peek(id, s.CreatedAt)
	if e == nil {
		panic(fmt.Sprintf("no book kept for %s", id))
	}
	return e.bytes
}

// guardedBytes is the estimate of the session's book of the guard's: the
// reference's walk over the Ledger rows' fold, counted.
func (b *booksNode) guardedBytes(id string) int64 {
	b.mu.Lock()
	x := b.sessions[id]
	in := ledgerInput{s: x.s, agents: x.agents, rows: append(x.rows[:0:0], x.rows...), now: x.rows[len(x.rows)-1].At}
	b.mu.Unlock()
	r := in.opsRead(in.agents, in.stuck, in.now)
	g := keptReferenceBook(r, in.rows)
	raw, steps := bookShape(in.rows)
	return referenceCounts(g.book, int64(len(in.agents)), int64(len(in.rows)), steps, raw).guarded()
}

// expectedBytes is what the guard decides from before the walk: the rows'
// counts alone (and nothing hinted).
func (b *booksNode) expectedBytes(id string) int64 {
	rows := b.rowsOf(id)
	raw, steps := bookShape(rows)
	return expected(int64(len(b.sessions[id].agents)), int64(len(rows)), steps, raw, 0)
}

// foldedEstimate is the estimate of the walk's fold book e over in's rows.
func foldedEstimate(in ledgerInput, e *bookEntry) int64 {
	raw, steps := bookShape(in.rows)
	c, ok := e.fold.walk.counts(int64(len(in.agents)), int64(len(in.rows)), steps, raw)
	if !ok {
		panic("the book has no walk")
	}
	return c.folded()
}

// guardedEstimate is the estimate of the guard's book g over in's rows.
func guardedEstimate(in ledgerInput, g *bookEntry) int64 {
	raw, steps := bookShape(in.rows)
	return referenceCounts(g.book, int64(len(in.agents)), int64(len(in.rows)), steps, raw).guarded()
}

// guardedBooks is books for a session known to be dense (its note says
// what the walk's fold counted a row at) whose budget is the guard's book's
// estimate: the walk's fold would be over it, the guard's book just fits, and
// the guard decides from the note before it walks.
func (b *booksNode) guardedBooks(id string) *ActivityBooks {
	books := NewActivityBooks(b.guardedBytes(id))
	b.mu.Lock()
	created, rows := b.sessions[id].s.CreatedAt, int64(len(b.sessions[id].rows))
	b.mu.Unlock()
	books.setHint(id, created, b.foldedBytes(id)/rows, b.foldedBytes(id))
	return books
}

// ---- the estimate held to what a book keeps ------------------------------

// The estimate's figures are built on the sizes of the structs a book keeps
// (session_activity_estimate.go): a field added to one of them changes its
// size, and this fails until the figure follows (and the estimate with it).
func TestTheEstimateConstantsFollowTheStructs(t *testing.T) {
	assert.EqualValues(t, unsafe.Sizeof(domain.LedgerEntry{}), sizeLedgerEntry, "domain.LedgerEntry")
	assert.EqualValues(t, unsafe.Sizeof(LedgerRow{}), sizeLedgerRow, "LedgerRow")
	assert.EqualValues(t, unsafe.Sizeof(domain.TurnStep{}), sizeTurnStep, "domain.TurnStep")
	assert.EqualValues(t, unsafe.Sizeof(Act{}), sizeAct, "Act")
	assert.EqualValues(t, unsafe.Sizeof(activityB{}), sizeActivityB, "activityB")
}

// fillStrings sets every string of v (reaching through pointers, slices of
// one element and nested structs, the unexported fields too) to "xy".
func fillStrings(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem().SetString("xy")
	case reflect.Pointer:
		if v.Type().Elem().Kind() == reflect.Struct || v.Type().Elem().Kind() == reflect.String {
			p := reflect.New(v.Type().Elem())
			fillStrings(p.Elem())
			reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem().Set(p)
		}
	case reflect.Slice:
		switch v.Type().Elem().Kind() {
		case reflect.String, reflect.Struct:
			s := reflect.MakeSlice(v.Type(), 1, 1)
			fillStrings(s.Index(0))
			reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem().Set(s)
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(time.Time{}) {
			return
		}
		for i := 0; i < v.NumField(); i++ {
			fillStrings(v.Field(i))
		}
	}
}

// reflectStrings is the bytes of every string reachable from v through
// pointers, slices and structs, the unexported fields too.
func reflectStrings(v reflect.Value) int64 {
	switch v.Kind() {
	case reflect.String:
		return int64(v.Len())
	case reflect.Pointer:
		if v.IsNil() {
			return 0
		}
		return reflectStrings(v.Elem())
	case reflect.Slice:
		var n int64
		for i := 0; i < v.Len(); i++ {
			n += reflectStrings(v.Index(i))
		}
		return n
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(time.Time{}) {
			return 0
		}
		var n int64
		for i := 0; i < v.NumField(); i++ {
			n += reflectStrings(v.Field(i))
		}
		return n
	}
	return 0
}

// An Act with every string set (and every nested struct made): the count
// the fold keeps as an activity settles is the count of every string the act
// reaches. A string field added to the act, or to a struct it holds, fails
// this until actStrings counts it.
func TestActStringsCountEveryStringOfAnAct(t *testing.T) {
	var a Act
	fillStrings(reflect.ValueOf(&a).Elem())
	require.Positive(t, reflectStrings(reflect.ValueOf(a)))
	assert.Equal(t, reflectStrings(reflect.ValueOf(a)), actStrings(&a))

	// the activity's own strings, its acts and turns aside (a turn's are the
	// estimate's per-activity figure, not counted)
	var ab activityB
	fillStrings(reflect.ValueOf(&ab.a).Elem())
	ab.a.Acts, ab.a.Turns = nil, nil
	ab.a.Needs.To.Role = "xy" // fillStrings reaches it; kept for the reading of the figure
	want := reflectStrings(reflect.ValueOf(ab.a))
	assert.Equal(t, want, activityStrings(&ab))
}

// estimateSample is one session of a shape the estimate is held to.
type estimateSample struct {
	name string
	in   ledgerInput
}

// estimateSamples are the sessions the estimate is held to, each of about n
// ledger rows (the large payloads' a twentieth of it, at least 30): the long
// ledger and the shapes measured (tool-heavy, small turns, tiny steps, payloads
// of 500 bytes, large payloads), and the long ledger with 400 actors.
func estimateSamples(t testing.TB, n int) []estimateSample {
	t.Helper()
	var out []estimateSample
	add := func(name string, in ledgerInput) {
		in.rows = detachRows(in.rows)
		out = append(out, estimateSample{name, in})
	}
	big := max(n/20, 30)
	add("long ledger", longLedger(t, n))
	add("small turns", shapedLedger(n, 1, 0))
	add("tool-heavy", shapedLedger(n, 3, 0))
	add("tiny steps", shapedLedger(n, 12, 0))
	add("payloads of 500 bytes", shapedLedger(n, 1, 500))
	add("large payloads, 20 KB", shapedLedger(big, 1, 20_000))
	add("large payloads, 50 KB, 3 steps", shapedLedger(big, 3, 50_000))
	many := longLedger(t, n)
	for i := len(many.agents); i < 400; i++ {
		a := many.agents[0]
		a.ID = fmt.Sprintf("extra-%d", i)
		a.Path = "/" + a.ID
		many.agents = append(many.agents, a)
	}
	add("the long ledger, 400 actors", many)
	return out
}

// estimateRatios is a sample's estimates over what its books keep, the walk's
// fold's and the guard's.
func estimateRatios(s estimateSample) (fold, guard float64, foldEst, foldKept, guardEst, guardKept int64) {
	r := s.in.opsRead(s.in.agents, s.in.stuck, s.in.now)
	e := keptBook(r, s.in.rows)
	g := keptReferenceBook(r, s.in.rows)
	foldEst, foldKept = foldedEstimate(s.in, e), newSizer().add(e).Bytes()
	guardEst, guardKept = guardedEstimate(s.in, g), newSizer().add(g).Bytes()
	return float64(foldEst) / float64(foldKept), float64(guardEst) / float64(guardKept), foldEst, foldKept, guardEst, guardKept
}

// detachRows is rows as a store hands them out: each its own bytes, nothing
// shared with the fixture's other rows.
func detachRows(rows []domain.LedgerEntry) []domain.LedgerEntry {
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

// The estimate of a book is never below what it keeps and not wildly above
// it: summed from what the walk counted, it is held against a deterministic
// walk of the book's structures (sizer: every allocation reachable from the
// entry, a shared one once), for the walk's fold book and for the guard's, on
// every shape at 1,000 rows (the ratio is stable from there: TestMeasureRatiosBySize
// prints it at 300, 1,000, 2,000 and 6,000). The ratio allowed above is 1.4:
// the figures are fitted to the shapes with a margin for the allocator's size
// classes (a GC-based reading is up to 11% above the sizer), and the raw bytes
// count 1.7 times for the large payloads' sake. The captured fixtures (a few
// rows, where the fixed part dominates) are held to the floor only.
func TestTheEstimateIsNeverBelowWhatABookKeepsNorWildlyAbove(t *testing.T) {
	const ceiling = 1.4
	check := func(t *testing.T, name, kind string, est, kept int64, floorOnly bool) {
		t.Helper()
		ratio := float64(est) / float64(kept)
		t.Logf("%-44s %-6s estimate %10d, kept %10d (%.3f)", name, kind, est, kept, ratio)
		assert.GreaterOrEqual(t, est, kept, "%s, %s: the estimate is not below what the book keeps", name, kind)
		if !floorOnly {
			assert.LessOrEqual(t, ratio, ceiling, "%s, %s: not wildly above it", name, kind)
		}
	}
	// the samples share nothing mutable (each its own rows, its own books and
	// folds, its own sizer; the fixtures are read, never written), so each
	// runs in its own parallel subtest
	for _, s := range estimateSamples(t, 1_000) {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			_, _, fe, fk, ge, gk := estimateRatios(s)
			check(t, s.name, "fold", fe, fk, false)
			check(t, s.name, "guard", ge, gk, false)
			// what the guard decides from before the walk is a lower bound of the
			// walk's fold's estimate
			raw, steps := bookShape(s.in.rows)
			assert.LessOrEqual(t, expected(int64(len(s.in.agents)), int64(len(s.in.rows)), steps, raw, 0), fe, "the rows' counts alone")
		})
	}
	for _, in := range capturedInputs(t) {
		t.Run("captured "+in.name, func(t *testing.T) {
			t.Parallel()
			in.rows = detachRows(in.rows)
			r := in.opsRead(in.agents, in.stuck, in.now)
			e := keptBook(r, in.rows)
			check(t, "captured "+in.name, "fold", foldedEstimate(in, e), newSizer().add(e).Bytes(), true)
			g := keptReferenceBook(r, in.rows)
			check(t, "captured "+in.name, "guard", guardedEstimate(in, g), newSizer().add(g).Bytes(), true)
		})
	}
}

// The same held to a book as the books keep it, read head by head (the
// rows' shared buffer with its room to grow, the fold's versions): the entry's
// bytes against what the entry keeps.
func TestTheEstimateHoldsForABookGrownByHeadsToo(t *testing.T) {
	const heads = 40
	in := longLedger(t, 3_000)
	in.rows = detachRows(in.rows)
	from := in.rows[len(in.rows)-5].Pos
	grown := repeatedLedger(in, func(e domain.LedgerEntry) bool { return e.Pos >= from }, len(in.rows)+5*(heads+1))
	x := &booksSession{s: in.s, agents: in.agents, rows: in.rows}
	node := &booksNode{sessions: map[string]*booksSession{in.s.ID: x}}
	books := NewActivityBooks(1 << 33)
	books.Floor = BookFloor{}
	u := node.views(books)
	for i := 0; i <= heads; i++ {
		node.mu.Lock()
		x.rows = grown.rows[:len(in.rows)+5*i]
		node.mu.Unlock()
		_, err := u.Activity(context.Background(), booksOps(in.s), ActivityViewQuery{})
		require.NoError(t, err)
	}
	e, _ := books.peek(in.s.ID, in.s.CreatedAt)
	require.NotNil(t, e)
	kept := newSizer().add(e).Bytes()
	assert.GreaterOrEqual(t, e.bytes, kept, "the estimate is not below what the entry keeps")
	assert.LessOrEqual(t, float64(e.bytes)/float64(kept), 1.4)
}
