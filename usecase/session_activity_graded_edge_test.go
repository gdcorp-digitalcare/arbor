package usecase

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The keep-or-refuse decision of a graded read, at the budget's edge
// (docs/2026-11-15-report-oversized-book.md §7; pull request 335 made a graded
// read of a book the guard walks one walk, counted "without its judged acts"
// by referenceCounts so that the decision is the ungraded book's).
//
// What grades do to a walk: judge (session_activity.go) puts each grade as one
// judged act in an activity, before settle; settle reads the acts of an
// activity for its steps' runs, its position, Mechanical (a bool), the end of
// an inline child's activity, and lastFailed (an outcome). None of them is a
// string the estimate counts but the judged act's own (actStrings, taken out
// by referenceCounts), so the activities, the acts less the judged ones and the
// strings of a graded walk are the ungraded walk's. A grade never splits,
// merges or adds an activity.

// edgeGrades is three grades that put a judged act where the walk's settling
// has the most to read: a whole-session one on the activity holding the last
// step, one of back's on its steps of a window, and one of back's whose window
// holds none of its steps (it falls back to the actor's activity before the
// window's end).
func edgeGrades(head int64) []LedgerGrade {
	v, th := 0.4, 0.7
	return []LedgerGrade{
		{Eval: "tone", Version: 1, FromPos: 1, ToPos: head, Value: &v, Threshold: &th, ID: "g-whole"},
		{Eval: "tone", Version: 1, Actors: []string{"back-1"}, FromPos: 7, ToPos: head - 3, Value: &v, Threshold: &th, ID: "g-back"},
		{Eval: "tone", Version: 1, Actors: []string{"back-1"}, FromPos: 1, ToPos: 4, Value: &v, Threshold: &th, ID: "g-early"},
	}
}

// edgeCounts is the ungraded book's counts and the graded walk's as the
// guard takes them (gradesKey set: the judged acts out), of the node's session.
func (b *booksNode) edgeCounts(t *testing.T, id string, grades []LedgerGrade) (ungraded, graded bookCounts, judged int) {
	t.Helper()
	b.mu.Lock()
	x := b.sessions[id]
	in := ledgerInput{s: x.s, agents: x.agents, rows: append(x.rows[:0:0], x.rows...), now: x.rows[len(x.rows)-1].At}
	b.mu.Unlock()
	r := in.opsRead(in.agents, in.stuck, in.now)
	raw, steps := bookShape(in.rows)
	rows, actors := int64(len(in.rows)), int64(len(in.agents))
	ungraded = referenceCounts(r.walkOver(in.rows, nil, nil, nil).book, actors, rows, steps, raw)
	g := r.walkOver(in.rows, grades, nil, nil).book
	for _, ab := range g.activities().Each() {
		for _, a := range ab.acts {
			if a.Kind == ActJudged {
				judged++
			}
		}
	}
	g.gradesKey = "k"
	graded = referenceCounts(g, actors, rows, steps, raw)
	return ungraded, graded, judged
}

// edgeObs is what a node's books show after a read: whether the session's book
// is kept, the books' own count of a book put over the budget, the reference
// causes, and the walks of the reference's the books made.
type edgeObs struct {
	Kept         bool
	Bytes        int64
	Oversized    int64 // books.oversized: a book put that was over the budget
	GradesCause  int64 // reference.grades
	OversizedRef int64 // reference.oversized
	Walks        int64
}

func observe(books *ActivityBooks) edgeObs {
	f := books.Reflect()
	return edgeObs{Kept: books.Len() == 1, Bytes: f.Bytes, Oversized: f.Oversized, GradesCause: f.Reference.Grades, OversizedRef: f.Reference.Oversized, Walks: walksOf(books)}
}

// walksOf is the reference's walks the books made (the count pull request 335 added).
func walksOf(b *ActivityBooks) int64 { return b.falls.walks.Load() } // WALKS-HELPER

