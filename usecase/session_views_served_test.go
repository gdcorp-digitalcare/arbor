package usecase

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// S25: view/ledger and view/activity say which path served the read
// (ViewServed), on a whole read, a forward read and the Ledger's pages,
// from the same call that counts the fallback (walkFalls.count). Each cause
// is driven by the drivers of session_activity_falls_test.go.

// foldServed is a read the fold served.
var foldServed = ViewServed{By: ServedByFold}

func refServed(cause string) ViewServed { return ViewServed{By: ServedByReference, Cause: cause} }

// wholeReads reads both views whole and returns them.
func wholeReads(t *testing.T, u SessionViews, s domain.Session) (SessionLedgerView, SessionActivityView) {
	t.Helper()
	ctx := context.Background()
	l, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	a, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{})
	require.NoError(t, err)
	return l, a
}

// forwardReads reads both views forward from the newest pages l and a.
func forwardReads(t *testing.T, u SessionViews, s domain.Session, l SessionLedgerView, a SessionActivityView) (SessionLedgerView, SessionActivityView) {
	t.Helper()
	ctx := context.Background()
	require.NotNil(t, l.Newer)
	require.NotNil(t, a.Newer)
	la, aa := l.Newer.After, a.Newer.After
	lf, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{After: &la, State: l.Newer.State})
	require.NoError(t, err)
	af, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{After: &aa, State: a.Newer.State})
	require.NoError(t, err)
	return lf, af
}

// assertServed asserts what a forward read past the change, then a whole
// read, say, on both views.
func assertServed(t *testing.T, u SessionViews, s domain.Session, l0 SessionLedgerView, a0 SessionActivityView, ledger, activity ViewServed, what string) {
	t.Helper()
	lf, af := forwardReads(t, u, s, l0, a0)
	assert.Equal(t, ledger, lf.Served, "view/ledger forward: %s", what)
	assert.Equal(t, activity, af.Served, "view/activity forward: %s", what)
	l, a := wholeReads(t, u, s)
	assert.Equal(t, ledger, l.Served, "view/ledger whole: %s", what)
	assert.Equal(t, activity, a.Served, "view/activity whole: %s", what)
}

// The one list: every cause has its telemetry name (the set the node's
// metrics count, exactly), its own counter, and count increments that
// counter alone, reflected once on the node's books; a rebuild is served
// by the fold, any other cause by the reference, named.
func TestEveryBookCauseIsCountedAndServed(t *testing.T) {
	want := map[string]bool{telemetry.BooksCauseLate: true, telemetry.BooksCauseInconsistent: true, telemetry.BooksCauseOpenWrite: true,
		telemetry.BooksCauseOlderHead: true, telemetry.BooksCauseBroken: true, telemetry.BooksCauseFiltered: true, telemetry.BooksCauseGrades: true,
		telemetry.BooksCauseGradesNoJudge: true, telemetry.BooksCauseGradesNotPlaced: true, telemetry.BooksCauseOversized: true}
	names := map[string]bool{}
	books := NewActivityBooks(0)
	f := &books.falls
	counters := map[any]bool{}
	for c := bookCause(0); c < bookCauses; c++ {
		n := c.name()
		require.NotEmpty(t, n, "cause %d has a name", c)
		require.False(t, names[n], "%s named once", n)
		names[n] = true
		require.NotNil(t, f.of(c), "%s has a counter", n)
		require.False(t, counters[f.of(c)], "%s its own counter", n)
		counters[f.of(c)] = true
		before := f.of(c).Load()
		got := f.count(c)
		assert.Equal(t, before+1, f.of(c).Load())
		if c.rebuild() {
			assert.Equal(t, foldServed, got, "%s: a rebuild is the fold's path", n)
		} else {
			assert.Equal(t, refServed(n), got, n)
		}
	}
	assert.Equal(t, want, names, "the served causes are the counted causes")
	r := books.Reflect()
	assert.Equal(t, domain.NodeBookRebuilds{Late: 1, Inconsistent: 1}, r.Rebuilds, "each cause reflected once")
	assert.Equal(t, domain.NodeBookReference{OpenWrite: 1, OlderHead: 1, Broken: 1, Filtered: 1, Grades: 1, GradesNoJudge: 1, GradesNotPlaced: 1, Oversized: 1}, r.Reference)
	var nilFalls *walkFalls
	assert.Equal(t, refServed(telemetry.BooksCauseFiltered), nilFalls.count(bookFiltered), "no books: served, counted nowhere")
}

