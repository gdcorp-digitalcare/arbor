package usecase

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// slowNode is a books node whose every ledger read takes cost on a clock
// the test moves.
func slowNode(cost time.Duration) (*booksNode, domain.Session) {
	node := &booksNode{clk: &drivenClock{t: time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)}, cost: cost}
	return node, node.add("eu.s1")
}

// A long session's book is not assembled again more often than its floor:
// an assembly that took 50 ms (at or above the 10 ms threshold) holds the
// book for max(1 s, 10 x 50 ms) = 1 s; reads at a moving head inside it are
// served the book in hand, with the as_of, head and steps it was assembled
// at; past it the next read assembles.
func TestTheBooksFloorHoldsASlowBook(t *testing.T) {
	node, s := slowNode(50 * time.Millisecond)
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	first, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	require.EqualValues(t, 1, books.Assembled())

	node.grow("eu.s1")
	lagged, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	assert.EqualValues(t, 1, books.Assembled(), "inside the floor: no assembly")
	assert.Equal(t, first.AsOf, lagged.AsOf, "as_of says how old the view is")
	assert.Equal(t, first.Steps, lagged.Steps, "the steps it was assembled at")
	assert.Equal(t, first.Rows, lagged.Rows)
	assert.Equal(t, first.Newer, lagged.Newer)
	act, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, first.AsOf, act.AsOf, "the activity view the same")
	assert.EqualValues(t, 1, books.Assembled())

	// a forward read inside the floor: nothing new, newer unmoved
	at := first.Newer.After
	fwd, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{After: &at, State: first.Newer.State})
	require.NoError(t, err)
	assert.Empty(t, fwd.Rows)
	assert.Equal(t, &LedgerNewer{After: at, State: first.Newer.State}, fwd.Newer, "never past the book's head, the held book's state")

	// the step read is exact: the new step is there at once
	_, err = u.Step(ctx, booksOps(s), first.Steps.Count+1)
	require.NoError(t, err, "the drawer of the step just made")

	node.clk.advance(time.Second)
	fresh, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	assert.Greater(t, fresh.AsOf, first.AsOf)
	assert.Equal(t, first.Steps.Count+1, fresh.Steps.Count, "past the floor: assembled again")
}

// An assembly below the threshold (5 ms) sets no floor: every new head
// assembles, as before.
func TestTheBooksFloorLeavesAQuickBookAlone(t *testing.T) {
	node, s := slowNode(5 * time.Millisecond)
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		v, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
		require.NoError(t, err)
		assert.EqualValues(t, i+1, books.Assembled())
		assert.EqualValues(t, int64(len(v.Rows)), v.Steps.Count)
		node.grow("eu.s1")
	}
}

// Readers at a moving head assemble once: inside the floor none does;
// past it, one assembles while the others are served the book in hand;
// on a cold book the others wait for the one assembly.
func TestTheBooksFloorAssemblesOnceUnderConcurrentReaders(t *testing.T) {
	node, s := slowNode(50 * time.Millisecond)
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	read := func(n int) {
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
				assert.NoError(t, err)
			}()
		}
		wg.Wait()
	}
	// cold: the first read holds its ledger read until the rest wait on it
	hold := make(chan struct{})
	node.hold = hold
	done := make(chan struct{})
	go func() { read(8); close(done) }()
	guard := time.After(10 * time.Second)
	for books.waiting.Load() < 7 {
		select {
		case <-guard:
			t.Fatal("the readers never waited on the assembly")
		default:
			runtime.Gosched()
		}
	}
	close(hold)
	<-done
	assert.EqualValues(t, 1, books.Assembled(), "a cold book: one assembly for eight readers")

	node.grow("eu.s1")
	read(8)
	assert.EqualValues(t, 1, books.Assembled(), "inside the floor: none")

	node.clk.advance(time.Second)
	hold = make(chan struct{})
	node.hold = hold
	finished := make(chan struct{})
	go func() {
		_, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
		assert.NoError(t, err)
		close(finished)
	}()
	for books.flying("eu.s1") == false {
		select {
		case <-guard:
			t.Fatal("the assembly never began")
		default:
			runtime.Gosched()
		}
	}
	read(8) // served the book in hand while one assembles: none blocks
	close(hold)
	<-finished
	assert.EqualValues(t, 2, books.Assembled(), "past the floor: one assembly")
}

// A frozen clock measures every assembly at zero: no floor, so tests whose
// clock does not move see every head at once.
func TestTheBooksFloorNeverAppliesUnderAFrozenClock(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	for i := 0; i < 3; i++ {
		_, err := u.Ledger(context.Background(), booksOps(s), LedgerViewQuery{})
		require.NoError(t, err)
		node.grow("eu.s1")
	}
	assert.EqualValues(t, 3, books.Assembled())
}

// The floor is capped (BookFloor.Max, 10 s by default): an assembly
// measured at an hour (a test clock moved under it, a clock step, a
// suspended laptop) holds its book 10 s, not ten hours; past the cap the
// next read at a new head assembles.
func TestTheBooksFloorIsCapped(t *testing.T) {
	assert.Equal(t, 10*time.Second, DefaultBookFloor().Max)
	assert.Equal(t, 10*time.Second, DefaultBookFloor().hold(time.Hour))
	assert.Equal(t, 10*time.Second, DefaultBookFloor().hold(2*time.Second), "10 x 2 s capped")
	assert.Equal(t, 5*time.Second, DefaultBookFloor().hold(500*time.Millisecond), "under the cap: 10 x")

	node, s := slowNode(time.Hour)
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	first, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	node.grow("eu.s1")
	node.cost = 0
	node.clk.advance(10*time.Second - time.Millisecond)
	lagged, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, first.Steps, lagged.Steps, "inside the cap: held")
	node.clk.advance(time.Millisecond)
	fresh, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, first.Steps.Count+1, fresh.Steps.Count, "at the cap: assembled again")
	assert.EqualValues(t, 2, books.Assembled())
}
