package usecase

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The activity walk's own fallbacks, counted by cause (walkFalls, the
// node's books.rebuilds and books.reference): each branch that walks the
// fold again from the first row or serves the reference's walk in its
// place, driven once, its counter read, and the views served still the
// reference's.

// activityAndLedgerEqual reads view/ledger and view/activity through u and
// through a node with no books (the reference's path), and asserts them
// equal.
func activityAndLedgerEqual(t *testing.T, node *booksNode, u SessionViews, s domain.Session) {
	t.Helper()
	readAndCompare(t, node, u, s)
	ctx := context.Background()
	got, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{})
	require.NoError(t, err)
	want, err := node.views(nil).Activity(ctx, booksOps(s), ActivityViewQuery{})
	require.NoError(t, err)
	require.JSONEq(t, jsonOfAny(want.Activities), jsonOfAny(got.Activities), "the served activities are the reference's")
	assert.Equal(t, want.Total, got.Total)
}

// appendWrite appends rows to the session as one write (positions and
// times after its last row, the last row its end).
func (b *booksNode) appendWrite(id string, rows ...domain.LedgerEntry) {
	b.mu.Lock()
	defer b.mu.Unlock()
	x := b.sessions[id]
	last := x.rows[len(x.rows)-1]
	for i := range rows {
		rows[i].Pos, rows[i].At = last.Pos+int64(i)+1, last.At.Add(time.Duration(i+1)*time.Second)
		if rows[i].Entry == "message" || rows[i].Entry == "processed" {
			rows[i].Seq = rows[i].Pos
		}
	}
	rows[len(rows)-1].ForkPoint = true
	x.rows = append(x.rows, rows...)
}

func noFalls() (domain.NodeBookRebuilds, domain.NodeBookReference) {
	return domain.NodeBookRebuilds{}, domain.NodeBookReference{}
}

// late: a write whose only row is an HTTP exchange of an earlier write's
// step (no step row of its own before it): the walk read that step's
// exchanges without it, and walks again from the first row. As far as the
// code reads, no store writes one (a tool's exchange is an event on its
// call's handle, committed with its step, after the step's row); counted.
func TestALateIndexIsCountedAsARebuild(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	activityAndLedgerEqual(t, node, u, s)
	node.growWrite("eu.s1", false)
	activityAndLedgerEqual(t, node, u, s)
	raw, _ := json.Marshal(map[string]any{"role": "host", "module": domain.HTTPModule, "exchange": "x-late", "method": "GET", "path": "/a", "ms": 3})
	node.appendWrite("eu.s1", domain.LedgerEntry{Entry: domain.EntryEvent, Kind: httpExchangeEvent, FromAgent: "back-1", Payload: raw})
	activityAndLedgerEqual(t, node, u, s)
	f := books.Reflect()
	assert.Equal(t, domain.NodeBookRebuilds{Late: 1}, f.Rebuilds, "the late index walks the fold again once")
	_, none := noFalls()
	assert.Equal(t, none, f.Reference)
	node.growWrite("eu.s1", false)
	activityAndLedgerEqual(t, node, u, s)
	assert.Equal(t, domain.NodeBookRebuilds{Late: 1}, books.Reflect().Rebuilds, "and goes on from its head")
}

// inconsistent: the session read moves what the walk read of the session
// at a head it walked (a close at a position it walked with none: the
// snapshot that read it was behind its ledger), and the fold walks again.
func TestAnInconsistentReadIsCountedAsARebuild(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	node.growWrite("eu.s1", false)
	activityAndLedgerEqual(t, node, u, s)
	node.mu.Lock()
	x := node.sessions["eu.s1"]
	at := x.rows[len(x.rows)-1].At
	x.agents[1].ClosedPos, x.agents[1].ClosedAt, x.agents[1].Status = x.rows[len(x.rows)-1].Pos, &at, domain.AgentClosed
	node.mu.Unlock()
	activityAndLedgerEqual(t, node, u, s)
	f := books.Reflect()
	assert.Equal(t, domain.NodeBookRebuilds{Inconsistent: 1}, f.Rebuilds)
	_, none := noFalls()
	assert.Equal(t, none, f.Reference)
}

