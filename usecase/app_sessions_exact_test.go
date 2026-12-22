package usecase_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/catalogtest"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The listing is the store's (K-16): a session count past the old scan's
// bound is counted, bucketed and paged exactly, on the memory store.

const bigSessions = 1200 // past usecase's old scan of 1000 per status

// bigOutcomes is the outcome of the i-th ended session.
var bigOutcomes = []*domain.Outcome{
	{Status: domain.OutcomeSucceeded, EndReason: "resolved"},
	{Status: domain.OutcomeFailed, EndReason: "crashed"},
	{Status: domain.OutcomeCancelled, EndReason: "terminated"},
	{Status: domain.OutcomeClosed, EndReason: "idle"},
	nil,
}

type bigWorld struct {
	views usecase.AppViews
	coord *memory.CoordinationStore
	cat   *catmem.Store
	now   time.Time
	// what the generator made, by chip and (closed, archived) outcome
	counts   map[string]int
	closedBy map[string]int
	archBy   map[string]int
	needsMe  int
	revs     map[int]int // sessions per revision
	running  map[int]int // sessions of status running per revision
}

// newBigWorld makes bigSessions sessions of "care", one a minute back from
// now, in six kinds by i mod 6: closed (with an outcome), archived (with
// one), idle, waiting (a held call), parked, running (a lease live).
func newBigWorld(t *testing.T) *bigWorld {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	w := &bigWorld{now: now, coord: memory.NewCoordinationStore(), cat: catmem.New(),
		counts: map[string]int{}, closedBy: map[string]int{}, archBy: map[string]int{}, revs: map[int]int{}, running: map[int]int{}}
	catalogtest.Publish(t, w.cat, "care", json.RawMessage(revManifest), []byte("a"))
	catalogtest.Publish(t, w.cat, "care", json.RawMessage(revManifest), []byte("b"))
	require.NoError(t, w.cat.PutIngress(ctx, catalog.Ingress{App: "care", Name: "beta", Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 1}, UpdatedAt: now}))
	held := domain.ProjectAgent(domain.WithHeld(nil, &domain.HoldState{Calls: []domain.HeldCall{{CallID: "c1", Tool: "refund", Reason: domain.HoldApproval, RequestedAt: now}}}))
	lease := now.Add(time.Hour)
	for i := 0; i < bigSessions; i++ {
		id := fmt.Sprintf("s%04d", i)
		at := now.Add(-time.Duration(i+1) * time.Minute)
		rev := i%2 + 1
		ingress := "latest"
		if i%3 == 0 {
			ingress = "beta"
		}
		ses := domain.Session{ID: id, ExternalID: fmt.Sprintf("Ext-%d", i), Definition: domain.Definition{App: "care", Release: "1.0.0", Revision: rev, Params: []byte(`{}`)},
			Status: domain.SessionRunning, CreatedAt: at, Labels: map[string]string{domain.LabelIngress: ingress}}
		root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
		chip, needs := "", false
		switch i % 6 {
		case 0, 1:
			o := bigOutcomes[(i/6)%len(bigOutcomes)]
			status := "none"
			if o != nil {
				status = o.Status
			}
			ses.Outcome = o
			if i%6 == 0 {
				ses.Status, ses.ClosedAt, chip = domain.SessionClosed, &now, "closed"
				w.closedBy[status]++
			} else {
				ses.Status, chip = domain.SessionArchived, "archived"
				ses.Archive = &domain.SessionArchive{At: now, Outcome: o}
				w.archBy[status]++
			}
			root.Status = domain.AgentClosed
		case 2:
			chip = "idle"
		case 3:
			root.Projection, chip, needs = held, "waiting", true
		case 4:
			root.Status, chip, needs = domain.AgentParked, "parked", true
		case 5:
			root.Epoch, root.LeaseHolder, root.LeaseExpiresAt, chip = 1, "node-a", &lease, "running"
		}
		require.NoError(t, w.coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
		w.counts[chip]++
		w.revs[rev]++
		if ses.Status == domain.SessionRunning {
			w.running[rev]++
		}
		if needs {
			w.needsMe++
		}
	}
	w.views = usecase.AppViews{Env: usecase.EnvViews{Catalog: w.cat, Clock: fixedClock{now}, Answers: usecase.CallAnswers{Coord: w.coord, Clock: fixedClock{now}},
		Apps: func(context.Context) ([]usecase.AppSummary, error) {
			return []usecase.AppSummary{{App: "care", LatestRevision: 2, LatestVersion: "2.0.0"}}, nil
		}}, Coord: w.coord}
	return w
}

