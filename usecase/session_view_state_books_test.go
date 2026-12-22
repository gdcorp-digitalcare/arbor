package usecase

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The state print through the views and the books (decision 9): what moves
// it with no ledger row, what a forward read then sends, the floor's held
// print, a cursor with no print, and at_least.

func activityOf(as []Activity, id string) *Activity {
	for i := range as {
		if as[i].ID == id {
			return &as[i]
		}
	}
	return nil
}

func judgedIn(a *Activity) int {
	n := 0
	for _, act := range a.Acts {
		if act.Kind == ActJudged {
			n++
		}
	}
	return n
}

// A grade arriving with no ledger row moves the state, on both views; the
// forward read from the cursor the page held then sends the activity with
// its judged act, as the whole read has it.
func TestAGradeWithNoRowMovesTheState(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	u := node.views(NewActivityBooks(0))
	ctx, c := context.Background(), booksOps(s)
	first, err := u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)
	ledger, err := u.Ledger(ctx, c, LedgerViewQuery{})
	require.NoError(t, err)
	require.Equal(t, first.Newer, ledger.Newer, "one cursor for both views of one session")

	v := 0.9
	node.mu.Lock()
	node.grades = []LedgerGrade{{Eval: "tone", Version: 1, Actors: []string{"back-1"}, FromPos: 6, ToPos: 7, Value: &v, ID: "g1", At: time.Date(2026, 11, 10, 9, 5, 0, 0, time.UTC)}}
	node.mu.Unlock()

	at := first.Newer.After
	fwd, err := u.Activity(ctx, c, ActivityViewQuery{After: &at, State: first.Newer.State})
	require.NoError(t, err)
	require.NotEqual(t, first.Newer.State, fwd.Newer.State, "the grade moved the state")
	assert.Equal(t, first.Newer.State[:stateOverlayLen], fwd.Newer.State[:stateOverlayLen], "the grades' half alone")
	whole, err := u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)
	sent := activityOf(fwd.Activities, "back-1:1")
	require.NotNil(t, sent, "the activity the grade judged is sent again")
	assert.Equal(t, 1, judgedIn(sent))
	assert.Equal(t, *activityOf(whole.Activities, "back-1:1"), *sent)
	assert.Nil(t, activityOf(fwd.Activities, "front-1:1"), "and nothing the grade did not touch")

	lf, err := u.Ledger(ctx, c, LedgerViewQuery{After: &at, State: ledger.Newer.State})
	require.NoError(t, err)
	assert.Equal(t, fwd.Newer, lf.Newer, "the ledger's cursor moved with it")
	assert.Empty(t, lf.Rows, "the ledger serves its grades whole: no row for the grades' half")
	assert.Len(t, lf.Grades, 1)

	again, err := u.Activity(ctx, c, ActivityViewQuery{After: &at, State: fwd.Newer.State})
	require.NoError(t, err)
	assert.Empty(t, again.Activities, "from the moved state: nothing")
}

// A lease that lapses with no event: the next read's state differs (the
// print holds receiving as of the read's instant), and the forward read
// sends the actor's last activity again, no longer running.
func TestALapsedLeaseMovesTheState(t *testing.T) {
	clk := &drivenClock{t: time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)}
	node := &booksNode{clk: clk}
	s := node.add("eu.s1")
	until := clk.Now().Add(30 * time.Second)
	node.mu.Lock()
	back := &node.sessions["eu.s1"].agents[1]
	back.Epoch, back.FinalEpoch, back.LeaseHolder, back.LeaseExpiresAt = 2, 1, "node-1", &until
	node.mu.Unlock()
	u := node.views(NewActivityBooks(0))
	ctx, c := context.Background(), booksOps(s)
	first, err := u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)
	require.Equal(t, OutcomeRunning, activityOf(first.Activities, "back-1:1").Outcome, "claimed: back's last activity is running")

	clk.advance(31 * time.Second)
	at := first.Newer.After
	v, err := u.Activity(ctx, c, ActivityViewQuery{After: &at, State: first.Newer.State})
	require.NoError(t, err)
	assert.NotEqual(t, first.Newer.State, v.Newer.State, "the lease lapsed: the state moved")
	assert.Equal(t, first.Newer.After, v.Newer.After, "with no row")
	sent := activityOf(v.Activities, "back-1:1")
	require.NotNil(t, sent, "back's last activity is sent again")
	assert.NotEqual(t, OutcomeRunning, sent.Outcome)
	whole, err := u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, whole.Activities, applyForward(first.Activities, v.Activities), "the page applied is the whole read")

	ledger, err := u.Ledger(ctx, c, LedgerViewQuery{After: &at, State: first.Newer.State})
	require.NoError(t, err)
	assert.Equal(t, v.Newer, ledger.Newer)
	var turn *LedgerTurn
	for i := range ledger.Turns {
		if ledger.Turns[i].Agent == "back-1" {
			turn = &ledger.Turns[i]
		}
	}
	require.NotNil(t, turn, "the ledger sends back's newest turn again")
	assert.NotEqual(t, OutcomeRunning, turn.Outcome)
}