// open_write: rows past the last write's end (a read inside a write, which
// no store's read is: the harness's) are the reference's walk's book.
func TestAnOpenWriteIsCountedAsTheReference(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	activityAndLedgerEqual(t, node, u, s)
	node.growWrite("eu.s1", true)
	activityAndLedgerEqual(t, node, u, s)
	f := books.Reflect()
	assert.Equal(t, domain.NodeBookReference{OpenWrite: 1}, f.Reference)
	none, _ := noFalls()
	assert.Equal(t, none, f.Rebuilds)
	node.growWrite("eu.s1", false) // the write ends: the fold serves again
	activityAndLedgerEqual(t, node, u, s)
	assert.Equal(t, domain.NodeBookReference{OpenWrite: 1}, books.Reflect().Reference)
}

// broken: a step row with no step (no store makes one) leaves the session
// to the reference's walk at every later book, each counted.
func TestAStepRowWithNoStepIsCountedAsTheReference(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	activityAndLedgerEqual(t, node, u, s)
	node.appendWrite("eu.s1",
		domain.LedgerEntry{Entry: "message", Kind: "handoff", FromAgent: "front-1", ToAgent: "back-1", Payload: json.RawMessage(`{"text":"odd"}`)},
		domain.LedgerEntry{Entry: domain.EntryStep, FromAgent: "back-1"})
	activityAndLedgerEqual(t, node, u, s)
	assert.Equal(t, domain.NodeBookReference{Broken: 1}, books.Reflect().Reference)
	node.growWrite("eu.s1", false)
	activityAndLedgerEqual(t, node, u, s)
	f := books.Reflect()
	assert.Equal(t, domain.NodeBookReference{Broken: 2}, f.Reference, "every later book")
	none, _ := noFalls()
	assert.Equal(t, none, f.Rebuilds)
}

// older_head: a view of the rows' fold at an older head than the walk's
// (which the books' path never asks: a session's next book folds on from
// its kept fold's head) is the reference's walk's book there.
func TestAnOlderHeadIsCountedAsTheReference(t *testing.T) {
	in := capturedNamed(t, "approval")
	ends := writeEnds(in.rows)
	require.Greater(t, len(ends), 2)
	fold := testFold()
	var falls walkFalls
	fold.walk.countTo(&falls)
	r := in.opsRead(in.agents, in.stuck, in.now)
	old := in.rows[:ends[1]+1]
	v1, l1, _ := fold.advance(r, old)
	newer := in.rows[:ends[2]+1]
	v2, l2, _ := fold.advance(r, newer)
	r.assembledOver(newer, v2, l2)
	got := r.assembledOver(old, v1, l1).book
	require.Empty(t, bookDiff(r.walkOver(old, nil, nil, nil).book, got))
	assert.EqualValues(t, 1, falls.olderHead.Load())
	assert.Zero(t, falls.late.Load()+falls.inconsistent.Load()+falls.openWrite.Load()+falls.broken.Load())
}

// filtered: a caller who may not read the whole ledger is assembled from
// scratch with what it may see (decision 5), never from the books:
// counted, so §4.6's "measured" has its figure.
func TestAFilteredCallerIsCountedAsTheReference(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	_, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{}) // a whole reader's book, kept
	require.NoError(t, err)
	kept := books.get(s.ID, s.CreatedAt)
	require.NotNil(t, kept)
	r, err := u.journal(ctx, booksOps(s))
	require.NoError(t, err)
	r.c = domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, s)
	require.False(t, r.c.ReadFilter(r.get.Agents).Whole(), "the participant reads a part")
	rows, b, _, err := u.ledgerBook(ctx, r.c, r, false, 0, nil)
	require.NoError(t, err)
	assert.NotSame(t, kept.book, b, "never the kept book, which holds every row unredacted")
	require.Empty(t, bookDiff(r.assemble(rows, nil), b), "its own, assembled for what it may read")
	assert.Equal(t, domain.NodeBookReference{Filtered: 1}, books.Reflect().Reference)
	assert.Same(t, kept, books.get(s.ID, s.CreatedAt), "and it keeps none of its own in its place")
}