// A cold first read is the fold's (its first walk from empty, no
// fallback), a warm read at the same head and a read after a write too, on
// every page of the Ledger.
func TestAPlainReadIsServedByTheFold(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	for i := 0; i < 3; i++ {
		node.growWrite("eu.s1", false)
	}
	books := NewActivityBooks(0)
	u := node.views(books)
	l, a := wholeReads(t, u, s)
	assert.Equal(t, foldServed, l.Served, "cold")
	assert.Equal(t, foldServed, a.Served, "cold")
	l2, a2 := wholeReads(t, u, s)
	assert.Equal(t, foldServed, l2.Served, "warm")
	assert.Equal(t, foldServed, a2.Served, "warm")
	node.growWrite("eu.s1", false)
	assertServed(t, u, s, l, a, foldServed, foldServed, "a write past the book")
	ctx := context.Background()
	before, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{BeforeStep: 2, Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, foldServed, before.Served, "before_step")
	one := int64(1)
	around, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{AroundStep: &one, Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, foldServed, around.Served, "around_step")
	r := books.Reflect()
	assert.Equal(t, domain.NodeBookRebuilds{}, r.Rebuilds)
	assert.Equal(t, domain.NodeBookReference{}, r.Reference)
}

// late and inconsistent walk the fold again once: still the fold's path,
// and the read that rebuilt says so.
func TestARebuildIsServedByTheFold(t *testing.T) {
	t.Run("late", func(t *testing.T) {
		node := &booksNode{}
		s := node.add("eu.s1")
		u := node.views(NewActivityBooks(0))
		node.growWrite("eu.s1", false)
		l0, a0 := wholeReads(t, u, s)
		raw, _ := json.Marshal(map[string]any{"role": "host", "module": domain.HTTPModule, "exchange": "x-late", "method": "GET", "path": "/a", "ms": 3})
		node.appendWrite("eu.s1", domain.LedgerEntry{Entry: domain.EntryEvent, Kind: httpExchangeEvent, FromAgent: "back-1", Payload: raw})
		assertServed(t, u, s, l0, a0, foldServed, foldServed, "late")
		assert.Equal(t, domain.NodeBookRebuilds{Late: 1}, u.Books.Reflect().Rebuilds)
	})
	t.Run("inconsistent", func(t *testing.T) {
		node := &booksNode{}
		s := node.add("eu.s1")
		u := node.views(NewActivityBooks(0))
		node.growWrite("eu.s1", false)
		l0, a0 := wholeReads(t, u, s)
		node.mu.Lock()
		x := node.sessions["eu.s1"]
		at := x.rows[len(x.rows)-1].At
		x.agents[1].ClosedPos, x.agents[1].ClosedAt, x.agents[1].Status = x.rows[len(x.rows)-1].Pos, &at, domain.AgentClosed
		node.mu.Unlock()
		assertServed(t, u, s, l0, a0, foldServed, foldServed, "inconsistent")
		assert.Equal(t, domain.NodeBookRebuilds{Inconsistent: 1}, u.Books.Reflect().Rebuilds)
	})
}

// open_write: a read inside a write is the reference's, named; the
// write's end after it the fold's again.
func TestAnOpenWriteIsServedByTheReference(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	u := node.views(NewActivityBooks(0))
	l0, a0 := wholeReads(t, u, s)
	node.growWrite("eu.s1", true)
	want := refServed(telemetry.BooksCauseOpenWrite)
	assertServed(t, u, s, l0, a0, want, want, "open_write")
	l1, a1 := wholeReads(t, u, s)
	node.growWrite("eu.s1", false)
	assertServed(t, u, s, l1, a1, foldServed, foldServed, "the write ended")
}

// broken: every later read the reference's, named.
func TestAStepRowWithNoStepIsServedByTheReference(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	u := node.views(NewActivityBooks(0))
	l0, a0 := wholeReads(t, u, s)
	node.appendWrite("eu.s1",
		domain.LedgerEntry{Entry: "message", Kind: "handoff", FromAgent: "front-1", ToAgent: "back-1", Payload: json.RawMessage(`{"text":"odd"}`)},
		domain.LedgerEntry{Entry: domain.EntryStep, FromAgent: "back-1"})
	want := refServed(telemetry.BooksCauseBroken)
	assertServed(t, u, s, l0, a0, want, want, "broken")
	l1, a1 := wholeReads(t, u, s)
	node.growWrite("eu.s1", false)
	assertServed(t, u, s, l1, a1, want, want, "every later read")
}

// older_head: the books' path never asks one; the book of a fold asked
// at an older head says it.
func TestAnOlderHeadIsServedByTheReference(t *testing.T) {
	in := capturedNamed(t, "approval")
	ends := writeEnds(in.rows)
	require.Greater(t, len(ends), 2)
	fold := testFold()
	r := in.opsRead(in.agents, in.stuck, in.now)
	old := in.rows[:ends[1]+1]
	v1, l1, _ := fold.advance(r, old)
	newer := in.rows[:ends[2]+1]
	v2, l2, _ := fold.advance(r, newer)
	assert.Equal(t, foldServed, r.assembledOver(newer, v2, l2).book.served)
	assert.Equal(t, refServed(telemetry.BooksCauseOlderHead), r.assembledOver(old, v1, l1).book.served)
}

