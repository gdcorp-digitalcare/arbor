package usecase

import (
	"context"
	"runtime"
	"slices"
	"testing"

	"github.com/loaapp/arbor/domain"

	"github.com/stretchr/testify/require"
)

// sharedSession is a long session held by a node whose ledger grows a
// write at a time, read through the books (no floor), and the books.
func sharedSession(t testing.TB, n, extra int) (read func(i int), books *ActivityBooks, entry func() *bookEntry) {
	t.Helper()
	in := longLedger(t, n)
	from := in.rows[len(in.rows)-5].Pos
	grown := repeatedLedger(in, func(e domain.LedgerEntry) bool { return e.Pos >= from }, len(in.rows)+5*(extra+1))
	x := &booksSession{s: in.s, agents: in.agents, rows: in.rows}
	node := &booksNode{sessions: map[string]*booksSession{in.s.ID: x}}
	books = NewActivityBooks(1 << 30)
	books.Floor = BookFloor{}
	u := node.views(books)
	u.LedgerCap = 1 << 30 // the kept book is measured here, not the cold read's cap (S3b)
	ctx := context.Background()
	c := booksOps(in.s)
	read = func(i int) {
		node.mu.Lock()
		after := x.rows[len(x.rows)-1].Pos
		x.rows = grown.rows[:len(in.rows)+5*i]
		node.mu.Unlock()
		q := ActivityViewQuery{After: &after}
		if i == 0 {
			q = ActivityViewQuery{}
		}
		_, err := u.Activity(ctx, c, q)
		require.NoError(t, err)
	}
	entry = func() *bookEntry {
		e, _ := books.peek(in.s.ID, in.s.CreatedAt)
		require.NotNil(t, e)
		return e
	}
	return read, books, entry
}

// The books of one session at successive heads hold one buffer of the
// ledger's rows: a book at a moved head is the rows of the one before it
// with the new ones after them, not a copy of them all.
func TestTheBooksShareTheLedgersRows(t *testing.T) {
	read, _, entry := sharedSession(t, 2_000, 6)
	read(0)
	first := entry()
	for i := 1; i <= 6; i++ {
		read(i)
	}
	last := entry()
	require.Greater(t, len(last.rows), len(first.rows))
	require.Same(t, &first.rows[0], &last.rows[0], "the first head's rows are the last head's prefix, not a copy")
	require.Same(t, &first.rows[len(first.rows)-1], &last.rows[len(first.rows)-1])
}

// The books at successive heads are made of one another's settled
// activities: the activities the head's rows did not touch are the very
// copies of the book before it (not a copy of them), and so are the chunks
// of the list that holds them.
func TestTheBooksShareTheirSettledActivities(t *testing.T) {
	read, _, entry := sharedSession(t, 4_000, 3)
	read(0)
	first := entry()
	read(1)
	second := entry()
	a, b := first.book.activities(), second.book.activities()
	require.Equal(t, a.Len()+1, b.Len(), "the new write is one activity more")
	moved := 0
	for i, ab := range a.Each() {
		if b.At(i) != ab {
			moved++
		}
	}
	require.LessOrEqual(t, moved, 2, "of %d activities, only the open one(s) are settled again", a.Len())
	require.GreaterOrEqual(t, len(a.chunks), 2)
	require.Same(t, &a.chunks[0][0], &b.chunks[0][0], "the first chunk is shared, not copied")
	require.Same(t, &first.rows[0], &second.rows[0])
	// the indexes by key are the version before it with a layer more
	require.Greater(t, len(second.book.pv.direct.ls), 0)
	for _, k := range first.book.order[:3] {
		require.Same(t, first.book.turn(k), second.book.turn(k), "a settled turn is the same turn")
	}
}

// A read at a head that moved allocates what moved, not what the session
// holds: the same write read at a session ten times as long takes about the
// bytes it takes at a short one (the median of a few reads, the growth of
// the rows' buffer and the merges of the indexes' layers, which are
// amortised, aside).
func TestABookAtAMovedHeadAllocatesWhatMovedNotTheSessionsLength(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector's own allocations")
	}
	cost := func(n int) uint64 {
		read, _, _ := sharedSession(t, n, 21)
		read(0)
		var each []uint64
		for i := 1; i <= 21; i++ {
			var a, b runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&a)
			read(i)
			runtime.ReadMemStats(&b)
			each = append(each, b.TotalAlloc-a.TotalAlloc)
		}
		slices.Sort(each)
		return each[len(each)/2]
	}
	short, long := cost(2_000), cost(20_000)
	t.Logf("a write read at 2,000 rows: %d bytes, at 20,000 rows: %d bytes (%.2fx for ten times the rows)", short, long, float64(long)/float64(short))
	require.Less(t, float64(long), 3*float64(short), "ten times the rows must not cost ten times the bytes")
}

