package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// An app's row counts the sessions that need someone as view/sessions'
// counts.needs_me counts them (console ask E3): a session with two held
// calls is two items on needs_me and one session on needs_me_sessions
// (views/home) and needs_me.sessions (views/apps), the number the row's
// link to the sessions filtered by needs lands on.
func TestNeedsMeSessions_TheAppsRowCountsSessionsAsTheListDoes(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	coord, views := sessionsFixture(t, now)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	two := domain.ProjectAgent(domain.WithHeld(nil, &domain.HoldState{Calls: []domain.HeldCall{
		{CallID: "c1", Tool: "refund", Reason: domain.HoldApproval, RequestedAt: day.Add(time.Hour)},
		{CallID: "c2", Tool: "refund", Reason: domain.HoldApproval, RequestedAt: day.Add(2 * time.Hour)},
	}}))
	snap := coord.snaps["s1"]
	snap.Agents[0].Projection = two
	coord.snaps["s1"] = snap
	views.Env.Coord = coord
	views.Env.Nodes = func(context.Context) ([]usecase.NodeStatus, error) { return nil, nil }
	ctx := context.Background()

	list, err := views.Sessions(ctx, "care", usecase.AppSessionsQuery{})
	require.NoError(t, err)
	require.Equal(t, 1, list.Counts.NeedsMe, "view/sessions counts sessions")

	home, err := views.Env.Home(ctx, usecase.DayQuery{})
	require.NoError(t, err)
	require.Len(t, home.Apps, 1)
	assert.Equal(t, 2, home.Apps[0].NeedsMe, "needs_me counts the items: two held calls")
	assert.Equal(t, list.Counts.NeedsMe, home.Apps[0].NeedsMeSessions, "needs_me_sessions counts what the list counts")

	apps, err := views.Env.AppsList(ctx, usecase.EnvAppsQuery{})
	require.NoError(t, err)
	require.Len(t, apps.Apps, 1)
	assert.Equal(t, 2, apps.Apps[0].NeedsMe.Held)
	assert.Equal(t, list.Counts.NeedsMe, apps.Apps[0].NeedsMe.Sessions, "needs_me.sessions counts what the list counts")
}

// A needs-me item carries its session's labels (console ask A1), as the
// session list's row carries them: the hub's, the app's overview's and
// views/apps' items.
func TestNeedsMe_TheItemsCarryTheSessionsLabels(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	coord, views := sessionsFixture(t, now)
	snap := coord.snaps["s1"]
	snap.Session.Labels = map[string]string{domain.LabelIngress: "latest", usecase.LabelName: "the refund"}
	coord.snaps["s1"] = snap
	views.Env.Coord = coord
	views.Env.Nodes = func(context.Context) ([]usecase.NodeStatus, error) { return nil, nil }
	ctx := context.Background()
	want := []usecase.SessionLabel{{Key: domain.LabelIngress, Value: "latest"}, {Key: usecase.LabelName, Value: "the refund"}}

	home, err := views.Env.Home(ctx, usecase.DayQuery{})
	require.NoError(t, err)
	require.Len(t, home.NeedsMe, 2)
	assert.Equal(t, "s1", home.NeedsMe[0].Session, "newest first")
	assert.Equal(t, want, home.NeedsMe[0].Labels, "views/home needs_me[]")
	assert.Equal(t, "s3", home.NeedsMe[1].Session)
	assert.Equal(t, []usecase.SessionLabel{}, home.NeedsMe[1].Labels, "a session without labels: an empty list, as the list's row")

	o, err := views.Overview(ctx, "care", usecase.DayQuery{})
	require.NoError(t, err)
	require.Len(t, o.NeedsMe, 1)
	assert.Equal(t, want, o.NeedsMe[0].Labels, "view/overview needs_me[]")

	one, err := views.Env.AppsList(ctx, usecase.EnvAppsQuery{App: "care"})
	require.NoError(t, err)
	require.Len(t, one.Apps[0].Items.Sessions, 1)
	assert.Equal(t, want, one.Apps[0].Items.Sessions[0].Labels, "views/apps items.sessions[]")
}