func nonZero(m map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range m {
		if v != 0 {
			out[k] = v
		}
	}
	return out
}

// Past the old bound the counts, the split by outcome, the total and the
// opened strip are exact, and nothing is served about truncation.
func TestAppSessions_ExactPastTheOldScanBound(t *testing.T) {
	w := newBigWorld(t)
	ctx := context.Background()
	v, err := w.views.Sessions(ctx, "care", usecase.AppSessionsQuery{})
	require.NoError(t, err)
	assert.Equal(t, usecase.AppSessionCounts{Running: w.counts["running"], Idle: w.counts["idle"], Waiting: w.counts["waiting"], Parked: w.counts["parked"],
		Closed: w.counts["closed"], Archived: w.counts["archived"], NeedsMe: w.needsMe}, v.Counts)
	assert.Equal(t, bigSessions, v.Total)
	assert.Equal(t, nonZero(w.closedBy), nonZero(outcomesMap(v.ClosedBy)))
	assert.Equal(t, nonZero(w.archBy), nonZero(outcomesMap(v.ArchivedBy)))
	require.NotNil(t, v.Opened)
	by, all := openedTotals(v)
	assert.Equal(t, bigSessions, all, "every match is in a bucket or older")
	assert.Zero(t, v.Opened.Older)
	assert.Equal(t, map[string]int{"running": v.Counts.Running, "idle": v.Counts.Idle, "waiting": v.Counts.Waiting, "parked": v.Counts.Parked,
		"closed": v.Counts.Closed, "archived": v.Counts.Archived}, by)
	closedBy, archivedBy := openedOutcomeTotals(t, v, "big")
	assert.Equal(t, outcomesMap(v.ClosedBy), closedBy)
	assert.Equal(t, outcomesMap(v.ArchivedBy), archivedBy)
	require.NotNil(t, v.Head.Since)
	assert.Equal(t, w.now.Add(-bigSessions*time.Minute), *v.Head.Since)
	assert.Equal(t, 1, v.Placements)
	assert.Len(t, v.Rows, usecase.DefaultAppSessionsLimit)
	require.NotNil(t, v.Next)

	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var served map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &served))
	assert.NotContains(t, served, "truncated")
	var opened map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(served["opened"], &opened))
	assert.NotContains(t, opened, "complete_from")
	var facets map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(served["facets"], &facets))
	assert.NotContains(t, facets, "more_partitions", "omitted when false")

	// a page walk reaches every session once, newest first
	seen := map[string]bool{}
	after, last := "", ""
	for {
		p, err := w.views.Sessions(ctx, "care", usecase.AppSessionsQuery{Limit: 500, After: after})
		require.NoError(t, err)
		for _, r := range p.Rows {
			assert.False(t, seen[r.ID], r.ID)
			assert.Greater(t, r.ID, last, "newest first: the ids climb as the minutes go back")
			seen[r.ID], last = true, r.ID
		}
		if p.Next == nil {
			break
		}
		after = p.Next.After
	}
	assert.Len(t, seen, bigSessions)
}

