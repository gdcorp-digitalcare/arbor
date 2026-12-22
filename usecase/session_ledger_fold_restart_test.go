package usecase

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A kept book's fold that cannot go on from its head folds again from the
// first row (restarted), and the books count it (Restarts on the node's
// reflection): a whole re-fold is never silent. A cold book is not one.

// growWrite appends a turn of back's as one write (its last row the write's
// end); open leaves the write's end off (a read during an open write).
func (b *booksNode) growWrite(id string, open bool) {
	b.grow(id)
	b.mu.Lock()
	defer b.mu.Unlock()
	x := b.sessions[id]
	x.rows[len(x.rows)-1].ForkPoint = !open
}

// keptEntry is the session's kept book, changed by edit under the books'
// lock (the test's seam on what the books keep).
func keptEntry(t *testing.T, books *ActivityBooks, id string, edit func(*bookEntry)) {
	t.Helper()
	books.mu.Lock()
	defer books.mu.Unlock()
	e := books.entries[id]
	require.NotNil(t, e, "the session's book is kept")
	edit(e)
}

// readAndCompare reads view/ledger through u and through a node with no
// books (the reference's path), and asserts the rows and turns are equal.
func readAndCompare(t *testing.T, node *booksNode, u SessionViews, s domain.Session) {
	t.Helper()
	ctx := context.Background()
	got, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	want, err := node.views(nil).Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	wb, _ := json.Marshal(want.Rows)
	gb, _ := json.Marshal(got.Rows)
	require.JSONEq(t, string(wb), string(gb), "the served rows are the reference's")
	assert.Equal(t, want.Turns, got.Turns)
}

// The books' own path never restarts a fold: a cold read, writes that end,
// a read during an open write (its rows in the book's layer), the write's
// end after it, an eviction (cold again), the actors moving at one head.
func TestTheBooksOwnPathNeverRestartsAFold(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	readAndCompare(t, node, u, s) // cold: not a restart
	node.growWrite("eu.s1", false)
	readAndCompare(t, node, u, s)
	node.growWrite("eu.s1", true) // rows past the last write's end: the book's layer
	readAndCompare(t, node, u, s)
	node.growWrite("eu.s1", false) // a write's end past them: the fold goes on through both
	readAndCompare(t, node, u, s)
	node.mu.Lock()
	node.sessions["eu.s1"].agents[0].Status = domain.AgentParked // the print moves at one head
	node.mu.Unlock()
	readAndCompare(t, node, u, s)
	books.Forget("eu.s1") // cold again
	node.growWrite("eu.s1", false)
	readAndCompare(t, node, u, s)
	assert.GreaterOrEqual(t, books.Assembled(), int64(6))
	assert.Zero(t, books.Reflect().Restarts, "no fold restarted")
	assert.Equal(t, domain.NodeBookRebuilds{}, books.Reflect().Rebuilds, "nor the walk's walked again from the first row")
	assert.Equal(t, domain.NodeBookReference{OpenWrite: 1}, books.Reflect().Reference, "the read inside the open write alone the reference's")
}

// Condition one (restarted: the fold's head is not a write's end in the new
// rows): the kept rows and the session's say the fold's head row ends no
// write (a row changed after it was folded, which the books' own path never
// sees: a read sees whole writes, and a row never changes once read). The
// fold starts over, the books count it, and the rows served are the
// reference's.
func TestAFoldWhoseHeadIsNoWriteEndRestarts(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	readAndCompare(t, node, u, s)
	var head int64
	keptEntry(t, books, "eu.s1", func(e *bookEntry) {
		head = e.fold.head
		require.NotZero(t, head, "the fold holds a write's end")
		rows := append([]domain.LedgerEntry(nil), e.rows...)
		for i := range rows {
			if rows[i].Pos == head {
				rows[i].ForkPoint = false
			}
		}
		e.rows = rows
	})
	node.mu.Lock() // the session's rows as the kept book's
	for i := range node.sessions["eu.s1"].rows {
		if r := &node.sessions["eu.s1"].rows[i]; r.Pos == head {
			r.ForkPoint = false
		}
	}
	node.mu.Unlock()
	node.growWrite("eu.s1", false)
	readAndCompare(t, node, u, s)
	assert.Equal(t, int64(1), books.Reflect().Restarts, "the fold started over, counted")
	node.growWrite("eu.s1", false)
	readAndCompare(t, node, u, s)
	assert.Equal(t, int64(1), books.Reflect().Restarts, "the new fold goes on from its head")
}

// Condition two (restarted: the kept book has no fold, a book of the
// reference's): its rows are folded again from the first, counted.
func TestAKeptBookWithNoFoldRestarts(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	readAndCompare(t, node, u, s)
	keptEntry(t, books, "eu.s1", func(e *bookEntry) { e.fold = nil })
	node.growWrite("eu.s1", false)
	readAndCompare(t, node, u, s)
	assert.Equal(t, int64(1), books.Reflect().Restarts)
}
