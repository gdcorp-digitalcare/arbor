package usecase_test

import (
	"context"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

func openedTotals(v usecase.AppSessionsView) (map[string]int, int) {
	by := map[string]int{}
	n := 0
	for _, b := range v.Opened.Buckets {
		c := b.Counts
		for k, x := range map[string]int{"running": c.Running, "idle": c.Idle, "waiting": c.Waiting, "parked": c.Parked, "closed": c.Closed, "archived": c.Archived} {
			by[k] += x
			n += x
		}
	}
	return by, n + v.Opened.Older
}

func outcomesSum(c usecase.AppSessionOutcomes) int {
	return c.Succeeded + c.Failed + c.Cancelled + c.Closed + c.None
}

func outcomesMap(c usecase.AppSessionOutcomes) map[string]int {
	return map[string]int{"succeeded": c.Succeeded, "failed": c.Failed, "cancelled": c.Cancelled, "closed": c.Closed, "none": c.None}
}

// openedOutcomeTotals is the strip's closed_by and archived_by summed
// over its buckets, after checking each bucket's split sums to its count.
func openedOutcomeTotals(t *testing.T, v usecase.AppSessionsView, k string) (closed, archived map[string]int) {
	closed, archived = map[string]int{}, map[string]int{}
	for _, b := range v.Opened.Buckets {
		assert.Equal(t, b.Counts.Closed, outcomesSum(b.ClosedBy), "%s: closed_by sums to closed at %s", k, b.At)
		assert.Equal(t, b.Counts.Archived, outcomesSum(b.ArchivedBy), "%s: archived_by sums to archived at %s", k, b.At)
		for o, n := range outcomesMap(b.ClosedBy) {
			closed[o] += n
		}
		for o, n := range outcomesMap(b.ArchivedBy) {
			archived[o] += n
		}
	}
	return closed, archived
}

// rowOutcomes is the matched rows' outcomes by state (closed or
// archived), the key the outcome's status or none.
func rowOutcomes(rows []usecase.AppSessionsRow, state string) map[string]int {
	out := map[string]int{"succeeded": 0, "failed": 0, "cancelled": 0, "closed": 0, "none": 0}
	for _, r := range rows {
		if r.State != state {
			continue
		}
		if r.Outcome == nil {
			out["none"]++
			continue
		}
		out[r.Outcome.Status]++
	}
	return out
}

// The query's fields the strip ignores, and why. A field in neither this
// list nor the samples fails the test below, so a filter added later
// must say which it is.
var openedIgnoredFields = map[string]string{
	"Limit": "paging: the strip is of every match, never of a page",
	"After": "paging: the strip is of every match, never of a page",
	"ID":    "answers one row before anything is counted; the strip is absent",
}

// A sample of each filter that narrows the seeded sessions.
var openedSamples = map[string]func(*usecase.AppSessionsQuery){
	"States":       func(q *usecase.AppSessionsQuery) { q.States = []string{"closed"} },
	"NeedsMe":      func(q *usecase.AppSessionsQuery) { q.NeedsMe = true },
	"Replays":      func(q *usecase.AppSessionsQuery) { q.Replays = true },
	"Ingress":      func(q *usecase.AppSessionsQuery) { q.Ingress = "beta" },
	"Revision":     func(q *usecase.AppSessionsQuery) { q.Revision = 2 },
	"Partition":    func(q *usecase.AppSessionsQuery) { q.Partition = "acme" },
	"Outcome":      func(q *usecase.AppSessionsQuery) { q.Outcome = "failed" },
	"OpenedWithin": func(q *usecase.AppSessionsQuery) { q.OpenedWithin = 24 * time.Hour },
	"Text":         func(q *usecase.AppSessionsQuery) { q.Text = "order-4" },
}

// Under every filter of the query, and under none, the strip holds the
// sessions the state counts hold: per state its buckets sum to the
// count (the older matches, which have no state, aside), and the filters
// are read from the query's fields, so a new one is tested or fails.
func TestOpenedSumsEqualCountsForEveryFilter(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	_, views := sessionsFixture(t, now)
	ctx := context.Background()

	var names []string
	rt := reflect.TypeOf(usecase.AppSessionsQuery{})
	for i := 0; i < rt.NumField(); i++ {
		names = append(names, rt.Field(i).Name)
	}
	cases := map[string]usecase.AppSessionsQuery{"(none)": {}, "paged": {Limit: 1}}
	for _, name := range names {
		if _, ignored := openedIgnoredFields[name]; ignored {
			continue
		}
		set, ok := openedSamples[name]
		require.True(t, ok, "AppSessionsQuery.%s has no sample in openedSamples and is not listed in openedIgnoredFields", name)
		var q usecase.AppSessionsQuery
		set(&q)
		cases[name] = q
	}
	keys := make([]string, 0, len(cases))
	for k := range cases {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	base, err := views.Sessions(ctx, "care", usecase.AppSessionsQuery{})
	require.NoError(t, err)
	for _, k := range keys {
		v, err := views.Sessions(ctx, "care", cases[k])
		require.NoError(t, err, k)
		require.NotNil(t, v.Opened, k)
		by, all := openedTotals(v)
		want := map[string]int{"running": v.Counts.Running, "idle": v.Counts.Idle, "waiting": v.Counts.Waiting, "parked": v.Counts.Parked, "closed": v.Counts.Closed, "archived": v.Counts.Archived}
		wantAll := v.Counts.Running + v.Counts.Idle + v.Counts.Waiting + v.Counts.Parked + v.Counts.Closed + v.Counts.Archived
		assert.Equal(t, wantAll, all, k)
		if v.Opened.Older == 0 {
			assert.Equal(t, want, by, k)
		}
		assert.Equal(t, now, v.Opened.To, k)
		// the closed and archived split by outcome: per bucket it sums to
		// the count, across the buckets each outcome is the matched
		// sessions with it (read off the rows, every state, one page)
		closedBy, archivedBy := openedOutcomeTotals(t, v, k)
		assert.Equal(t, v.Counts.Closed, outcomesSum(v.ClosedBy), k)
		assert.Equal(t, v.Counts.Archived, outcomesSum(v.ArchivedBy), k)
		rq := cases[k]
		rq.States, rq.Limit, rq.After = nil, 500, ""
		rv, err := views.Sessions(ctx, "care", rq)
		require.NoError(t, err, k)
		assert.Equal(t, rowOutcomes(rv.Rows, "closed"), outcomesMap(v.ClosedBy), k)
		assert.Equal(t, rowOutcomes(rv.Rows, "archived"), outcomesMap(v.ArchivedBy), k)
		if v.Opened.Older == 0 {
			assert.Equal(t, outcomesMap(v.ClosedBy), closedBy, k)
			assert.Equal(t, outcomesMap(v.ArchivedBy), archivedBy, k)
		}
	}
	paged, err := views.Sessions(ctx, "care", usecase.AppSessionsQuery{Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, base.Opened, paged.Opened, "paging never changes the strip")
	chip, err := views.Sessions(ctx, "care", usecase.AppSessionsQuery{States: []string{"closed"}})
	require.NoError(t, err)
	assert.Equal(t, base.Opened, chip.Opened, "the states do not narrow it, as they do not narrow the counts")
	byID, err := views.Sessions(ctx, "care", usecase.AppSessionsQuery{ID: "s1"})
	require.NoError(t, err)
	assert.Nil(t, byID.Opened)
	assert.NotEmpty(t, base.Opened.Buckets)
}

// The closed and the archived sessions are split by their outcome in the
// bucket each opened in, as the outcome filter reads it (off the
// session's row); a closed session with no outcome is none;
// the view's own split is the buckets' sum; the outcome filter narrows
// the split as it narrows the counts.
func TestOpenedSplitsTheEndedSessionsByOutcome(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	coord, views := sessionsFixture(t, now)
	ctx := context.Background()
	h1, h2 := now.Add(-time.Hour), now.Add(-3*time.Hour) // two buckets of a 24h window's 30 minutes
	closed := func(id string, at time.Time, o *domain.Outcome) {
		s := domain.Session{ID: id, Definition: domain.Definition{App: "care"}, Status: domain.SessionClosed, CreatedAt: at, Outcome: o}
		coord.fakeActivity.sessions = append(coord.fakeActivity.sessions, s)
		coord.fakeActivity.snaps[id] = domain.SessionSnapshot{Session: s, Head: 1}
	}
	archived := func(id string, at time.Time, o *domain.Outcome) {
		coord.fakeActivity.sessions = append(coord.fakeActivity.sessions, domain.Session{ID: id, Definition: domain.Definition{App: "care"}, Status: domain.SessionArchived,
			CreatedAt: at, Outcome: o, Archive: &domain.SessionArchive{At: now, Outcome: o}})
	}
	closed("c1", h1, &domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: domain.EndReasonResolved})
	closed("c2", h1, &domain.Outcome{Status: domain.OutcomeFailed, EndReason: domain.EndReasonCrashed})
	closed("c3", h1, &domain.Outcome{Status: domain.OutcomeFailed, EndReason: domain.EndReasonResolved})
	closed("c4", h2, &domain.Outcome{Status: domain.OutcomeCancelled, EndReason: "terminated"})
	closed("c5", h2, &domain.Outcome{Status: domain.OutcomeClosed, EndReason: "idle"})
	closed("c6", h2, nil)
	archived("a1", h1, &domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: domain.EndReasonResolved})
	archived("a2", h2, nil)

	bucket := func(v usecase.AppSessionsView, at time.Time) usecase.AppSessionOpenedBucket {
		for _, b := range v.Opened.Buckets {
			if !at.Before(b.At) && at.Before(b.At.Add(time.Duration(v.Opened.StepSeconds)*time.Second)) {
				return b
			}
		}
		t.Fatalf("no bucket holds %s", at)
		return usecase.AppSessionOpenedBucket{}
	}
	v, err := views.Sessions(ctx, "care", usecase.AppSessionsQuery{OpenedWithin: 24 * time.Hour})
	require.NoError(t, err)
	assert.Equal(t, usecase.AppSessionOutcomes{Succeeded: 1, Failed: 2}, bucket(v, h1).ClosedBy)
	assert.Equal(t, 3, bucket(v, h1).Counts.Closed)
	assert.Equal(t, usecase.AppSessionOutcomes{Succeeded: 1}, bucket(v, h1).ArchivedBy)
	assert.Equal(t, usecase.AppSessionOutcomes{Cancelled: 1, Closed: 1, None: 1}, bucket(v, h2).ClosedBy)
	assert.Equal(t, usecase.AppSessionOutcomes{None: 1}, bucket(v, h2).ArchivedBy)
	closedBy, archivedBy := openedOutcomeTotals(t, v, "24h")
	assert.Equal(t, outcomesMap(v.ClosedBy), closedBy, "the view's split is the buckets'")
	assert.Equal(t, outcomesMap(v.ArchivedBy), archivedBy)
	assert.Equal(t, v.Counts.Closed, outcomesSum(v.ClosedBy))

	f, err := views.Sessions(ctx, "care", usecase.AppSessionsQuery{OpenedWithin: 24 * time.Hour, Outcome: domain.OutcomeFailed})
	require.NoError(t, err)
	assert.Equal(t, usecase.AppSessionOutcomes{Failed: 2}, bucket(f, h1).ClosedBy)
	assert.Equal(t, usecase.AppSessionOutcomes{}, bucket(f, h2).ClosedBy)
	assert.Equal(t, usecase.AppSessionOutcomes{Failed: 2}, f.ClosedBy, "only the failed")
	assert.Equal(t, usecase.AppSessionOutcomes{}, f.ArchivedBy)
	assert.Equal(t, 2, f.Counts.Closed)
}

// A listing reads no store for a closed session's outcome: it is on the
// row, so adding closed sessions adds no snapshot and no ledger read to the
// counts, the split and the outcome filter (only the rows of the page are
// read, as before).
func TestTheOutcomeOfClosedSessionsCostsNoStoreRead(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	ctx := context.Background()
	q := usecase.AppSessionsQuery{OpenedWithin: 24 * time.Hour, Outcome: domain.OutcomeFailed, Limit: 1}
	read := func(extra int) (reads int, v usecase.AppSessionsView) {
		coord, views := sessionsFixture(t, now)
		for i := 0; i < extra; i++ {
			id := "x" + time.Duration(i).String()
			coord.fakeActivity.sessions = append(coord.fakeActivity.sessions, domain.Session{ID: id, Definition: domain.Definition{App: "care"}, Status: domain.SessionClosed,
				CreatedAt: now.Add(-time.Hour), Outcome: &domain.Outcome{Status: domain.OutcomeFailed, EndReason: domain.EndReasonCrashed}})
		}
		v, err := views.Sessions(ctx, "care", q)
		require.NoError(t, err)
		return len(coord.fakeActivity.asked) + coord.fakeActivity.ledgers, v
	}
	few, _ := read(1)
	many, v := read(40)
	assert.Equal(t, few, many, "39 more closed sessions: no more snapshots or ledger reads")
	assert.Equal(t, 40, v.ClosedBy.Failed, "and all of them split by their outcome")
	assert.Zero(t, v.ClosedBy.None)
}