// The filters through the view, each on the big world: state, ingress,
// revision, text (ASCII folding only), outcome, opened_within, needs_me,
// and paging with after under a state filter.
func TestAppSessions_TheFiltersThroughTheStore(t *testing.T) {
	w := newBigWorld(t)
	ctx := context.Background()
	get := func(q usecase.AppSessionsQuery) usecase.AppSessionsView {
		t.Helper()
		q.Limit = 500
		v, err := w.views.Sessions(ctx, "care", q)
		require.NoError(t, err)
		return v
	}
	base := get(usecase.AppSessionsQuery{})

	// a state narrows the rows and the total, never the counts
	v := get(usecase.AppSessionsQuery{States: []string{"waiting", "parked"}})
	assert.Equal(t, w.counts["waiting"]+w.counts["parked"], v.Total)
	assert.Equal(t, base.Counts, v.Counts)
	for _, r := range v.Rows {
		assert.Contains(t, []string{"waiting", "parked"}, r.State)
	}
	assert.Equal(t, base.Opened, v.Opened)

	// an ingress: every third session opened through beta
	v = get(usecase.AppSessionsQuery{Ingress: "beta"})
	assert.Equal(t, bigSessions/3, v.Total)
	for _, r := range v.Rows {
		assert.Equal(t, "beta", r.Ingress)
	}
	assert.Equal(t, bigSessions/3, v.Counts.Running+v.Counts.Idle+v.Counts.Waiting+v.Counts.Parked+v.Counts.Closed+v.Counts.Archived)

	// a revision
	v = get(usecase.AppSessionsQuery{Revision: 2})
	assert.Equal(t, w.revs[2], v.Total)
	for _, r := range v.Rows {
		assert.Equal(t, 2, r.Revision)
	}

	// the text: an external id folded by ASCII, an id prefix, a literal
	v = get(usecase.AppSessionsQuery{Text: "ext-17"})
	var got []string
	for _, r := range v.Rows {
		got = append(got, r.ExternalID)
	}
	assert.Len(t, got, 11, "Ext-17 and Ext-170..Ext-179 (Ext-1700 is past the 1200)")
	v = get(usecase.AppSessionsQuery{Text: "S0012"})
	assert.Equal(t, 1, v.Total, "an id prefix, folded")
	v = get(usecase.AppSessionsQuery{Text: "100%"})
	assert.Zero(t, v.Total, "a % is itself")

	// the outcome: closed and archived only
	v = get(usecase.AppSessionsQuery{Outcome: domain.OutcomeFailed})
	assert.Equal(t, w.closedBy["failed"]+w.archBy["failed"], v.Total)
	assert.Equal(t, w.closedBy["failed"], v.Counts.Closed)
	for _, r := range v.Rows {
		require.NotNil(t, r.Outcome)
		assert.Equal(t, domain.OutcomeFailed, r.Outcome.Status)
	}

	// opened within: the last hour is the newest 60
	v = get(usecase.AppSessionsQuery{OpenedWithin: time.Hour})
	assert.Equal(t, 60, v.Total)
	assert.Equal(t, 300, v.Opened.StepSeconds, "not a named window: the ladder from the oldest match, an hour back")
	assert.Zero(t, v.Opened.Older)

	// needs me
	v = get(usecase.AppSessionsQuery{NeedsMe: true})
	assert.Equal(t, w.needsMe, v.Total)
	assert.Equal(t, w.needsMe, v.Counts.NeedsMe)
	assert.Equal(t, w.counts["waiting"], v.Counts.Waiting)
	assert.Equal(t, w.counts["parked"], v.Counts.Parked)
	assert.Zero(t, v.Counts.Idle+v.Counts.Closed)

	// paging with after under a state filter: every closed session once,
	// whatever the page size
	seen := map[string]bool{}
	after := ""
	for pages := 0; ; pages++ {
		require.Less(t, pages, 100)
		p, err := w.views.Sessions(ctx, "care", usecase.AppSessionsQuery{States: []string{"closed"}, Limit: 70, After: after})
		require.NoError(t, err)
		for _, r := range p.Rows {
			assert.Equal(t, "closed", r.State)
			assert.False(t, seen[r.ID])
			seen[r.ID] = true
		}
		if p.Next == nil {
			break
		}
		assert.Len(t, p.Rows, 70)
		after = p.Next.After
	}
	assert.Len(t, seen, w.counts["closed"])

	// an after that is no session of the app starts from the newest
	p, err := w.views.Sessions(ctx, "care", usecase.AppSessionsQuery{Limit: 3, After: "nope"})
	require.NoError(t, err)
	require.Len(t, p.Rows, 3)
	assert.Equal(t, "s0000", p.Rows[0].ID)

	// a read by id
	one, err := w.views.Sessions(ctx, "care", usecase.AppSessionsQuery{ID: "s0003"})
	require.NoError(t, err)
	require.Len(t, one.Rows, 1)
	assert.Equal(t, "waiting", one.Rows[0].State)
	assert.Equal(t, 1, one.Total)
	assert.Nil(t, one.Opened)
	_, err = w.views.Sessions(ctx, "care", usecase.AppSessionsQuery{ID: "nope"})
	assert.True(t, domain.HasCode(err, "not_found.session"))
}

