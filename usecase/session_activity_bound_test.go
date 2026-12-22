package usecase

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The books bounded by bytes (docs/2026-11-13-design-activity-assembler.md §8,
// decision 8): the estimates' sum never past the budget after a put, the
// least recently read going first, a book over the whole budget served and
// never kept.

// oneBook is the estimate of the fixture's book (booksNode.add's session).
func oneBook() int64 {
	node := &booksNode{}
	node.add("eu.s1")
	return node.foldedBytes("eu.s1")
}

// within says the books' total is within their budget, and is the sum of
// what they hold.
func within(t *testing.T, b *ActivityBooks) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var sum int64
	for _, e := range b.entries {
		sum += e.bytes
	}
	assert.Equal(t, sum, b.bytes, "the total is the held books' sum")
	assert.LessOrEqual(t, b.bytes, b.budget, "within the budget")
}

func held(b *ActivityBooks, id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.entries[id] != nil
}

// The books keep at most their budget: a put past it evicts the least
// recently read, and a book just read stays.
func TestTheBooksStayWithinTheirBudget(t *testing.T) {
	node := &booksNode{}
	budget := 2*oneBook() + oneBook()/2 // two of the fixture's books, not three
	books := NewActivityBooks(budget)
	u := node.views(books)
	ctx := context.Background()
	var ss []domain.Session
	for i := 0; i < 3; i++ {
		ss = append(ss, node.add(fmt.Sprintf("eu.s%d", i)))
	}
	for _, i := range []int{0, 1, 0, 2} {
		_, err := u.Ledger(ctx, booksOps(ss[i]), LedgerViewQuery{})
		require.NoError(t, err)
		within(t, books)
	}
	assert.True(t, held(books, "eu.s0"), "read last but one: kept")
	assert.False(t, held(books, "eu.s1"), "the least recently read went")
	assert.True(t, held(books, "eu.s2"))
	r := books.Reflect()
	assert.Equal(t, &domain.NodeBooks{Held: 2, Bytes: 2 * oneBook(), Evictions: 1, Budget: budget}, r)

	// a read served the book counts as a read: s0 read now, s2 goes next
	_, err := u.Activity(ctx, booksOps(ss[0]), ActivityViewQuery{})
	require.NoError(t, err)
	_, err = u.Ledger(ctx, booksOps(ss[1]), LedgerViewQuery{})
	require.NoError(t, err)
	within(t, books)
	assert.True(t, held(books, "eu.s0"))
	assert.False(t, held(books, "eu.s2"))
	assert.EqualValues(t, 2, books.Reflect().Evictions)
	assert.EqualValues(t, 4, books.Assembled())
}

// A book over the whole budget by itself is assembled, served and not
// kept: the next read assembles again, and both serve what a fresh node
// serves. Over the budget even as the books' guard keeps it (the
// reference's walk, its estimate below the walk's: one byte under it), so
// each assembly is the guard's too (reference.oversized; the guard keeps
// a book between the two estimates: TestTheGuardAtTheBoundary).
func TestABookOverTheBudgetIsServedAndNotKept(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	budget := node.guardedBytes("eu.s1") - 1
	books := NewActivityBooks(budget)
	u := node.views(books)
	ctx := context.Background()
	want, err := node.views(nil).Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	for i := 1; i <= 2; i++ {
		got, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
		require.NoError(t, err)
		assert.Equal(t, want.Rows, got.Rows)
		assert.EqualValues(t, i, books.Assembled(), "every read assembles")
		assert.Equal(t, &domain.NodeBooks{Oversized: int64(i), Budget: budget, Reference: domain.NodeBookReference{Oversized: int64(i)}}, books.Reflect(), "nothing kept, counted")
	}
}

// An evicted session's next read assembles once, from position 0, and
// serves what a fresh node serves; the read after it is the book's.
func TestAnEvictedBookIsAssembledAgainFromTheStart(t *testing.T) {
	node := &booksNode{}
	books := NewActivityBooks(oneBook() + oneBook()/2) // one book
	u := node.views(books)
	ctx := context.Background()
	s0, s1 := node.add("eu.s0"), node.add("eu.s1")
	node.grow("eu.s0")
	_, err := u.Activity(ctx, booksOps(s0), ActivityViewQuery{})
	require.NoError(t, err)
	_, err = u.Activity(ctx, booksOps(s1), ActivityViewQuery{})
	require.NoError(t, err)
	require.False(t, held(books, "eu.s0"), "evicted")

	node.afters = nil
	got, err := u.Activity(ctx, booksOps(s0), ActivityViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, []int64{0}, node.afters, "one read from the start")
	assert.EqualValues(t, 3, books.Assembled())
	fresh, err := node.views(NewActivityBooks(0)).Activity(ctx, booksOps(s0), ActivityViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, fresh.Activities, got.Activities, "a fresh node's view")
	assert.Equal(t, fresh.Actors, got.Actors)
	_, err = u.Activity(ctx, booksOps(s0), ActivityViewQuery{})
	require.NoError(t, err)
	assert.EqualValues(t, 3, books.Assembled(), "kept again")
	within(t, books)
}