// A read at the head the book was made at whose state moved (the print: an
// actor parks) reads no row again and settles only what the state touches:
// the rows, and every settled activity the state does not read, are the
// book's before it.
func TestAStateAloneMovingTheBookIsTheOverlayOverTheFold(t *testing.T) {
	in := longLedger(t, 3_000)
	x := &booksSession{s: in.s, agents: in.agents, rows: in.rows}
	node := &booksNode{sessions: map[string]*booksSession{in.s.ID: x}}
	books := NewActivityBooks(1 << 30)
	books.Floor = BookFloor{}
	u := node.views(books)
	u.LedgerCap = 1 << 30 // the kept book is measured here, not the cold read's cap (S3b)
	ctx, c := context.Background(), booksOps(in.s)
	_, err := u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)
	first, _ := books.peek(in.s.ID, in.s.CreatedAt)
	read := node.read
	node.mu.Lock()
	x.agents = slices.Clone(x.agents)
	x.agents[0].Status = domain.AgentParked
	node.mu.Unlock()
	_, err = u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)
	second, _ := books.peek(in.s.ID, in.s.CreatedAt)
	require.NotSame(t, first, second, "the state moved: a book of its own")
	require.NotEqual(t, first.print, second.print)
	require.Equal(t, read, node.read, "no row is read again")
	require.Same(t, &first.rows[0], &second.rows[0])
	require.Equal(t, len(first.rows), len(second.rows))
	a, b := first.book.activities(), second.book.activities()
	moved := 0
	for i, ab := range a.Each() {
		if b.At(i) != ab {
			moved++
		}
	}
	require.LessOrEqual(t, moved, 3, "of %d activities, the parked actor's last is settled again", a.Len())
	require.Same(t, &a.chunks[0][0], &b.chunks[0][0])
}

// The estimate holds for what the books keep of a session read head by head
// (the real path: the rows' shared buffer with its room to grow, the fold's
// version kept by chunk and layer), not only of a book made cold: the heap
// a kept entry holds beside the node's own rows, against the estimate the
// books' budget charges for it (the same 3,000 bytes a row: what the
// versions share is what a book made cold held twice).
func TestTheBookEstimateHoldsForABookGrownByHeads(t *testing.T) {
	if raceEnabled {
		t.Skip("a figure to log, and the race detector's own work slows it")
	}
	sizes := []int{10_000}
	if !testing.Short() {
		sizes = append(sizes, 100_000)
	}
	for _, n := range sizes {
		const heads = 40
		in := longLedger(t, n)
		from := in.rows[len(in.rows)-5].Pos
		grown := repeatedLedger(in, func(e domain.LedgerEntry) bool { return e.Pos >= from }, len(in.rows)+5*(heads+1))
		x := &booksSession{s: in.s, agents: in.agents, rows: in.rows}
		node := &booksNode{sessions: map[string]*booksSession{in.s.ID: x}}
		books := NewActivityBooks(1 << 33)
		books.Floor = BookFloor{}
		u := node.views(books)
		u.LedgerCap = 1 << 30 // the kept book is measured here, not the cold read's cap (S3b)
		ctx, c := context.Background(), booksOps(in.s)
		base := heapInUse()
		for i := 0; i <= heads; i++ {
			node.mu.Lock()
			x.rows = grown.rows[:len(in.rows)+5*i]
			node.mu.Unlock()
			_, err := u.Activity(ctx, c, ActivityViewQuery{})
			require.NoError(t, err)
		}
		e, _ := books.peek(in.s.ID, in.s.CreatedAt)
		// the rows' payloads are the test node's own, which the entry shares
		// (a store hands the books their own): counted once, with the entry's
		kept := int64(heapInUse()) - int64(base) + bookRaw(e.rows)
		runtime.KeepAlive(e)
		t.Logf("long rows=%d grown by %d heads: kept %.1f MB, estimated %.1f MB (%.2f of kept), %d bytes a row kept", len(e.rows), heads,
			float64(kept)/1e6, float64(e.bytes)/1e6, float64(e.bytes)/float64(kept), kept/int64(len(e.rows)))
		require.GreaterOrEqual(t, e.bytes, kept, "the estimate is never below what is kept")
	}
}