// grades: view/activity of a session with grades places them over the
// fold's book (step 6): no read is the reference's, the grades are placed
// once at a head (the second read finds them placed), and again at the next
// head; a session too large for the walk's fold (the guard's book) is the
// reference's walk with its grades at every read, counted.
func TestAGradedSessionIsTheFoldsAndCountedOnlyWhereTheFoldCannotPlaceIt(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	v, th := 0.4, 0.7
	node.grades = []LedgerGrade{{Eval: "tone", Version: 1, FromPos: 1, ToPos: 3, Value: &v, Threshold: &th, ID: "g1"}}
	books := NewActivityBooks(0)
	u := node.views(books)
	activityAndLedgerEqual(t, node, u, s)
	// a placement afresh stores a graded book of its own on its book's cache
	e1 := books.get(s.ID, s.CreatedAt)
	p1 := e1.book.graded.book
	require.NotNil(t, p1, "placed once")
	activityAndLedgerEqual(t, node, u, s)
	assert.Same(t, e1, books.get(s.ID, s.CreatedAt))
	assert.Same(t, p1, e1.book.graded.book, "the second read at the head finds them placed")
	node.growWrite("eu.s1", false)
	activityAndLedgerEqual(t, node, u, s)
	e2 := books.get(s.ID, s.CreatedAt)
	assert.NotSame(t, e1.book, e2.book)
	assert.NotNil(t, e2.book.graded.book, "placed again at the new head")
	f := books.Reflect()
	rebuilds, reference := noFalls()
	assert.Equal(t, reference, f.Reference, "no read of the reference's")
	assert.Equal(t, rebuilds, f.Rebuilds)

	over := &booksNode{}
	s = guardSession(over, "eu.s1", 91)
	over.grades = node.grades
	books = over.guardedBooks("eu.s1")
	u = over.views(books)
	activityAndLedgerEqual(t, over, u, s)
	activityAndLedgerEqual(t, over, u, s)
	assert.Equal(t, domain.NodeBookReference{Oversized: 1, Grades: 2}, books.Reflect().Reference,
		"the guard's book once a head, its grades by the reference's walk at every read of view/activity")
}

// A book whose walk moved on before its grades were placed (another book
// made in between: a newer head, then the same head under another state,
// then a rebuild, then a drop) is placed over all the same, from what it
// captured when it was settled: the fold's, served as the fold's, counted
// nowhere, and equal to the reference's with the grades at its own head.
// The path that left such a book to the reference's walk (books.reference.grades)
// is gone.
func TestABookWhoseWalkMovedOnIsStillPlacedOverByTheFold(t *testing.T) {
	var in *ledgerInput
	for _, x := range builtWalkLedgers(t) {
		if x.name == "built-grades" {
			in = x
		}
	}
	require.NotNil(t, in)
	ends := writeEnds(in.rows)
	fold := testFold()
	r := in.opsRead(in.agents, in.stuck, in.now)
	old := in.rows[:ends[len(ends)-2]+1]
	v1, l1, _ := fold.advance(r, old)
	b1, served := fold.walk.book(r, old, v1, l1)
	require.NotNil(t, b1)
	b1.served = served
	grades := gradesTo(in.grades, old[len(old)-1].Pos)
	require.NotEmpty(t, grades)
	want := r.walkOver(old, grades, nil, nil).book
	check := func(why string) {
		t.Helper()
		var falls walkFalls
		got := r.graded(old, b1, grades, &falls)
		assert.Equal(t, servedByFold(), got.served, why)
		assert.Zero(t, falls.grades.Load(), why)
		if d := bookDiff(want, got); len(d) > 0 {
			t.Fatalf("%s: not the reference's with grades:\n  %s", why, strings.Join(d, "\n  "))
		}
		b1.graded = &gradedCache{} // cold again: the next check places afresh
	}
	v2, l2, _ := fold.advance(r, in.rows)
	b2, _ := fold.walk.book(r, in.rows, v2, l2)
	require.NotNil(t, b2)
	check("its walk moved on to a newer head")
	other := in.readAt(stateGrid()[len(stateGrid())-1], in.rows)
	_, _ = fold.walk.book(other, in.rows, v2, l2)
	check("and on to the same head under another state")
	fold.walk.mu.Lock()
	fold.walk.m = nil // the next book walks again from the first row
	fold.walk.mu.Unlock()
	_, _ = fold.walk.book(r, in.rows, v2, l2)
	check("and was walked again from the first row")
	fold.walk.drop()
	check("and was dropped")
	g2, _ := b2.withGrades(gradesTo(in.grades, in.rows[len(in.rows)-1].Pos))
	require.NotNil(t, g2, "the newer book is placed over")
}

