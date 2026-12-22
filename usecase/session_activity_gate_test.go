package usecase

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// The oversized assembly's gate and the shared flight (docs/2026-11-13-design-activity-assembler.md
// §8): an assembly the guard sends to the reference's walk enters a gate that admits one
// at a time across the node's sessions; the readers of one session at one head
// share the one assembly in flight (a book that is not kept is handed to them,
// not assembled again by each in turn); a reader that waits leaves when its own
// context is done, and the assembly goes on while any reader is left.

// gateBudget keeps the fixture's own session (a few rows) and keeps none of
// a session grown by thirty writes: the guard's book of that is over it.
const gateBudget = 64 << 10

// gateNode is a node with the small session "eu.s1" (kept) and two large ones
// (eu.b1, eu.b2: oversized, never kept), whose ledger reads can be held.
type gateNode struct {
	*booksNode
	hold  map[string]chan struct{} // closed to let a session's reads go
	began chan string              // a session whose ledger read began
	// cancelled counts the ledger reads a done context ended; afterZero the reads from
	// the first row by session
	cancelled atomic.Int64
	// panics is the sessions whose ledger read panics, once it is let go
	panics    sync.Map
	mu        sync.Mutex
	afterZero map[string]int
}

func newGateNode(t *testing.T) *gateNode {
	t.Helper()
	n := &gateNode{booksNode: &booksNode{}, hold: map[string]chan struct{}{}, began: make(chan string, 256), afterZero: map[string]int{}}
	n.add("eu.s1")
	for _, id := range []string{"eu.b1", "eu.b2"} {
		guardSession(n.booksNode, id, 30)
		n.hold[id] = make(chan struct{})
		rows := n.rowsOf(id)
		require.Greater(t, n.guardedBytes(id), int64(gateBudget), "%s is over the budget by the guard's estimate too", id)
		require.Greater(t, n.expectedBytes(id), int64(gateBudget), "%s is over by the rows' count alone", id)
		require.NotEmpty(t, rows)
	}
	small := n.rowsOf("eu.s1")
	require.Less(t, n.foldedBytes("eu.s1"), int64(gateBudget), "the small session is kept")
	require.NotEmpty(t, small)
	return n
}

// views is the views over the node whose ledger reads of a held session wait
// for its channel or the reader's done context.
func (n *gateNode) views(books *ActivityBooks) SessionViews {
	u := n.booksNode.views(books)
	read := u.ReadLedger
	u.ReadLedger = func(ctx context.Context, c domain.Caller, q ReadLedgerQuery) (ReadLedgerResult, error) {
		id := c.Session.ID
		if q.AfterPos == 0 {
			n.mu.Lock()
			n.afterZero[id]++
			n.mu.Unlock()
		}
		if hold := n.hold[id]; hold != nil {
			select {
			case n.began <- id:
			default:
			}
			select {
			case <-hold:
			case <-ctx.Done():
				n.cancelled.Add(1)
				return ReadLedgerResult{}, domain.Unavailable("the ledger read was cancelled", ctx.Err())
			}
		}
		if _, boom := n.panics.Load(id); boom {
			panic("the ledger read of " + id + " blew up")
		}
		return read(ctx, c, q)
	}
	return u
}

func (n *gateNode) firstReads(id string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.afterZero[id]
}

// book is one reader's ledgerBook of the session at its head.
func book(ctx context.Context, u SessionViews, s domain.Session) (*activityBook, error) {
	c := booksOps(s)
	r, err := u.journal(ctx, c)
	if err != nil {
		return nil, err
	}
	_, b, _, err := u.ledgerBook(ctx, c, r, true, 0, nil)
	return b, err
}

func hangGuard() <-chan time.Time { return time.After(30 * time.Second) }

// until spins until cond holds, or fails the test at the hang guard.
func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	guard := hangGuard()
	for !cond() {
		select {
		case <-guard:
			t.Fatalf("never: %s", what)
		default:
			runtime.Gosched()
		}
	}
}

func awaitBegan(t *testing.T, n *gateNode, id string) {
	t.Helper()
	guard := hangGuard()
	for {
		select {
		case got := <-n.began:
			if got == id {
				return
			}
		case <-guard:
			t.Fatalf("the ledger read of %s never began", id)
		}
	}
}

func result[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-hangGuard():
		t.Fatalf("no answer: %s", what)
		panic("unreachable")
	}
}