// filtered: a caller who may not read the whole ledger is assembled its
// own book, the reference's, named (no route lets one reach the books
// today; the book says it all the same).
func TestAFilteredCallerIsServedByTheReference(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	r, err := u.journal(ctx, booksOps(s))
	require.NoError(t, err)
	r.c = domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, s)
	require.False(t, r.c.ReadFilter(r.get.Agents).Whole())
	_, b, _, err := u.ledgerBook(ctx, r.c, r, true, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, refServed(telemetry.BooksCauseFiltered), b.served)
	assert.Equal(t, domain.NodeBookReference{Filtered: 1}, books.Reflect().Reference, "counted by the call that named it")
}

// grades: view/activity of a session with grades is the fold's (step 6:
// the grades placed over the book's copies), on every read, as its
// view/ledger is.
func TestAGradedSessionsActivityIsServedByTheFold(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	v, th := 0.4, 0.7
	node.grades = []LedgerGrade{{Eval: "tone", Version: 1, FromPos: 1, ToPos: 3, Value: &v, Threshold: &th, ID: "g1"}}
	u := node.views(NewActivityBooks(0))
	l0, a0 := wholeReads(t, u, s)
	assert.Equal(t, foldServed, l0.Served)
	assert.Equal(t, foldServed, a0.Served)
	node.growWrite("eu.s1", false)
	assertServed(t, u, s, l0, a0, foldServed, foldServed, "grades")
}

// grades over a book the fold cannot place them on (the guard's): the
// reference's, named grades, while its view/ledger says the guard's.
func TestAGradedOversizedSessionsActivityIsServedByTheReference(t *testing.T) {
	node := &booksNode{}
	s := guardSession(node, "eu.s1", 91)
	v, th := 0.4, 0.7
	node.grades = []LedgerGrade{{Eval: "tone", Version: 1, FromPos: 1, ToPos: 3, Value: &v, Threshold: &th, ID: "g1"}}
	l, a := wholeReads(t, node.views(node.guardedBooks("eu.s1")), s)
	assert.Equal(t, refServed(telemetry.BooksCauseOversized), l.Served)
	assert.Equal(t, refServed(telemetry.BooksCauseGrades), a.Served)
}

// oversized: a session over the books' budget is the reference's, named:
// a cold first read, and a forward read once it grew past the boundary.
func TestAnOversizedSessionIsServedByTheReference(t *testing.T) {
	want := refServed(telemetry.BooksCauseOversized)
	over := &booksNode{}
	s := guardSession(over, "eu.s1", 91)
	l, a := wholeReads(t, over.views(over.guardedBooks("eu.s1")), s)
	assert.Equal(t, want, l.Served, "cold, over the budget")
	assert.Equal(t, want, a.Served)

	node := &booksNode{}
	s = guardSession(node, "eu.s1", 90)
	u := node.views(NewActivityBooks(node.foldedBytes("eu.s1")))
	l0, a0 := wholeReads(t, u, s)
	require.Equal(t, foldServed, l0.Served, "just under the boundary")
	node.growWrite("eu.s1", false)
	assertServed(t, u, s, l0, a0, want, want, "grown past the boundary")
}

// Under the floor's hold the book in hand is served as it was built, and
// says the path that built it: the fold's for a folded book, the
// reference's for an oversized one.
func TestAReadUnderTheFloorSaysWhatBuiltTheBookInHand(t *testing.T) {
	for _, tc := range []struct {
		name  string
		books func(*booksNode) *ActivityBooks
		want  ViewServed
	}{
		{"folded", func(*booksNode) *ActivityBooks { return NewActivityBooks(0) }, foldServed},
		{"oversized", func(n *booksNode) *ActivityBooks { return n.guardedBooks("eu.s1") }, refServed(telemetry.BooksCauseOversized)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := &booksNode{clk: &drivenClock{t: time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)}, cost: 50 * time.Millisecond}
			s := guardSession(node, "eu.s1", 91)
			books := tc.books(node)
			u := node.views(books)
			l0, a0 := wholeReads(t, u, s)
			require.Equal(t, tc.want, l0.Served)
			n := books.Assembled()
			node.grow("eu.s1")
			lf, af := forwardReads(t, u, s, l0, a0)
			l, a := wholeReads(t, u, s)
			require.Equal(t, n, books.Assembled(), "inside the floor: the book in hand")
			for _, got := range []ViewServed{lf.Served, af.Served, l.Served, a.Served} {
				assert.Equal(t, tc.want, got)
			}
		})
	}
}