// The ASCII fold leaves other letters exact: a non-ASCII capital is not
// matched by its lower-case form, and an ASCII one is.
func TestAppSessions_TextFoldsAsciiOnly(t *testing.T) {
	w := newBigWorld(t)
	ctx := context.Background()
	ses := domain.Session{ID: "u1", ExternalID: "ÉCOLE-7", Definition: domain.Definition{App: "care", Revision: 1, Params: []byte(`{}`)}, Status: domain.SessionRunning, CreatedAt: w.now}
	root := domain.Agent{ID: "u1-root", SessionID: "u1", DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: w.now.Add(time.Hour), CreatedAt: w.now}
	require.NoError(t, w.coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	for text, want := range map[string]int{"École": 1, "ÉCOLE": 1, "École-7": 1, "ÉcOlE": 1, "cole-7": 1, "COLE-7": 1, "école": 0, "é": 0} {
		v, err := w.views.Sessions(ctx, "care", usecase.AppSessionsQuery{Text: text})
		require.NoError(t, err, text)
		assert.Equal(t, want, v.Total, text)
	}
}

// facets.ingresses and facets.revisions are the catalog's, whatever the
// sessions pinned: an ingress and a revision no session used are listed.
func TestAppSessions_FacetsComeFromTheCatalog(t *testing.T) {
	w := newBigWorld(t)
	ctx := context.Background()
	catalogtest.Publish(t, w.cat, "care", json.RawMessage(revManifest), []byte("c")) // r3: no session pins it
	require.NoError(t, w.cat.PutIngress(ctx, catalog.Ingress{App: "care", Name: "canary", Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 3}, UpdatedAt: w.now}))
	v, err := w.views.Sessions(ctx, "care", usecase.AppSessionsQuery{Revision: 1})
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2, 3}, v.Facets.Revisions, "r3 no session pinned, and the filter does not narrow the facets")
	assert.Equal(t, []string{"beta", "canary", "latest"}, v.Facets.Ingresses)
	assert.Empty(t, v.Facets.Partitions)
	assert.False(t, v.Facets.MorePartitions)
}

// Two callers read one session that holds a call only one of them may
// answer: the counts are the same, each row's may_answer is its caller's.
func TestAppSessions_TwoCallersOneSessionOneAnswers(t *testing.T) {
	w := newNeedStateWorld(t, &domain.CallAddressee{Operators: true})
	read := func(id domain.Identity) usecase.AppSessionsView {
		v, err := w.app.Sessions(as(id), "care", usecase.AppSessionsQuery{})
		require.NoError(t, err)
		return v
	}
	op, other := read(employee), read(customer)
	assert.Equal(t, op.Counts, other.Counts)
	assert.Equal(t, 1, op.Counts.NeedsMe, "the held call's session; the parked root is in the same session")
	assert.Equal(t, op.Total, other.Total)
	may := func(v usecase.AppSessionsView) (held bool) {
		require.Len(t, v.Rows, 1)
		for _, n := range v.Rows[0].NeedsMe {
			if n.Kind == "held" {
				return n.MayAnswer
			}
		}
		t.Fatal("no held need")
		return false
	}
	assert.True(t, may(op), "an operator answers an operators' call")
	assert.False(t, may(other), "its creator may not")
}

// view/revisions counts the sessions pinning each revision and those
// running, exactly, past the old bound.
func TestRevisionsView_PinnedAndRunningPastTheOldBound(t *testing.T) {
	w := newBigWorld(t)
	v, err := w.views.Revisions(context.Background(), "care")
	require.NoError(t, err)
	require.Len(t, v.Revisions, 2)
	for _, r := range v.Revisions {
		assert.Equal(t, usecase.RevisionSessions{Pinned: w.revs[r.Number], Running: w.running[r.Number]}, r.Sessions, "r%d", r.Number)
	}
	assert.Greater(t, w.revs[1]+w.revs[2], 1000)
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	assert.False(t, strings.Contains(string(raw), `"truncated"`))
}