// N readers of one session at one head whose book is not kept: one assembly
// and one ledger read from the first row, and every reader is served that
// book (the same one).
func TestTheSharedFlightHandsItsBookToItsReaders(t *testing.T) {
	n := newGateNode(t)
	books := NewActivityBooks(gateBudget)
	books.Gate = NewAssemblyGate(1)
	u := n.views(books)
	s := n.sessions["eu.b1"].s
	const readers = 8
	got := make(chan *activityBook, readers)
	errs := make(chan error, readers)
	for i := 0; i < readers; i++ {
		go func() {
			b, err := book(context.Background(), u, s)
			got <- b
			errs <- err
		}()
	}
	until(t, "seven readers waiting on the one assembly", func() bool { return books.waiting.Load() >= readers-1 })
	close(n.hold["eu.b1"])
	var first *activityBook
	for i := 0; i < readers; i++ {
		b := result(t, "a reader's book", got)
		require.NoError(t, result(t, "a reader's error", errs))
		require.NotNil(t, b)
		if first == nil {
			first = b
		}
		assert.Same(t, first, b, "every reader is handed the one book")
	}
	assert.EqualValues(t, 1, books.Assembled(), "one assembly for eight readers")
	assert.Equal(t, 1, n.firstReads("eu.b1"), "one read of the ledger from its first row")
	assert.Zero(t, books.Len(), "the book is not kept")
}

// Two oversized sessions read at once: the second assembly does not begin
// until the first is done; the figure says one waits meanwhile.
func TestAnOversizedAssemblyWaitsForTheGate(t *testing.T) {
	n := newGateNode(t)
	books := NewActivityBooks(gateBudget)
	gate := NewAssemblyGate(1)
	books.Gate = gate
	u := n.views(books)
	done := make(chan error, 2)
	go func() { _, err := book(context.Background(), u, n.sessions["eu.b1"].s); done <- err }()
	awaitBegan(t, n, "eu.b1")
	close(n.hold["eu.b2"]) // b2's reads would go at once if it were admitted
	go func() { _, err := book(context.Background(), u, n.sessions["eu.b2"].s); done <- err }()
	until(t, "the second assembly queued at the gate", func() bool { return books.Reflect().Waiting == 1 })
	assert.EqualValues(t, 1, gate.Waiting())
	assert.Zero(t, n.firstReads("eu.b2"), "the second assembly has read nothing")
	close(n.hold["eu.b1"])
	require.NoError(t, result(t, "the first", done))
	require.NoError(t, result(t, "the second", done))
	assert.Equal(t, 1, n.firstReads("eu.b2"), "it ran once the first was done")
	assert.EqualValues(t, 2, books.Assembled())
	f := books.Reflect()
	assert.EqualValues(t, 0, f.Waiting)
	assert.EqualValues(t, 1, f.Waits, "one assembly had to wait")
}

// A reader queued behind the gate whose context is done leaves at once with
// unavailable, retryable; the assembly holding the gate goes on and is served.
func TestAReaderQueuedAtTheGateLeavesWithItsOwnContext(t *testing.T) {
	n := newGateNode(t)
	books := NewActivityBooks(gateBudget)
	books.Gate = NewAssemblyGate(1)
	u := n.views(books)
	first := make(chan error, 1)
	go func() { _, err := book(context.Background(), u, n.sessions["eu.b1"].s); first <- err }()
	awaitBegan(t, n, "eu.b1")
	ctx, cancel := context.WithCancel(context.Background())
	queued := make(chan error, 1)
	go func() { _, err := book(ctx, u, n.sessions["eu.b2"].s); queued <- err }()
	until(t, "the second reader queued", func() bool { return books.Reflect().Waiting == 1 })
	cancel()
	err := result(t, "the queued reader", queued)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "unavailable: %v", err)
	assert.True(t, domain.IsRetryable(err))
	until(t, "the cancelled assembly left the queue", func() bool { return books.Reflect().Waiting == 0 })
	select {
	case err := <-first:
		t.Fatalf("the assembly holding the gate ended with the other reader's cancel: %v", err)
	default:
	}
	close(n.hold["eu.b1"])
	require.NoError(t, result(t, "the first", first))
}

