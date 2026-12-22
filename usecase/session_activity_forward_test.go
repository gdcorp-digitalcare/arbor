package usecase_test

import (
	"context"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// ungraded is the journal fixture's views with no grades: the forward read
// of view/activity over the kept book alone.
func (f *journalFixture) ungraded() usecase.SessionViews {
	v := f.headViews()
	v.Grades = nil
	return v
}

func activityIDsOf(as []usecase.Activity) []string {
	out := []string{}
	for _, a := range as {
		out = append(out, a.ID)
	}
	return out
}

// applyActivities is a page applying a forward read: each activity it
// holds swapped by id for the one sent, a new one appended, then the page
// kept in the order the activities began (started_at; a stable sort keeps
// the served order among equal times).
func applyActivities(page, fwd []usecase.Activity) []usecase.Activity {
	out := append([]usecase.Activity{}, page...)
	at := map[string]int{}
	for i, a := range out {
		at[a.ID] = i
	}
	for _, a := range fwd {
		if i, ok := at[a.ID]; ok {
			out[i] = a
			continue
		}
		at[a.ID] = len(out)
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

// A forward read is every activity with a row past the position, whole and
// current, in the view's order; an activity with nothing past it is not
// sent; newer is the head as read.
func TestSessionActivityView_ReadsForwardPastAPosition(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	views := f.ungraded()
	whole, err := views.Activity(context.Background(), ops, usecase.ActivityViewQuery{Limit: usecase.MaxActivityViewLimit})
	require.NoError(t, err)
	require.Greater(t, len(whole.Activities), 2)
	require.NotNil(t, whole.Newer)
	state := whole.Newer.State
	require.NotEmpty(t, state)
	assert.Equal(t, &usecase.LedgerNewer{After: 15, State: state}, whole.Newer, "the newest page says where to follow from")
	untouched := 0
	for after := int64(0); after <= 16; after++ {
		v, err := views.Activity(context.Background(), ops, usecase.ActivityViewQuery{After: after64(after), State: state})
		require.NoError(t, err)
		// every activity past the position is sent, each whole and as the
		// whole read has it, in the view's order (an earlier one a row past
		// the position changes may be sent beside them)
		byID := map[string]usecase.Activity{}
		order := map[string]int{}
		for i, a := range whole.Activities {
			byID[a.ID], order[a.ID] = a, i
		}
		sent := map[string]bool{}
		last := -1
		for _, a := range v.Activities {
			assert.Equal(t, byID[a.ID], a, "after %d: %s whole", after, a.ID)
			assert.Greater(t, order[a.ID], last, "after %d: the view's order", after)
			last, sent[a.ID] = order[a.ID], true
		}
		for _, a := range whole.Activities {
			if a.Pos > after {
				assert.True(t, sent[a.ID], "after %d: %s is past it", after, a.ID)
			}
		}
		if len(v.Activities) < len(whole.Activities) && len(v.Activities) > 0 {
			untouched++
		}
		assert.Equal(t, &usecase.LedgerNewer{After: max(after, 15), State: state}, v.Newer, "after %d", after)
		assert.Nil(t, v.Next, "a forward read has no backward cursor")
		assert.Equal(t, whole.Total, v.Total, "the totals are the whole read's")
		assert.Equal(t, whole.Actors, v.Actors)
		assert.Equal(t, whole.People, v.People)
		assert.Equal(t, whole.Head, v.Head)
		assert.Equal(t, whole.AsOf, v.AsOf)
	}
	assert.Greater(t, untouched, 0, "some reads leave an untouched activity out")
}

// An open activity that grew is sent again whole, equal to the same
// activity in a whole read at the new head; one with nothing new is not.
func TestSessionActivityView_AForwardReadResendsAnActivityThatGrew(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	first, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{})
	require.NoError(t, err)
	require.NotNil(t, first.Newer)
	f.answered()
	whole, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{})
	require.NoError(t, err)
	// the page sends the state the answer moved: the overlay's activities
	// come again too, so this read is from the state now, the rows alone
	v, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{After: after64(first.Newer.After), State: whole.Newer.State})
	require.NoError(t, err)
	byID := map[string]usecase.Activity{}
	for _, a := range whole.Activities {
		byID[a.ID] = a
	}
	was := map[string]usecase.Activity{}
	for _, a := range first.Activities {
		was[a.ID] = a
	}
	grew := 0
	for _, a := range v.Activities {
		assert.Equal(t, byID[a.ID], a, "%s as the whole read has it", a.ID)
		assert.Greater(t, a.Pos, first.Newer.After)
		if old, ok := was[a.ID]; ok {
			assert.NotEqual(t, old, a, "%s was on the page and changed", a.ID)
			grew++
		}
	}
	assert.Greater(t, grew, 0, "an activity on the page grew and is sent whole")
	assert.Less(t, len(v.Activities), len(whole.Activities), "the untouched ones are not sent")
	assert.Equal(t, &usecase.LedgerNewer{After: 20, State: whole.Newer.State}, v.Newer)
	assert.Equal(t, whole.Activities, applyActivities(first.Activities, v.Activities), "the page applied is the whole read")
	moved, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{After: after64(first.Newer.After), State: first.Newer.State})
	require.NoError(t, err)
	assert.Equal(t, whole.Activities, applyActivities(first.Activities, moved.Activities), "and from the state the page held")
}