// A purge's Forget takes its book out of the total.
func TestForgettingABookFreesItsBytes(t *testing.T) {
	node := &booksNode{}
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	s0, s1 := node.add("eu.s0"), node.add("eu.s1")
	node.grow("eu.s1")
	for _, s := range []domain.Session{s0, s1} {
		_, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
		require.NoError(t, err)
	}
	books.Forget("eu.s0")
	books.Forget("eu.unknown")
	within(t, books)
	grown := node.foldedBytes("eu.s1")
	// grow adds rows that end no write (no ForkPoint): the read of eu.s1 is
	// one inside an open write, the reference's walk's book, counted
	assert.Equal(t, &domain.NodeBooks{Held: 1, Bytes: grown, Budget: DefaultBooksBudget, Reference: domain.NodeBookReference{OpenWrite: 1}}, books.Reflect())
}

// A put never evicts a book whose session's assembly is in flight: that
// assembly completes and puts its own, which is kept when it fits.
func TestAPutNeverEvictsABookInFlight(t *testing.T) {
	node := &booksNode{}
	budget := 2*oneBook() + oneBook()/2
	books := NewActivityBooks(budget)
	u := node.views(books)
	ctx := context.Background()
	var ss []domain.Session
	for i := 0; i < 3; i++ {
		ss = append(ss, node.add(fmt.Sprintf("eu.s%d", i)))
	}
	for _, i := range []int{0, 1} {
		_, err := u.Ledger(ctx, booksOps(ss[i]), LedgerViewQuery{})
		require.NoError(t, err)
	}
	// s0 grows and its assembly holds in its ledger read
	node.grow("eu.s0")
	hold := make(chan struct{})
	node.mu.Lock()
	node.hold = hold
	node.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := u.Ledger(ctx, booksOps(ss[0]), LedgerViewQuery{})
		assert.NoError(t, err)
	}()
	guard := time.After(10 * time.Second)
	for !books.flying("eu.s0") {
		select {
		case <-guard:
			t.Fatal("the assembly never began")
		default:
			runtime.Gosched()
		}
	}
	// the hold is one shot: the first ledger read of any session takes it.
	// Wait until s0's own assembly has (it is then blocked in it), or the read
	// of eu.s2 below, a session never read and so assembled, would take it
	// and wait on the test that waits on it
	for {
		node.mu.Lock()
		taken := node.hold == nil
		node.mu.Unlock()
		if taken {
			break
		}
		select {
		case <-guard:
			close(hold)
			t.Fatal("the flight's ledger read never took the hold")
		default:
			runtime.Gosched()
		}
	}
	// s1 read now: s0's book (the flight's peek read it) is the least
	// recently read, and in flight. The reads run apart so that one that
	// waits on an assembly fails at the guard instead of hanging.
	reads := make(chan error, 1)
	go func() {
		for _, i := range []int{1, 2} {
			if _, err := u.Ledger(ctx, booksOps(ss[i]), LedgerViewQuery{}); err != nil {
				reads <- err
				return
			}
		}
		reads <- nil
	}()
	select {
	case err := <-reads:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		close(hold)
		t.Fatal("a read waited on an assembly held by the test: eu.s1 is kept, and eu.s2's assembly needs only its own read")
	}
	within(t, books)
	assert.True(t, held(books, "eu.s0"), "in flight: not evicted")
	assert.False(t, held(books, "eu.s1"), "the next least recently read went")
	close(hold)
	<-done
	within(t, books)
	assert.True(t, held(books, "eu.s0") && held(books, "eu.s2"), "the flight put its own, which fits")
}

// Readers of several sessions under a budget of about one book never
// deadlock (-race) and never get another session's book: each session's
// rows differ, and each read serves its own session's as a fresh node does.
func TestTinyBudgetConcurrentReadersGetTheirOwnBooks(t *testing.T) {
	node := &booksNode{}
	books := NewActivityBooks(oneBook() + oneBook()/2)
	u := node.views(books)
	ctx := context.Background()
	var ss []domain.Session
	want := map[string]SessionLedgerView{}
	for i := 0; i < 4; i++ {
		id := fmt.Sprintf("eu.s%d", i)
		ss = append(ss, node.add(id))
		for k := 0; k < i; k++ {
			node.grow(id)
		}
		w, err := node.views(nil).Ledger(ctx, booksOps(ss[i]), LedgerViewQuery{})
		require.NoError(t, err)
		want[id] = w
	}
	var wg sync.WaitGroup
	errs := make(chan error, 128)
	for i := 0; i < 48; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := ss[i%4]
			got, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
			if err != nil {
				errs <- err
				return
			}
			if !assert.ObjectsAreEqual(want[s.ID].Rows, got.Rows) {
				errs <- fmt.Errorf("read %d of %s served another book", i, s.ID)
			}
			if _, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{}); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	within(t, books)
}
