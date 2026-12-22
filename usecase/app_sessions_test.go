package usecase_test

import (
	"context"
	"encoding/json"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/catalogtest"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// sessionsCoord is the activity fake answering the listing's filters and
// tally as a store does (the domain's rule over the rows it holds), the
// agents of a session read off its snapshot.
type sessionsCoord struct {
	*fakeActivity
}

func (f sessionsCoord) agentsOf(s domain.Session) []domain.Agent { return f.snaps[s.ID].Agents }

func (f sessionsCoord) FindSessions(_ context.Context, q domain.SessionFilter) ([]domain.Session, error) {
	if err := q.Check(); err != nil {
		return nil, err
	}
	var out []domain.Session
	for _, s := range f.sessions {
		if q.MatchesSession(s, func() []domain.Agent { return f.agentsOf(s) }) && q.MatchesStates(s, f.agentsOf(s)) {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if q.After != nil {
		var rest []domain.Session
		for _, s := range out {
			if s.CreatedAt.Before(q.After.CreatedAt) || s.CreatedAt.Equal(q.After.CreatedAt) && s.ID < q.After.ID {
				rest = append(rest, s)
			}
		}
		out = rest
	}
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func (f sessionsCoord) GetSession(_ context.Context, id string) (domain.Session, error) {
	for _, s := range f.sessions {
		if s.ID == id {
			return s, nil
		}
	}
	return domain.Session{}, domain.NotFound("session", id)
}

func (f sessionsCoord) TallySessions(_ context.Context, q domain.SessionFilter, t domain.TallyQuery) (domain.SessionTally, error) {
	return domain.TallyOf(f.sessions, f.agentsOf, q, t)
}

// LedgerSince is the empty ledger: the view reads no outcome from it.
func (f sessionsCoord) LedgerSince(context.Context, string, int64, int) ([]domain.LedgerEntry, error) {
	f.ledgers++
	return nil, nil
}

func sessionsFixture(t testing.TB, now time.Time) (sessionsCoord, usecase.AppViews) {
	act := activityFixture(now)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	archivedAt := day.Add(-24 * time.Hour)
	arch := domain.Session{ID: "eu.s5", ExternalID: "ticket-9", Definition: domain.Definition{App: "care", Revision: 1, Release: "0.9.0"}, Status: domain.SessionArchived,
		CreatedAt: day.Add(-200 * time.Hour), Outcome: &domain.Outcome{Status: "cancelled", EndReason: "terminated"}, Archive: &domain.SessionArchive{At: archivedAt, Outcome: &domain.Outcome{Status: "cancelled", EndReason: "terminated"}}, Labels: map[string]string{domain.LabelIngress: "beta"}}
	replay := domain.Session{ID: "s6", Definition: domain.Definition{App: "care"}, Kind: domain.SessionReplay, Status: domain.SessionRunning, CreatedAt: day.Add(time.Hour),
		ForkedFrom: &domain.ForkOrigin{Session: "s1", At: 4}}
	act.sessions = append(act.sessions, arch, replay)
	// s1 opened through latest on revision 2 with an external id
	act.sessions[0].ExternalID, act.sessions[0].Labels, act.sessions[0].Revision, act.sessions[0].Partition = "ORDER-42", map[string]string{domain.LabelIngress: "latest"}, 2, "acme"
	// the closes' outcomes, kept on their rows
	act.sessions[1].Outcome = &domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: "resolved"}
	act.sessions[3].Outcome = &domain.Outcome{Status: "failed", EndReason: "crashed"}
	snap := act.snaps["s1"]
	snap.Session = act.sessions[0]
	snap.Session.EntryAgent = "a1"
	act.snaps["s1"] = snap
	act.snaps["s2"] = domain.SessionSnapshot{Session: act.sessions[1]}
	act.snaps["s4"] = domain.SessionSnapshot{Session: act.sessions[3]}
	coord := sessionsCoord{fakeActivity: act}
	cat := catmem.New()
	// the app's two revisions and its ingresses, latest and beta: the facets are the catalog's
	catalogtest.Publish(t, cat, "care", json.RawMessage(revManifest), []byte("a"))
	catalogtest.Publish(t, cat, "care", json.RawMessage(revManifest), []byte("b"))
	require.NoError(t, cat.PutIngress(context.Background(), catalog.Ingress{App: "care", Name: "beta", Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 1}, UpdatedAt: now}))
	views := usecase.AppViews{Env: usecase.EnvViews{
		Apps: func(context.Context) ([]usecase.AppSummary, error) {
			return []usecase.AppSummary{{App: "care", LatestRevision: 2, LatestVersion: "1.0.0"}}, nil
		}, Catalog: cat, Clock: fixedClock{now}}, Coord: coord}
	return coord, views
}

// view/sessions lists an app's sessions newest first with the archived,
// each in its derived state, counted under every filter but the states;
// the facets; per row its outcome, what waits on a human, the root it
// addresses; the retention from the settings' defaults.
func TestAppSessions_TheListItsCountsAndFacets(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	_, views := sessionsFixture(t, now)
	ctx := context.Background()
	v, err := views.Sessions(ctx, "care", usecase.AppSessionsQuery{})
	require.NoError(t, err)
	assert.Equal(t, "serving", v.Head.State)
	assert.Equal(t, &usecase.AppSessionsLive{Ingress: "latest", Revision: 2, Release: "1.0.0"}, v.Head.Live)
	require.NotNil(t, v.Head.Retention.ArchiveAfterDays)
	assert.InDelta(t, 14, *v.Head.Retention.ArchiveAfterDays, 0.001, "the default")
	assert.Nil(t, v.Head.Retention.PurgeAfterDays, "kept for good")
	assert.Equal(t, usecase.AppSessionCounts{Waiting: 1, Closed: 2, Archived: 1, NeedsMe: 1}, v.Counts, "replays left out")
	assert.Equal(t, 4, v.Total)
	assert.Equal(t, []string{"beta", "latest"}, v.Facets.Ingresses)
	assert.Equal(t, []int{1, 2}, v.Facets.Revisions)
	assert.Equal(t, 2, v.Placements, "the default and eu")
	var ids []string
	for _, r := range v.Rows {
		ids = append(ids, r.ID)
	}
	assert.Equal(t, []string{"s1", "s2", "s4", "eu.s5"}, ids, "newest first")
	s1 := v.Rows[0]
	assert.Equal(t, "waiting", s1.State)
	require.Len(t, s1.NeedsMe, 1)
	assert.Equal(t, "front", s1.Root)
	assert.Equal(t, 1, s1.Participants.Count)
	assert.Equal(t, &domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: "resolved"}, v.Rows[1].Outcome)
	assert.Equal(t, "eu", v.Rows[3].Placement)
	require.NotNil(t, v.Rows[3].ArchivedAt)
	assert.Equal(t, &domain.Outcome{Status: "cancelled", EndReason: "terminated"}, v.Rows[3].Outcome, "an archived row keeps its outcome")

	// the filters: a state, the text, the outcome, the replays, one id
	w, err := views.Sessions(ctx, "care", usecase.AppSessionsQuery{States: []string{"closed"}})
	require.NoError(t, err)
	assert.Equal(t, 2, w.Total)
	assert.Equal(t, v.Counts, w.Counts, "a chip counts under every other filter")
	w, err = views.Sessions(ctx, "care", usecase.AppSessionsQuery{Text: "order-4"})
	require.NoError(t, err)
	require.Len(t, w.Rows, 1)
	assert.Equal(t, "s1", w.Rows[0].ID)
	w, err = views.Sessions(ctx, "care", usecase.AppSessionsQuery{Outcome: "failed"})
	require.NoError(t, err)
	require.Len(t, w.Rows, 1)
	assert.Equal(t, "s4", w.Rows[0].ID)
	w, err = views.Sessions(ctx, "care", usecase.AppSessionsQuery{Replays: true, NeedsMe: true, OpenedWithin: 24 * time.Hour})
	require.NoError(t, err)
	assert.Equal(t, 1, w.Total)
	w, err = views.Sessions(ctx, "care", usecase.AppSessionsQuery{Replays: true, States: []string{"idle"}})
	require.NoError(t, err)
	require.Len(t, w.Rows, 1)
	assert.Equal(t, domain.SessionReplay, w.Rows[0].Kind)
	assert.Equal(t, &usecase.AppSessionFork{ForkOrigin: domain.ForkOrigin{Session: "s1", At: 4}}, w.Rows[0].ForkedFrom, "no copies in its ledger: no fork step")
	w, err = views.Sessions(ctx, "care", usecase.AppSessionsQuery{ID: "eu.s5", States: []string{"running"}})
	require.NoError(t, err)
	require.Len(t, w.Rows, 1, "the drawer's read, whatever the filters say")

	// the pages
	p1, err := views.Sessions(ctx, "care", usecase.AppSessionsQuery{Limit: 3})
	require.NoError(t, err)
	require.Len(t, p1.Rows, 3)
	require.NotNil(t, p1.Next)
	p2, err := views.Sessions(ctx, "care", usecase.AppSessionsQuery{Limit: 3, After: p1.Next.After})
	require.NoError(t, err)
	require.Len(t, p2.Rows, 1)
	assert.Equal(t, "eu.s5", p2.Rows[0].ID)
	assert.Nil(t, p2.Next)

	_, err = views.Sessions(ctx, "care", usecase.AppSessionsQuery{States: []string{"asleep"}})
	assert.True(t, domain.HasCode(err, "req.invalid"))
	_, err = views.Sessions(ctx, "nope", usecase.AppSessionsQuery{})
	assert.True(t, domain.HasCode(err, "not_found"))
}

// view/sessions' rows and the overview's sessions band carry each
// session's labels, as the session views do (by key), so the console's
// name label names a session in a list.
func TestAppSessionRowsCarryTheirLabels(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	coord, views := sessionsFixture(t, now)
	coord.sessions[0].Labels[usecase.LabelName] = "the refund"
	ctx := context.Background()
	v, err := views.Sessions(ctx, "care", usecase.AppSessionsQuery{})
	require.NoError(t, err)
	assert.Equal(t, []usecase.SessionLabel{{Key: domain.LabelIngress, Value: "latest"}, {Key: usecase.LabelName, Value: "the refund"}}, v.Rows[0].Labels)
	assert.Equal(t, []usecase.SessionLabel{}, v.Rows[1].Labels, "none: an empty list")
	views.Env.Coord = coord // the overview's band reads the environment's
	o, err := views.Overview(ctx, "care", usecase.DayQuery{})
	require.NoError(t, err)
	var row *usecase.AppSessionRow
	for i := range o.Sessions.Rows {
		if o.Sessions.Rows[i].ID == "s1" {
			row = &o.Sessions.Rows[i]
		}
	}
	require.NotNil(t, row, "s1 is live")
	assert.Contains(t, row.Labels, usecase.SessionLabel{Key: usecase.LabelName, Value: "the refund"})
}

// A page's rows are read whole in one call for all of them, not one a row:
// one SessionSnapshot names every session of the page.
func TestAppSessionsHydrateTheirPageInOneSnapshotCall(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	coord, views := sessionsFixture(t, now)
	v, err := views.Sessions(context.Background(), "care", usecase.AppSessionsQuery{})
	require.NoError(t, err)
	require.Len(t, v.Rows, 4)
	require.Len(t, coord.asked, 1, "one call for the page: %+v", coord.asked)
	want := make([]string, 0, len(v.Rows))
	for _, r := range v.Rows {
		want = append(want, r.ID)
	}
	assert.ElementsMatch(t, want, coord.asked[0].SessionIDs)
}
