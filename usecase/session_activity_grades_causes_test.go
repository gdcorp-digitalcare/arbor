package usecase

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// Each graded read the reference's walk serves says why, one cause a read
// (graded): a filtered caller's is counted once, as filtered; a book the
// fold's own fallback made is grades_no_judge; a placement that cannot find
// a judged activity's copy is grades_not_placed; and grades with no digest
// (a score that is not a finite number) are placed afresh at every read,
// never cached, and counted.

// builtGrades is the built ledger with grades for closed activities.
func builtGrades(t *testing.T) *ledgerInput {
	t.Helper()
	for _, x := range builtWalkLedgers(t) {
		if x.name == "built-grades" {
			return x
		}
	}
	t.Fatal("no built-grades")
	return nil
}

// A filtered caller's graded read is one read and one cause: filtered,
// counted by ledgerBook, never grades as well.
func TestAFilteredCallersGradedReadIsCountedOnce(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	r, err := u.journal(ctx, booksOps(s))
	require.NoError(t, err)
	r.c = domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, s)
	require.False(t, r.c.ReadFilter(r.get.Agents).Whole())
	rows, b, _, err := u.ledgerBook(ctx, r.c, r, false, 0, nil)
	require.NoError(t, err)
	v, th := 0.4, 0.7
	grades := []LedgerGrade{{Eval: "tone", Version: 1, FromPos: 1, ToPos: 3, Value: &v, Threshold: &th, ID: "g1"}}
	got := r.graded(rows, b, grades, &books.falls)
	assert.Equal(t, refServed(telemetry.BooksCauseFiltered), got.served)
	assert.Equal(t, domain.NodeBookReference{Filtered: 1}, books.Reflect().Reference, "one read, one cause")
	require.Empty(t, bookDiff(r.assemble(rows, grades), got))
}

// A book the fold's own fallback made (here an older head than the fold's)
// carries nothing to place grades over: its graded read is the reference's
// walk with them, grades_no_judge.
func TestAGradedReadOfAFallbackBookIsGradesNoJudge(t *testing.T) {
	in := builtGrades(t)
	ends := writeEnds(in.rows)
	fold := testFold()
	r := in.opsRead(in.agents, in.stuck, in.now)
	old := in.rows[:ends[len(ends)-2]+1]
	v1, l1, _ := fold.advance(r, old)
	v2, l2, _ := fold.advance(r, in.rows)
	r.assembledOver(in.rows, v2, l2)
	b := r.assembledOver(old, v1, l1).book
	require.Nil(t, b.judge)
	grades := gradesTo(in.grades, old[len(old)-1].Pos)
	require.NotEmpty(t, grades)
	var falls walkFalls
	got := r.graded(old, b, grades, &falls)
	assert.Equal(t, refServed(telemetry.BooksCauseGradesNoJudge), got.served)
	assert.EqualValues(t, 1, falls.gradesNoJudge.Load())
	assert.Zero(t, falls.grades.Load()+falls.gradesNotPlaced.Load())
	if d := bookDiff(r.walkOver(old, grades, nil, nil).book, got); len(d) > 0 {
		t.Fatalf("not the reference's with grades:\n  %s", strings.Join(d, "\n  "))
	}
}

// A placement that cannot find a judged activity's copy in its book (made
// so here: the book's steps name activities it never copied) is not placed:
// the reference's walk with the grades, grades_not_placed.
func TestAPlacementThatCannotFindItsCopyIsGradesNotPlaced(t *testing.T) {
	in := builtGrades(t)
	fold := testFold()
	r := in.opsRead(in.agents, in.stuck, in.now)
	v, lrows, _ := fold.advance(r, in.rows)
	b, served := fold.walk.book(r, in.rows, v, lrows)
	require.NotNil(t, b)
	b.served = served
	j := *b.judge
	j.steps = append([]judgeStep(nil), j.steps...)
	for i := range j.steps {
		if j.steps[i].owner != nil {
			j.steps[i].owner = &activityB{} // an activity the book never copied
		}
	}
	broken := *b
	broken.judge, broken.graded = &j, &gradedCache{}
	grades := gradesTo(in.grades, in.rows[len(in.rows)-1].Pos)
	require.NotEmpty(t, grades)
	var falls walkFalls
	got := r.graded(in.rows, &broken, grades, &falls)
	assert.Equal(t, refServed(telemetry.BooksCauseGradesNotPlaced), got.served)
	assert.EqualValues(t, 1, falls.gradesNotPlaced.Load())
	assert.Zero(t, falls.grades.Load()+falls.gradesNoJudge.Load())
	if d := bookDiff(r.walkOver(in.rows, grades, nil, nil).book, got); len(d) > 0 {
		t.Fatalf("not the reference's with grades:\n  %s", strings.Join(d, "\n  "))
	}
}

// Grades with no digest (a score that is not a finite number does not
// encode): placed afresh at every read, served by the fold, never cached,
// never served from the cache, and counted (ActivityBooks.Unkeyed).
func TestGradesWithNoDigestArePlacedFreshAndCounted(t *testing.T) {
	for _, bad := range []float64{math.NaN(), math.Inf(1)} {
		in := builtGrades(t)
		grades := gradesTo(in.grades, in.rows[len(in.rows)-1].Pos)
		require.NotEmpty(t, grades)
		grades = append([]LedgerGrade(nil), grades...)
		grades[0].Value = &bad
		_, ok := gradesKey(grades)
		require.False(t, ok, "%v has no digest", bad)
		x := &booksSession{s: in.s, agents: in.agents, rows: in.rows}
		node := &booksNode{sessions: map[string]*booksSession{in.s.ID: x}, grades: grades}
		books := NewActivityBooks(0)
		u := node.views(books)
		for k := 1; k <= 2; k++ {
			b := readActivityAny(t, u, in.s)
			assert.Equal(t, foldServed, b)
			e := books.get(in.s.ID, in.s.CreatedAt)
			require.NotNil(t, e)
			assert.Nil(t, e.book.graded.book, "never cached")
			assert.EqualValues(t, k, books.Unkeyed(), "placed afresh and counted at read %d", k)
		}
		assert.Equal(t, domain.NodeBookReference{}, books.Reflect().Reference, "never the reference's")
		// the placement is the reference's with the grades (compared field
		// by field: the score does not encode)
		r := in.opsRead(in.agents, Stuck{}, time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)) // the views' clock
		e := books.get(in.s.ID, in.s.CreatedAt)
		g, placed := e.book.withGrades(grades)
		require.True(t, placed)
		want := r.walkOver(in.rows, grades, nil, nil).book
		require.Len(t, g.activities().Slice(), len(want.activities().Slice()))
		for i := range want.activities().Each() {
			w, h := want.activities().At(i).public(), g.activities().At(i).public()
			require.Len(t, h.Acts, len(w.Acts))
			for k := range w.Acts {
				assert.Equal(t, w.Acts[k].Key, h.Acts[k].Key)
				assert.Equal(t, w.Acts[k].Kind, h.Acts[k].Kind)
				assert.Equal(t, w.Acts[k].Pos, h.Acts[k].Pos)
			}
		}
	}
}

// readActivityAny reads view/activity whole and says what served it.
func readActivityAny(t *testing.T, u SessionViews, s domain.Session) ViewServed {
	t.Helper()
	v, err := u.Activity(t.Context(), booksOps(s), ActivityViewQuery{Limit: MaxActivityViewLimit})
	require.NoError(t, err)
	return v.Served
}