// edgeRead is one read: a graded view/activity (its grades are the node's) or
// an ungraded view/ledger, each served as the books-less reference serves it.
func edgeRead(t *testing.T, u SessionViews, s domain.Session, kind string, want SessionActivityView, wantLedger SessionLedgerView) {
	t.Helper()
	ctx := context.Background()
	switch kind {
	case "graded":
		got, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{})
		require.NoError(t, err)
		require.JSONEq(t, jsonOfAny(want.Activities), jsonOfAny(got.Activities), "the reference's activities, with the grades")
		assert.Equal(t, want.Total, got.Total)
	case "ledger":
		got, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
		require.NoError(t, err)
		require.JSONEq(t, jsonOfAny(wantLedger.Rows), jsonOfAny(got.Rows), "the reference's ledger")
	}
}

// What each first read of a fresh node is. "graded" is view/activity with
// grades, "ledger" the ungraded view/ledger.
var edgeOrders = [][]string{{"graded"}, {"ledger"}, {"graded", "ledger"}, {"ledger", "graded"}}

// edgeWant is what the books show after read number step (1-based) of an
// order, by the node's mode (cold: nothing known of the session; noted: the
// books hold the note of a dense session, so the first read is the guard's),
// and whether the book is kept after it. It does not depend on the size of
// the session or of the budget: only on which side of the edge the book is.
//
// Cold, the first read lets the session through (its rows alone do not show it
// dense), the count finds the fold's book over the budget, and nothing is
// kept whatever the side: the edge is decided by the second read, the guard's.
// Noted, the first read is the guard's: kept when the ungraded book's count is
// within the budget, else not (and a graded read then walks once).
var edgeWant = map[string]edgeObs{
	// cold
	"cold/graded/1/refused":        {Oversized: 1},
	"cold/ledger/1/refused":        {Oversized: 1},
	"cold/graded,ledger/1/refused": {Oversized: 1},
	"cold/graded,ledger/2/kept":    {Kept: true, Oversized: 1, OversizedRef: 1, Walks: 1},
	"cold/graded,ledger/2/refused": {Oversized: 2, OversizedRef: 1, Walks: 1},
	"cold/ledger,graded/1/refused": {Oversized: 1},
	"cold/ledger,graded/2/kept":    {Kept: true, Oversized: 1, GradesCause: 1, OversizedRef: 1, Walks: 2},
	"cold/ledger,graded/2/refused": {Oversized: 2, GradesCause: 1, OversizedRef: 1, Walks: 1},
	// noted
	"noted/graded/1/kept":           {Kept: true, GradesCause: 1, OversizedRef: 1, Walks: 2},
	"noted/graded/1/refused":        {Oversized: 1, GradesCause: 1, OversizedRef: 1, Walks: 1},
	"noted/ledger/1/kept":           {Kept: true, OversizedRef: 1, Walks: 1},
	"noted/ledger/1/refused":        {Oversized: 1, OversizedRef: 1, Walks: 1},
	"noted/graded,ledger/1/kept":    {Kept: true, GradesCause: 1, OversizedRef: 1, Walks: 2},
	"noted/graded,ledger/1/refused": {Oversized: 1, GradesCause: 1, OversizedRef: 1, Walks: 1},
	"noted/graded,ledger/2/kept":    {Kept: true, GradesCause: 1, OversizedRef: 1, Walks: 2},
	"noted/graded,ledger/2/refused": {Oversized: 2, GradesCause: 1, OversizedRef: 2, Walks: 2},
	"noted/ledger,graded/1/kept":    {Kept: true, OversizedRef: 1, Walks: 1},
	"noted/ledger,graded/1/refused": {Oversized: 1, OversizedRef: 1, Walks: 1},
	"noted/ledger,graded/2/kept":    {Kept: true, GradesCause: 1, OversizedRef: 1, Walks: 2},
	"noted/ledger,graded/2/refused": {Oversized: 2, GradesCause: 1, OversizedRef: 2, Walks: 2},
}