// Applied read after read as the ledger grows a row at a time (swap by id,
// append the new), forward reads reproduce exactly the whole read at every
// head: a held call answered (waiting, then resumed), a park ended by its
// actor's next turn, a child spawned by its parent, a crash.
func TestSessionActivityView_ForwardReadsFollowTheLedgerRowByRow(t *testing.T) {
	full := newJournalFixture()
	full.answered()
	for _, limit := range []int{1, 2, usecase.MaxActivityViewLimit} {
		f := newJournalFixture()
		f.answered()
		f.rows = f.rows[:1]
		ops := domain.SessionCaller(employee, f.session)
		page, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{Limit: usecase.MaxActivityViewLimit})
		require.NoError(t, err)
		acts, cur := page.Activities, page.Newer.After
		for n := 2; n <= len(full.rows); n++ {
			f.rows = full.rows[:n]
			for i := 0; ; i++ {
				require.Less(t, i, 50)
				v, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{After: after64(cur), Limit: limit})
				require.NoError(t, err)
				require.NotNil(t, v.Newer)
				require.GreaterOrEqual(t, v.Newer.After, cur, "newer never moves back")
				acts, cur = applyActivities(acts, v.Activities), v.Newer.After
				if !v.Newer.More {
					break
				}
				require.LessOrEqual(t, newSince(v.Activities, cur), limit, "a cut read holds at most limit new ones")
			}
			whole, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{Limit: usecase.MaxActivityViewLimit})
			require.NoError(t, err)
			require.Equal(t, activityIDsOf(whole.Activities), activityIDsOf(acts), "limit %d, head %d", limit, f.rows[n-1].Pos)
			require.Equal(t, whole.Activities, acts, "limit %d, head %d", limit, f.rows[n-1].Pos)
			require.Equal(t, f.rows[n-1].Pos, cur, "read to the head")
		}
	}
}

// Nothing new: no activities, newer the position read from (the head is
// not past it), and a read from newer returns nothing again; never back
// past the request's position.
func TestSessionActivityView_AForwardReadWithNothingNew(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	state := ledgerState(t, f.ungraded(), ops)
	v, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{After: after64(15), State: state})
	require.NoError(t, err)
	assert.Empty(t, v.Activities)
	assert.NotNil(t, v.Activities, "an empty list, never null")
	assert.Equal(t, &usecase.LedgerNewer{After: 15, State: state}, v.Newer)
	v, err = f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{After: after64(v.Newer.After), State: v.Newer.State})
	require.NoError(t, err)
	assert.Empty(t, v.Activities)
	v, err = f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{After: after64(40), State: state})
	require.NoError(t, err)
	assert.Equal(t, &usecase.LedgerNewer{After: 40, State: state}, v.Newer, "never back past the request's position")
}

