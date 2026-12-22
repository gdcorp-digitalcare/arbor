package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

func around(n int64) *int64 { return &n }

func steps(rows []usecase.LedgerRow) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.SessionStep)
	}
	return out
}

// around_step is the page that holds the step, the step near its middle:
// whole writes, its turns whole, next for the steps before it and newer
// (with more) for the steps after it.
func TestSessionLedgerView_AroundAStep(t *testing.T) {
	f := newJournalFixture()
	f.answered()
	ops := domain.SessionCaller(employee, f.session)
	views := f.headViews()
	whole, err := views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{Limit: 1000})
	require.NoError(t, err)
	byPos := map[int64]usecase.LedgerRow{}
	for _, r := range whole.Rows {
		byPos[r.Pos] = r
	}

	v, err := views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{AroundStep: around(3), Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, []int64{3, 4}, steps(v.Rows), "the step near the middle")
	assert.Equal(t, &usecase.LedgerNext{BeforeStep: 3}, v.Next)
	assert.Equal(t, &usecase.LedgerNewer{After: 15, State: whole.Newer.State, More: true}, v.Newer, "the end of its last write, more past it")
	for _, r := range v.Rows {
		assert.True(t, r.ForkPoint, "a page ends its rows at whole writes: step %d", r.SessionStep)
		assert.Equal(t, byPos[r.Pos].SessionStep, r.SessionStep, "numbered across the session")
	}
	require.NotEmpty(t, v.Turns)

	v, err = views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{AroundStep: around(1), Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 2}, steps(v.Rows), "the first step: a full page from the start")
	assert.Nil(t, v.Next)
	assert.True(t, v.Newer.More)

	v, err = views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{AroundStep: around(6), Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, []int64{5, 6}, steps(v.Rows), "the newest step: the newest page")
	assert.Equal(t, &usecase.LedgerNewer{After: 20, State: whole.Newer.State}, v.Newer, "the head, nothing more")

	v, err = views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{AroundStep: around(4), Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, []int64{4}, steps(v.Rows))

	for _, n := range []int64{0, 7} {
		_, err = views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{AroundStep: around(n), Limit: 2})
		assert.True(t, domain.HasCode(err, "not_found.step"), "step %d: %v", n, err)
	}
}

// From the page around a step, reading backwards from next and forwards
// from newer reassembles the whole ledger, each step exactly once.
func TestSessionLedgerView_AroundAStepReadsBothWays(t *testing.T) {
	f := newJournalFixture()
	f.answered()
	ops := domain.SessionCaller(employee, f.session)
	views := f.headViews()
	whole, err := views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{Limit: 1000})
	require.NoError(t, err)
	for _, n := range []int64{1, 2, 3, 4, 5, 6} {
		page, err := views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{AroundStep: around(n), Limit: 2})
		require.NoError(t, err)
		got := positions(page.Rows)
		for next := page.Next; next != nil; {
			v, err := views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{BeforeStep: next.BeforeStep, Limit: 2})
			require.NoError(t, err)
			got = append(positions(v.Rows), got...)
			next = v.Next
		}
		for cur := page.Newer; cur != nil && cur.More; {
			v, err := views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{After: after(cur.After), Limit: 2})
			require.NoError(t, err)
			for _, r := range v.Rows {
				if r.Pos > cur.After {
					got = append(got, r.Pos)
				}
			}
			cur = v.Newer
		}
		assert.Equal(t, positions(whole.Rows), got, "around step %d", n)
	}
}

// around_step is one cursor among three.
func TestSessionLedgerView_AroundAStepIsOneCursor(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	for _, q := range []usecase.LedgerViewQuery{{AroundStep: around(2), BeforeStep: 3}, {AroundStep: around(2), After: after(3)}} {
		_, err := f.views().Ledger(context.Background(), ops, q)
		require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
		de := domain.As(err)
		require.NotNil(t, de)
		require.NotEmpty(t, de.Details)
		assert.Equal(t, "around_step", de.Details[0].Field)
	}
}