// A cursor with no state: the read cannot know what overlay the page holds,
// so it sends what the overlay touches (each actor's last activity, every
// held call's and park's rows); with the state the page was served, nothing.
func TestAForwardReadWithNoStateSendsTheOverlay(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	u := node.views(NewActivityBooks(0))
	ctx, c := context.Background(), booksOps(s)
	first, err := u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)
	at := first.Newer.After
	bare, err := u.Activity(ctx, c, ActivityViewQuery{After: &at})
	require.NoError(t, err)
	assert.Equal(t, first.Activities, bare.Activities, "each actor's last: here, every activity")
	assert.Equal(t, first.Newer, bare.Newer)
	held, err := u.Activity(ctx, c, ActivityViewQuery{After: &at, State: first.Newer.State})
	require.NoError(t, err)
	assert.Empty(t, held.Activities)
	_, err = u.Activity(ctx, c, ActivityViewQuery{State: first.Newer.State})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a state with no after: %v", err)
	_, err = u.Ledger(ctx, c, LedgerViewQuery{State: first.Newer.State})
	assert.True(t, domain.HasCode(err, "req.invalid"), "the same on the ledger: %v", err)
}

// at_least: a position past the held book's head and at or below the
// session's head (its snapshot, read before the books) is served a book
// assembled at once, despite the floor; at or below the book's head, or
// past the session's, the book in hand; the same position twice inside the
// new hold assembles once.
func TestAtLeastPassesTheFloorForTheCallersOwnWrite(t *testing.T) {
	node, s := slowNode(50 * time.Millisecond)
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx, c := context.Background(), booksOps(s)
	first, err := u.Ledger(ctx, c, LedgerViewQuery{})
	require.NoError(t, err)
	require.EqualValues(t, 1, books.Assembled())
	head := first.Newer.After

	node.grow("eu.s1") // the caller's own write: its message at head+1
	own := head + 1
	held, err := u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)
	assert.EqualValues(t, 1, books.Assembled(), "without at_least: the floor holds")
	assert.Equal(t, head, held.Newer.After)

	behind := own
	v, err := u.Activity(ctx, c, ActivityViewQuery{AtLeast: &behind})
	require.NoError(t, err)
	assert.EqualValues(t, 2, books.Assembled(), "the book was behind the caller's write: assembled at once")
	assert.Equal(t, head+3, v.Newer.After)
	require.NotNil(t, activityOf(v.Activities, "back-1:2"), "the caller's act is there")
	assert.NotEqual(t, first.Newer.State, v.Newer.State)

	for i := 0; i < 2; i++ {
		_, err = u.Ledger(ctx, c, LedgerViewQuery{AtLeast: &behind})
		require.NoError(t, err)
		at := head
		_, err = u.Activity(ctx, c, ActivityViewQuery{After: &at, State: v.Newer.State, AtLeast: &behind})
		require.NoError(t, err)
	}
	assert.EqualValues(t, 2, books.Assembled(), "the same position again inside the new hold: the book in hand")

	node.grow("eu.s1")
	past := head + 1000
	l, err := u.Ledger(ctx, c, LedgerViewQuery{AtLeast: &past})
	require.NoError(t, err, "a position past the session's head is no error")
	assert.EqualValues(t, 2, books.Assembled(), "and no reason to assemble: the book in hand")
	assert.Equal(t, head+3, l.Newer.After)
	at := head + 3
	l, err = u.Ledger(ctx, c, LedgerViewQuery{AtLeast: &at})
	require.NoError(t, err)
	assert.EqualValues(t, 2, books.Assembled(), "a position the book holds: the book in hand")

	neg := int64(-1)
	_, err = u.Ledger(ctx, c, LedgerViewQuery{AtLeast: &neg})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	node.clk.advance(2 * time.Second)
	l, err = u.Ledger(ctx, c, LedgerViewQuery{})
	require.NoError(t, err)
	assert.EqualValues(t, 3, books.Assembled(), "past the hold the floor's own rule")
	assert.Equal(t, head+6, l.Newer.After)
}