// A schedule's firing recorded after the turn that consumed its message
// (FireSchedule posts and then appends the firing in a write of its own, so
// the root's turn can commit between them): read through the books at
// every write's end, the head between the turn and the firing among them,
// each view is the reference's, and the fold names the schedule at the
// firing's own row: no walk again from the first row.
func TestALateFiringIsFoldedAtItsOwnRow(t *testing.T) {
	var in *ledgerInput
	for _, x := range builtWalkLedgers(t) {
		if x.name == "built-late-schedule" {
			in = x
		}
	}
	require.NotNil(t, in)
	ends := writeEnds(in.rows)
	x := &booksSession{s: in.s, agents: in.agents, rows: in.rows[:ends[0]+1]}
	node := &booksNode{sessions: map[string]*booksSession{in.s.ID: x}}
	books := NewActivityBooks(0)
	u := node.views(books)
	for _, e := range ends {
		node.mu.Lock()
		x.rows = in.rows[:e+1]
		node.mu.Unlock()
		activityAndLedgerEqual(t, node, u, in.s)
	}
	last := in.rows[len(in.rows)-1]
	require.Equal(t, domain.LedgerEventScheduleFired, last.Kind, "the firing is the last write")
	f := books.Reflect()
	rebuilds, reference := noFalls()
	assert.Equal(t, rebuilds, f.Rebuilds, "the late firing is folded at its own row")
	assert.Equal(t, reference, f.Reference)
	// and the firing names the tick's schedule in the view served
	got, err := u.Activity(context.Background(), booksOps(in.s), ActivityViewQuery{})
	require.NoError(t, err)
	named := false
	for _, a := range got.Activities {
		for _, c := range a.Causes {
			named = named || c.Kind == "schedule" && c.Schedule != ""
		}
	}
	assert.True(t, named)
}

// One instant read in two Locations, and with and without a monotonic
// reading, is the same to the walk: no read is inconsistent for it.
func TestAnInstantInAnotherLocationIsTheSameRead(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	node.mu.Lock()
	x := node.sessions["eu.s1"]
	created := time.Now() // a monotonic reading
	x.agents[1].CreatedAt, x.agents[1].MaxLifetimeAt = created, created.Add(time.Hour)
	node.mu.Unlock()
	activityAndLedgerEqual(t, node, u, s)
	tokyo := time.FixedZone("JST", 9*3600)
	node.mu.Lock()
	x.agents[1].CreatedAt, x.agents[1].MaxLifetimeAt = created.Round(0).In(tokyo), created.Add(time.Hour).Round(0).In(tokyo)
	x.agents[1].Status = domain.AgentParked // the print moves: the book is made again at this head
	node.mu.Unlock()
	assert.Equal(t, walkPrint(domain.Agent{ID: "a", CreatedAt: created}), walkPrint(domain.Agent{ID: "a", CreatedAt: created.Round(0).In(tokyo)}))
	activityAndLedgerEqual(t, node, u, s)
	node.growWrite("eu.s1", false)
	activityAndLedgerEqual(t, node, u, s)
	f := books.Reflect()
	none, _ := noFalls()
	assert.Equal(t, none, f.Rebuilds, "the same instants: no walk again from the first row")
	assert.GreaterOrEqual(t, books.Assembled(), int64(3))
}
