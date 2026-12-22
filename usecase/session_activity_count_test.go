package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The count is the forward read counted: at every position, for every
// limit, its activities are the read's, its acts the read's acts past the
// position (a bookkeeping act apart, in mechanical), and its cursor the
// read's, byte for byte, so the page sends it back unchanged.
func TestSessionActivityView_CountEqualsTheForwardRead(t *testing.T) {
	f := newJournalFixture()
	// the archivist's turn sets a status: bookkeeping, a mechanical act
	status, err := json.Marshal([]domain.Item{{Type: domain.ItemFunctionCall, CallID: "k9", Name: "set_status", Arguments: `{"status":"checking"}`}, {Type: domain.ItemFunctionCallResult, CallID: "k9"}})
	require.NoError(t, err)
	f.rows[8].Step.Entries = status
	ops := domain.SessionCaller(employee, f.session)
	for name, views := range map[string]usecase.SessionViews{"ungraded": f.ungraded(), "graded": f.headViews()} {
		t.Run(name, func(t *testing.T) {
			mechanical := 0
			for after := int64(0); after <= 16; after++ {
				for _, limit := range []int{0, 1, 2} {
					q := usecase.ActivityViewQuery{After: after64(after), Limit: limit}
					fwd, err := views.Activity(context.Background(), ops, q)
					require.NoError(t, err)
					got, err := views.ActivityCount(context.Background(), ops, q)
					require.NoError(t, err)
					var want usecase.ActivityCounted
					want.Activities = len(fwd.Activities)
					for _, a := range fwd.Activities {
						for _, act := range a.Acts {
							switch {
							case act.Pos <= after:
							case act.Mechanical:
								want.Mechanical++
							default:
								want.Acts++
							}
						}
					}
					assert.Equal(t, want, got.Count, "after %d limit %d", after, limit)
					assert.Equal(t, fwd.Newer, got.Newer, "after %d limit %d: the cursor is the read's", after, limit)
					assert.Equal(t, fwd.AsOf, got.AsOf)
					mechanical += want.Mechanical
				}
			}
			var acts int
			whole, err := views.ActivityCount(context.Background(), ops, usecase.ActivityViewQuery{After: after64(0), Limit: usecase.MaxActivityViewLimit})
			require.NoError(t, err)
			acts = whole.Count.Acts
			assert.Positive(t, acts, "the session has acts past 0")
			assert.Positive(t, mechanical, "the fixture has bookkeeping acts, counted apart")
			// past the head nothing is new
			none, err := views.ActivityCount(context.Background(), ops, usecase.ActivityViewQuery{After: after64(whole.Newer.After)})
			require.NoError(t, err)
			assert.Zero(t, none.Count.Acts)
			assert.Zero(t, none.Count.Mechanical)
		})
	}
}

// A count of the whole view is not asked for: no after is a refusal naming
// count; the read's other refusals stand.
func TestSessionActivityView_CountNeedsAnAfter(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	_, err := f.ungraded().ActivityCount(context.Background(), ops, usecase.ActivityViewQuery{})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	de := domain.As(err)
	require.NotNil(t, de)
	require.NotEmpty(t, de.Details)
	assert.Equal(t, "count", de.Details[0].Field)
	_, err = f.ungraded().ActivityCount(context.Background(), ops, usecase.ActivityViewQuery{After: after64(1), BeforeActivity: "x"})
	assert.True(t, domain.HasCode(err, "req.invalid"))
}