// The ledger is read after the session, so its rows may run past the head
// the session's snapshot (the state the view is overlaid with) was read
// at. The cursor names that head, never past it, so the rows past it come
// again with the state they belong to (what makes a held call whose result
// committed between the two reads, shown held by the older state, come
// again done): here back's turn past the snapshot is read again.
func TestTheCursorNeverPassesTheSnapshotsHead(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	node.grow("eu.s1")
	node.lag = 3 // back's new turn committed after the session was read
	u := node.views(NewActivityBooks(0))
	ctx, c := context.Background(), booksOps(s)
	first, err := u.Ledger(ctx, c, LedgerViewQuery{})
	require.NoError(t, err)
	assert.EqualValues(t, 7, first.Newer.After, "the snapshot's head, not the last row in hand (10)")
	act, err := u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)
	assert.EqualValues(t, 7, act.Newer.After)

	node.mu.Lock()
	node.lag = 0
	node.mu.Unlock()
	at := first.Newer.After
	fwd, err := u.Ledger(ctx, c, LedgerViewQuery{After: &at, State: first.Newer.State})
	require.NoError(t, err)
	assert.Equal(t, []int64{10}, ledgerPositions(fwd.Rows), "the row past the snapshot comes again")
	assert.EqualValues(t, 10, fwd.Newer.After)
}

func ledgerPositions(rows []LedgerRow) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.Pos)
	}
	return out
}

// A grade can be removed (the quality module's DeleteEval takes every grade
// of the eval with it): the forward read from the cursor the page held
// then sends the activity that held the judged act again, without it, and
// the page with the read applied is the whole read.
func TestARemovedGradeLeavesThePage(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	u := node.views(NewActivityBooks(0))
	ctx, c := context.Background(), booksOps(s)
	v := 0.9
	node.mu.Lock()
	node.grades = []LedgerGrade{{Eval: "tone", Version: 1, Actors: []string{"back-1"}, FromPos: 6, ToPos: 7, Value: &v, ID: "g1", At: time.Date(2026, 11, 10, 9, 5, 0, 0, time.UTC)}}
	node.mu.Unlock()
	first, err := u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)
	require.Equal(t, 1, judgedIn(activityOf(first.Activities, "back-1:1")))

	node.mu.Lock()
	node.grades = nil // the eval deleted
	node.mu.Unlock()
	at := first.Newer.After
	fwd, err := u.Activity(ctx, c, ActivityViewQuery{After: &at, State: first.Newer.State})
	require.NoError(t, err)
	require.NotEqual(t, first.Newer.State, fwd.Newer.State, "the removal moved the state")
	whole, err := u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)
	sent := activityOf(fwd.Activities, "back-1:1")
	require.NotNil(t, sent, "the activity that held the judged act is sent again")
	assert.Zero(t, judgedIn(sent))
	assert.Equal(t, whole.Activities, applyForward(first.Activities, fwd.Activities), "the page applied is the whole read")
}

// A grade replaced (PutGrade on its key, a new time) and another added in
// one interval: the forward read's page applied is still the whole read.
func TestAReplacedGradeAndAnAddedOneLeaveThePageWhole(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	u := node.views(NewActivityBooks(0))
	ctx, c := context.Background(), booksOps(s)
	v, w := 0.9, 0.2
	t0 := time.Date(2026, 11, 10, 9, 5, 0, 0, time.UTC)
	node.mu.Lock()
	node.grades = []LedgerGrade{{Eval: "tone", Version: 1, Actors: []string{"back-1"}, FromPos: 6, ToPos: 7, Value: &v, ID: "g1", At: t0}}
	node.mu.Unlock()
	first, err := u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)

	node.mu.Lock()
	node.grades = []LedgerGrade{{Eval: "tone", Version: 1, Actors: []string{"front-1"}, FromPos: 1, ToPos: 4, Value: &w, ID: "g1", At: t0.Add(time.Minute)}}
	node.mu.Unlock()
	at := first.Newer.After
	fwd, err := u.Activity(ctx, c, ActivityViewQuery{After: &at, State: first.Newer.State})
	require.NoError(t, err)
	whole, err := u.Activity(ctx, c, ActivityViewQuery{})
	require.NoError(t, err)
	require.Equal(t, 1, judgedIn(activityOf(whole.Activities, "front-1:1")), "the replaced grade judges front's turn now")
	assert.Equal(t, whole.Activities, applyForward(first.Activities, fwd.Activities))
}