// Of two readers sharing one assembly, the one whose context is done leaves
// with unavailable; the assembly is not cancelled and the other is served.
func TestOneReaderLeavingASharedFlightDoesNotCancelIt(t *testing.T) {
	n := newGateNode(t)
	books := NewActivityBooks(gateBudget)
	books.Gate = NewAssemblyGate(1)
	u := n.views(books)
	s := n.sessions["eu.b1"].s
	stays := make(chan error, 1)
	go func() { _, err := book(context.Background(), u, s); stays <- err }()
	awaitBegan(t, n, "eu.b1")
	ctx, cancel := context.WithCancel(context.Background())
	leaves := make(chan error, 1)
	go func() { _, err := book(ctx, u, s); leaves <- err }()
	until(t, "the second reader joined", func() bool { return books.waiting.Load() >= 1 })
	cancel()
	err := result(t, "the reader that left", leaves)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "unavailable: %v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.Zero(t, n.cancelled.Load(), "the assembly was not cancelled")
	close(n.hold["eu.b1"])
	require.NoError(t, result(t, "the reader that stayed", stays))
	assert.EqualValues(t, 1, books.Assembled())
	assert.Equal(t, 1, n.firstReads("eu.b1"))
}

// The last reader leaving cancels the assembly and gives the gate back: a
// reader of another oversized session queued behind it runs, and the next
// reader of the session starts a fresh assembly and is served.
func TestTheLastReaderLeavingCancelsTheAssemblyAndFreesTheGate(t *testing.T) {
	n := newGateNode(t)
	books := NewActivityBooks(gateBudget)
	gate := NewAssemblyGate(1)
	books.Gate = gate
	u := n.views(books)
	ctx, cancel := context.WithCancel(context.Background())
	left := make(chan error, 1)
	go func() { _, err := book(ctx, u, n.sessions["eu.b1"].s); left <- err }()
	awaitBegan(t, n, "eu.b1")
	close(n.hold["eu.b2"])
	other := make(chan error, 1)
	go func() { _, err := book(context.Background(), u, n.sessions["eu.b2"].s); other <- err }()
	until(t, "the other session queued", func() bool { return gate.Waiting() == 1 })
	cancel()
	err := result(t, "the reader that left", left)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "unavailable: %v", err)
	assert.True(t, domain.IsRetryable(err))
	require.NoError(t, result(t, "the other session, admitted once the gate was given back", other))
	until(t, "the assembly was cancelled", func() bool { return n.cancelled.Load() == 1 })
	// a reader of the cancelled session starts a fresh assembly
	close(n.hold["eu.b1"])
	fresh, err := book(context.Background(), u, n.sessions["eu.b1"].s)
	require.NoError(t, err)
	require.NotNil(t, fresh)
	assert.Equal(t, 2, n.firstReads("eu.b1"), "the cancelled assembly's read and the fresh one's")
	assert.EqualValues(t, 2, books.Assembled(), "the other session's and the fresh one")
	assert.EqualValues(t, 0, gate.Waiting())
	leave, err := gate.Enter(context.Background())
	require.NoError(t, err, "the gate is free")
	leave()
}

// A book that will be kept is never gated: a small session reads while the
// gate is held shut by an oversized assembly.
func TestAKeptBooksAssemblyIsNeverGated(t *testing.T) {
	n := newGateNode(t)
	books := NewActivityBooks(gateBudget)
	gate := NewAssemblyGate(1)
	books.Gate = gate
	u := n.views(books)
	first := make(chan error, 1)
	go func() { _, err := book(context.Background(), u, n.sessions["eu.b1"].s); first <- err }()
	awaitBegan(t, n, "eu.b1")
	b, err := book(context.Background(), u, n.sessions["eu.s1"].s)
	require.NoError(t, err)
	require.NotNil(t, b)
	assert.EqualValues(t, 0, gate.Waiting())
	assert.EqualValues(t, 0, gate.Waits(), "it never queued")
	assert.Equal(t, 1, books.Len(), "and it is kept")
	close(n.hold["eu.b1"])
	require.NoError(t, result(t, "the oversized one", first))
}

// The gate itself: one place, a second caller waits and is counted; its done
// context ends the wait as unavailable; a place given back admits the next.
func TestTheAssemblyGateAdmitsOneAtATime(t *testing.T) {
	g := NewAssemblyGate(1)
	leave, err := g.Enter(context.Background())
	require.NoError(t, err)
	entered := make(chan func(), 1)
	go func() {
		l, err := g.Enter(context.Background())
		assert.NoError(t, err)
		entered <- l
	}()
	until(t, "the second caller waiting", func() bool { return g.Waiting() == 1 })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = g.Enter(ctx)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable))
	assert.True(t, domain.IsRetryable(err))
	leave()
	second := result(t, "the second caller", entered)
	assert.EqualValues(t, 0, g.Waiting())
	assert.EqualValues(t, 2, g.Waits())
	second()
}

