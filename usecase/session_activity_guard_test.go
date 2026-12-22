package usecase

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The books' guard (docs/2026-11-13-design-activity-assembler.md §9, step 4): a
// session whose book with the walk's state kept would be over the whole
// budget is assembled by the reference's walk over the Ledger's rows' fold,
// decided before either fold is advanced; the walk's fold is not built (or,
// for a session that grew past the boundary, its state is dropped), the
// book is kept by the reference's own estimate, and each such assembly is
// counted as reference.oversized. The budget here puts the boundary at a
// few hundred rows.

// guardSession is the fixture's session grown by writes to some 300 rows
// (each write's last row its end).
func guardSession(node *booksNode, id string, writes int) domain.Session {
	s := node.add(id)
	for i := 0; i < writes; i++ {
		node.growWrite(id, false)
	}
	return s
}

// rowsOf is the session's rows as the node holds them.
func (b *booksNode) rowsOf(id string) []domain.LedgerEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]domain.LedgerEntry(nil), b.sessions[id].rows...)
}

// keptWalk is the kept book's estimate and its walk's fold: whether it has
// a walk's state, and its counts.
func keptWalk(t *testing.T, books *ActivityBooks, id string) (bytes int64, built bool, st walkStats) {
	t.Helper()
	var w *walkFold
	keptEntry(t, books, id, func(e *bookEntry) {
		bytes = e.bytes
		w = &e.fold.walk
	})
	w.mu.Lock()
	built = w.m != nil
	w.mu.Unlock()
	return bytes, built, w.stats()
}

// Just under the boundary: the walk folded and the book kept by its own
// estimate, counted as before the guard; just over it (a fresh node): the
// reference's walk, the walk's fold never built, the book kept by the
// reference's estimate, reference.oversized counted. Both serve the
// reference's views.
func TestTheGuardAtTheBoundary(t *testing.T) {
	const writes = 90
	under := &booksNode{}
	s := guardSession(under, "eu.s1", writes)
	rows := under.rowsOf("eu.s1")
	require.Greater(t, len(rows), 250, "a few hundred rows")
	budget := under.foldedBytes("eu.s1") // the book just fits: put keeps a book at its budget
	books := NewActivityBooks(budget)
	u := under.views(books)
	activityAndLedgerEqual(t, under, u, s)
	bytes, built, st := keptWalk(t, books, "eu.s1")
	assert.Equal(t, budget, bytes, "kept by the walk's estimate")
	assert.True(t, built, "the walk folded")
	assert.Equal(t, 1, st.served)
	assert.Equal(t, &domain.NodeBooks{Held: 1, Bytes: budget, Budget: budget}, books.Reflect(), "counted as before the guard")

	// a session known to be dense (its note: what the walk's fold counted a row
	// at) over the budget by that count: the reference's walk, the guard's book
	// just fitting
	over := &booksNode{}
	s = guardSession(over, "eu.s1", writes+30)
	books = over.guardedBooks("eu.s1")
	budget = books.budget
	require.Greater(t, over.foldedBytes("eu.s1"), budget, "the walk's fold would be over it")
	u = over.views(books)
	activityAndLedgerEqual(t, over, u, s)
	bytes, built, st = keptWalk(t, books, "eu.s1")
	assert.Equal(t, over.guardedBytes("eu.s1"), bytes, "kept by the reference's estimate")
	assert.False(t, built, "the walk's fold is not built")
	assert.Equal(t, walkStats{}, st, "nothing served, walked or settled by the walk's fold")
	assert.EqualValues(t, 1, books.Assembled())
	assert.Equal(t, &domain.NodeBooks{Held: 1, Bytes: bytes, Budget: budget, Reference: domain.NodeBookReference{Oversized: 1}}, books.Reflect())
}