// Reads chained from 0 by newer with a small limit, each applied,
// reassemble exactly the activities of one whole read; a cut read sends
// the activities with the oldest positions and says more.
func TestSessionActivityView_ForwardReadsChainedReassembleTheWholeRead(t *testing.T) {
	for _, limit := range []int{1, 2, 3} {
		f := newJournalFixture()
		f.answered()
		ops := domain.SessionCaller(employee, f.session)
		views := f.ungraded()
		whole, err := views.Activity(context.Background(), ops, usecase.ActivityViewQuery{Limit: usecase.MaxActivityViewLimit})
		require.NoError(t, err)
		var acts []usecase.Activity
		cur, cut := int64(0), 0
		for i := 0; i < 20; i++ {
			v, err := views.Activity(context.Background(), ops, usecase.ActivityViewQuery{After: after64(cur), Limit: limit})
			require.NoError(t, err)
			// at most limit new ones, none past newer (an earlier activity a
			// new row changes is sent again beside them, uncounted)
			assert.LessOrEqual(t, newSince(v.Activities, cur), limit)
			for _, a := range v.Activities {
				if a.Pos > cur {
					assert.LessOrEqual(t, a.Pos, v.Newer.After, "nothing new sent reaches past newer")
				}
			}
			acts = applyActivities(acts, v.Activities)
			cur = v.Newer.After
			if !v.Newer.More {
				break
			}
			cut++
		}
		if limit == 1 {
			assert.Greater(t, cut, 0, "limit %d cuts", limit)
		}
		assert.EqualValues(t, 20, cur, "read to the head")
		assert.Equal(t, whole.Activities, acts, "limit %d", limit)
	}
}

// The actor filter holds on a forward read as on the page.
func TestSessionActivityView_AForwardReadKeepsTheActorFilter(t *testing.T) {
	f := newJournalFixture()
	f.answered()
	ops := domain.SessionCaller(employee, f.session)
	whole, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{Actor: "scout"})
	require.NoError(t, err)
	v, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{After: after64(0), Actor: "scout"})
	require.NoError(t, err)
	require.NotEmpty(t, v.Activities)
	assert.Equal(t, whole.Activities, v.Activities)
	assert.Equal(t, whole.Total, v.Total)
}

// A session with grades: the activities a forward read sends carry their
// judged acts as the whole read has them.
func TestSessionActivityView_AForwardReadCarriesTheJudgedActs(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	whole, err := f.headViews().Activity(context.Background(), ops, usecase.ActivityViewQuery{})
	require.NoError(t, err)
	v, err := f.headViews().Activity(context.Background(), ops, usecase.ActivityViewQuery{After: after64(0)})
	require.NoError(t, err)
	judged := 0
	for i, a := range v.Activities {
		assert.Equal(t, whole.Activities[i], a)
		for _, act := range a.Acts {
			if act.Kind == usecase.ActJudged {
				judged++
			}
		}
	}
	assert.Equal(t, 1, judged, "the grade's act")
}

// The cursors are one or the other; a position is never negative; the
// read is a ledger reader's, as the page is. An older page carries no
// newer: its activities' positions are not a frontier.
func TestSessionActivityView_AForwardReadsCursor(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	_, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{After: after64(3), BeforeActivity: "front-1:2"})
	require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	de := domain.As(err)
	require.NotNil(t, de)
	require.NotEmpty(t, de.Details)
	assert.Equal(t, "after", de.Details[0].Field)
	_, err = f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{After: after64(-1)})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = f.ungraded().Activity(context.Background(), domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, f.session), usecase.ActivityViewQuery{After: after64(3)})
	assert.True(t, domain.HasCode(err, "auth"), "a ledger reader's, as the page is: %v", err)

	whole, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{Limit: 2})
	require.NoError(t, err)
	require.NotNil(t, whole.Next)
	require.NotNil(t, whole.Newer, "the newest page")
	older, err := f.ungraded().Activity(context.Background(), ops, usecase.ActivityViewQuery{Limit: 2, BeforeActivity: whole.Next.BeforeActivity})
	require.NoError(t, err)
	assert.Nil(t, older.Newer, "an older page")
}

func after64(p int64) *int64 { return &p }

// newSince is how many of as have a row past pos.
func newSince(as []usecase.Activity, pos int64) int {
	n := 0
	for _, a := range as {
		if a.Pos > pos {
			n++
		}
	}
	return n
}