// An assembly that panics is no quieter for running on the flight's
// goroutine: every reader waiting on it panics in its own goroutine with the
// assembly's value and the stack taken where it was recovered (so the edge's
// recover logs it as it did when the reader assembled for itself), the gate's
// place is given back, and the next read of the session starts a new flight.
func TestAnAssemblyThatPanicsRaisesItInEveryReaderAndFreesTheGate(t *testing.T) {
	n := newGateNode(t)
	books := NewActivityBooks(gateBudget)
	gate := NewAssemblyGate(1)
	books.Gate = gate
	u := n.views(books)
	s := n.sessions["eu.b1"].s
	const readers = 3
	raised := make(chan any, readers)
	for range readers {
		go func() {
			defer func() {
				if p := recover(); p != nil {
					raised <- p
				}
			}()
			_, err := book(context.Background(), u, s)
			raised <- err
		}()
	}
	awaitBegan(t, n, "eu.b1")
	until(t, "every reader waits on the one flight", func() bool {
		books.mu.Lock()
		defer books.mu.Unlock()
		fl := books.flights[s.ID]
		return fl != nil && fl.refs == readers
	})
	n.panics.Store("eu.b1", true)
	close(n.hold["eu.b1"])
	for range readers {
		got := result(t, "a reader of the assembly that panicked", raised)
		err, isErr := got.(error)
		require.True(t, isErr, "the reader panicked with the flight's panic, not %#v", got)
		assert.Contains(t, err.Error(), "the ledger read of eu.b1 blew up", "the assembly's own value")
		assert.Contains(t, err.Error(), "session_activity_gate_test.go", "the stack where it was raised")
		assert.IsType(t, &flightPanic{}, got, "the flight's panic itself, not an answer made of it")
	}
	assert.Equal(t, 1, n.firstReads("eu.b1"), "one assembly")
	leave, err := gate.Enter(context.Background())
	require.NoError(t, err, "the gate's place was given back")
	leave()
	// the next read starts a new flight
	n.panics.Delete("eu.b1")
	fresh, err := book(context.Background(), u, s)
	require.NoError(t, err)
	require.NotNil(t, fresh)
	assert.Equal(t, 2, n.firstReads("eu.b1"), "the panicked assembly's read and the fresh one's")
}

// A read of view/activity of a graded session the guard walks (over the
// budget, never kept) walks its ledger once: the grades go into that walk, not
// into a second one over the book it made. What it serves is the reference's
// with the grades, and the causes count as they did (the guard's walk
// oversized, the grades' reads grades).
func TestAGradedReadOfAnOversizedSessionWalksItsLedgerOnce(t *testing.T) {
	n := newGateNode(t)
	close(n.hold["eu.b1"])
	s := n.sessions["eu.b1"].s
	v, th := 0.4, 0.7
	n.grades = []LedgerGrade{{Eval: "tone", Version: 1, FromPos: 1, ToPos: 3, Value: &v, Threshold: &th, ID: "g1"}}
	books := NewActivityBooks(gateBudget)
	u := n.views(books)
	ctx := context.Background()
	want, err := n.booksNode.views(nil).Activity(ctx, booksOps(s), ActivityViewQuery{})
	require.NoError(t, err)
	for i := 1; i <= 3; i++ {
		got, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{})
		require.NoError(t, err)
		require.JSONEq(t, jsonOfAny(want.Activities), jsonOfAny(got.Activities), "the reference's, with the grades")
		assert.Equal(t, want.Total, got.Total)
		assert.Equal(t, refServed(telemetry.BooksCauseGrades), got.Served)
		assert.EqualValues(t, i, books.falls.walks.Load(), "one walk of the ledger a read")
		assert.Zero(t, books.Len(), "not kept")
	}
	assert.Equal(t, domain.NodeBookReference{Oversized: 3, Grades: 3}, books.Reflect().Reference, "the causes, as with two walks")
	// the ledger's view of the same session is the guard's, as before
	l, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, refServed(telemetry.BooksCauseOversized), l.Served)
	assert.EqualValues(t, 4, books.falls.walks.Load(), "a read of the ledger without grades walks once")
}