// A session the rows alone do not show to be dense: the guard lets it through
// (the rows' counts are under the budget), the count of what the walk kept
// finds the book over it, and it is handled: the walk's state is let go, the
// book served and not kept; the session is noted, and every assembly after is
// the guard's, kept by the reference's estimate.
func TestADenseSessionTheRowsDoNotShowIsHandledOnce(t *testing.T) {
	node := &booksNode{}
	s := guardSession(node, "eu.s1", 120)
	budget := node.guardedBytes("eu.s1") + 20<<10 // room for the next write's rows
	require.Less(t, node.expectedBytes("eu.s1"), budget, "the guard cannot tell from the rows")
	require.Greater(t, node.foldedBytes("eu.s1"), budget, "the count says the walk's fold is over it")
	books := NewActivityBooks(budget)
	u := node.views(books)
	_, err := u.Activity(context.Background(), booksOps(s), ActivityViewQuery{})
	require.NoError(t, err)
	assert.EqualValues(t, 1, books.Assembled(), "one assembly, at that head")
	f := books.Reflect()
	assert.EqualValues(t, 1, f.Oversized, "over the budget by the count: served, not kept")
	assert.Equal(t, 0, f.Held)
	assert.Equal(t, domain.NodeBookReference{}, f.Reference, "the fold's own book: no guard's yet")
	node.growWrite("eu.s1", false)
	activityAndLedgerEqual(t, node, u, s)
	bytes, built, st := keptWalk(t, books, "eu.s1")
	assert.False(t, built)
	assert.Equal(t, walkStats{}, st)
	assert.Equal(t, node.guardedBytes("eu.s1"), bytes)
	assert.EqualValues(t, 1, books.Reflect().Reference.Oversized, "the guard's from the note")
}

// The notes are bounded, and a dense session gets its note all the same: on
// a node whose notes are at the bound (it has seen that many sessions), a
// session the count finds over the budget is still noted, another's note
// making room, so it is let through once and guarded at its second head,
// not walked by the fold at every head.
func TestADenseSessionIsNotedOnANodeWhoseNotesAreFull(t *testing.T) {
	node := &booksNode{}
	s := guardSession(node, "eu.s1", 120)
	budget := node.guardedBytes("eu.s1") + 20<<10
	require.Less(t, node.expectedBytes("eu.s1"), budget, "the guard cannot tell from the rows")
	require.Greater(t, node.foldedBytes("eu.s1"), budget, "the count says the walk's fold is over it")
	books := NewActivityBooks(budget)
	for i := range bookHintsMax {
		books.hints[fmt.Sprintf("eu.other-%d", i)] = rowHint{perRow: 1}
	}
	u := node.views(books)
	_, err := u.Activity(context.Background(), booksOps(s), ActivityViewQuery{})
	require.NoError(t, err)
	require.EqualValues(t, 1, books.Reflect().Oversized, "let through once: served, not kept")
	assert.Positive(t, books.hint("eu.s1", s.CreatedAt), "noted though the notes were full")
	assert.LessOrEqual(t, len(books.hints), bookHintsMax, "and the notes stay bounded")
	node.growWrite("eu.s1", false)
	activityAndLedgerEqual(t, node, u, s)
	_, built, _ := keptWalk(t, books, "eu.s1")
	assert.False(t, built, "no walk's fold at the second head")
	assert.EqualValues(t, 1, books.Reflect().Reference.Oversized, "the guard's, from the note")
}

// A session far under the budget leaves no note: its note would decide
// nothing, and the notes are for the sessions near or over it.
func TestASmallSessionLeavesNoNote(t *testing.T) {
	node := &booksNode{}
	s := guardSession(node, "eu.s1", 20)
	books := NewActivityBooks(node.foldedBytes("eu.s1") * 4)
	u := node.views(books)
	_, err := u.Activity(context.Background(), booksOps(s), ActivityViewQuery{})
	require.NoError(t, err)
	assert.Zero(t, books.hint("eu.s1", s.CreatedAt))
	assert.Empty(t, books.hints)
}

// A session growing across the boundary while the node runs: folded below
// it; at the write that takes it past, the walk's state is dropped and the
// book is the reference's, at the new head (nothing stale); every later
// assembly the same, each counted.
func TestASessionGrowingPastTheBoundary(t *testing.T) {
	node := &booksNode{}
	s := guardSession(node, "eu.s1", 90)
	budget := node.foldedBytes("eu.s1")
	books := NewActivityBooks(budget)
	u := node.views(books)
	activityAndLedgerEqual(t, node, u, s)
	_, built, st := keptWalk(t, books, "eu.s1")
	require.True(t, built)
	require.Equal(t, 1, st.served)

	for i := 1; i <= 2; i++ {
		node.growWrite("eu.s1", false)
		activityAndLedgerEqual(t, node, u, s)
		bytes, built, st := keptWalk(t, books, "eu.s1")
		assert.False(t, built, "the walk's state dropped")
		assert.Equal(t, 1, st.served, "the walk's fold served nothing past the boundary")
		assert.Equal(t, node.guardedBytes("eu.s1"), bytes)
		assert.Equal(t, &domain.NodeBooks{Held: 1, Bytes: bytes, Budget: budget, Reference: domain.NodeBookReference{Oversized: int64(i)}}, books.Reflect())
		assert.EqualValues(t, 1+i, books.Assembled(), "once per head")
	}
}