// The keep-or-refuse decision of a graded read at the budget's edge, and one
// either side of it, in both units: the budget at the ungraded book's count
// less one byte, exactly it and one byte more, over a session of 40 writes;
// and the session one write (a message, its processed row and a step: the
// ledger's smallest unit, three rows) shorter and one longer at the budget of
// the 40. The decision is the ungraded book's: kept when its count is within
// the budget (put keeps a book at it), whichever read made it first and
// whether the grades were placed in the walk or not.
func TestTheKeepOrRefuseOfAGradedReadIsTheUngradedBooksAtTheEdge(t *testing.T) {
	const writes = 40
	ref := &booksNode{}
	guardSession(ref, "eu.s1", writes)
	ref.grades = edgeGrades(ref.rowsOf("eu.s1")[len(ref.rowsOf("eu.s1"))-1].Pos)
	G, _, _ := ref.edgeCounts(t, "eu.s1", ref.grades)
	edge := G.guarded()

	type variant struct {
		name   string
		writes int
		budget int64
		keeps  bool
	}
	variants := []variant{
		{"budget-1", writes, edge - 1, false},
		{"budget", writes, edge, true},
		{"budget+1", writes, edge + 1, true},
		{"one write shorter", writes - 1, edge, true},
		{"one write longer", writes + 1, edge, false},
	}
	for _, mode := range []string{"cold", "noted"} {
		for _, v := range variants {
			n := &booksNode{}
			s := guardSession(n, "eu.s1", v.writes)
			rows := n.rowsOf("eu.s1")
			n.grades = edgeGrades(rows[len(rows)-1].Pos)
			ungraded, graded, judged := n.edgeCounts(t, "eu.s1", n.grades)
			require.Equal(t, ungraded, graded, "a graded walk counted without its judged acts is the ungraded walk's (%s)", v.name)
			require.Equal(t, len(n.grades), judged, "every grade is a judged act in the graded walk (%s)", v.name)
			require.Equal(t, v.keeps, ungraded.guarded() <= v.budget, "the variant says which side of the edge the ungraded book is (%s)", v.name)
			require.Greater(t, n.foldedBytes("eu.s1"), v.budget, "the walk's fold would be over it: the guard's book is the one kept (%s)", v.name)
			ctx := context.Background()
			want, err := n.views(nil).Activity(ctx, booksOps(s), ActivityViewQuery{})
			require.NoError(t, err)
			require.Contains(t, jsonOfAny(want.Activities), `"judged"`, "the reference serves the grades")
			wantL, err := n.views(nil).Ledger(ctx, booksOps(s), LedgerViewQuery{})
			require.NoError(t, err)
			var finals []bool
			for _, order := range edgeOrders {
				books := NewActivityBooks(v.budget)
				if mode == "noted" {
					f := n.foldedBytes("eu.s1")
					books.setHint("eu.s1", s.CreatedAt, f/int64(len(rows)), f)
				}
				u := n.views(books)
				var kept []bool
				for i, kind := range order {
					edgeRead(t, u, s, kind, want, wantL)
					got := observe(books)
					side := "refused"
					if got.Kept {
						side = "kept"
						assert.Equal(t, ungraded.guarded(), got.Bytes, "kept at the ungraded book's count")
					} else {
						assert.Zero(t, got.Bytes)
					}
					key := fmt.Sprintf("%s/%s/%d/%s", mode, strings.Join(order, ","), i+1, side)
					t.Logf("OBS %s | %s | %+v", v.name, key, got)
					exp, ok := edgeWant[key]
					if assert.True(t, ok, "%s: a case the table does not name: %s", v.name, key) {
						exp.Bytes = got.Bytes
						assert.Equal(t, exp, got, "%s: %s", v.name, key)
					}
					kept = append(kept, got.Kept)
				}
				if mode == "noted" || len(order) > 1 {
					// a cold node's first read keeps nothing: its decision is the second's
					finals = append(finals, kept[len(kept)-1])
				}
				if mode == "noted" {
					for _, k := range kept {
						assert.Equal(t, v.keeps, k, "%s: %v: kept after every read exactly when the ungraded book is within the budget", v.name, order)
					}
				}
			}
			for _, k := range finals {
				assert.Equal(t, v.keeps, k, "%s (%s): the decision does not depend on which kind of read came first", v.name, mode)
			}
		}
	}
}
