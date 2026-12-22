package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// An interrupted call (in flight when its node restarted, its tool's
// interrupted setting ask: domain.HeldCall.Interrupted) says so on every
// list of what waits on a human, so the console asks the runtime's
// question and never Approve and Deny (console ask S21): the session's
// Overview and actor page, the app's Overview and sessions, the
// environment's home and its apps' items.

// interrupted marks the held call c1 interrupted.
func interrupted(at time.Time) json.RawMessage {
	return domain.ProjectAgent(domain.WithHeld(nil, &domain.HoldState{Calls: []domain.HeldCall{{CallID: "c1", Tool: "refund", Reason: domain.HoldApproval,
		Interrupted: true, Prompt: domain.InterruptedPrompt("refund"), RequestedAt: at}}}))
}

func TestAnInterruptedNeedSaysSoOnTheSessionsViews(t *testing.T) {
	f := newViewFixture()
	f.get.Agents[2].Projection = interrupted(f.now.Add(-8 * time.Minute))
	c := domain.SessionCaller(employee, f.session)
	v, err := f.views().Overview(context.Background(), c)
	require.NoError(t, err)
	require.Equal(t, "held", v.NeedsMe[0].Kind)
	assert.True(t, v.NeedsMe[0].Interrupted, "view/overview needs_me[]")
	b, err := json.Marshal(v.NeedsMe[0])
	require.NoError(t, err)
	assert.Contains(t, string(b), `"interrupted":true`)

	a, err := f.views().Actor(context.Background(), c, "scout-1")
	require.NoError(t, err)
	require.Len(t, a.Needs, 1)
	assert.True(t, a.Needs[0].Interrupted, "the actor view's needs[]")

	plain := newViewFixture()
	v, err = plain.views().Overview(context.Background(), domain.SessionCaller(employee, plain.session))
	require.NoError(t, err)
	assert.False(t, v.NeedsMe[0].Interrupted)
	b, err = json.Marshal(v.NeedsMe[0])
	require.NoError(t, err)
	assert.NotContains(t, string(b), `"interrupted"`, "omitted when false, as the held call serialises it")
}

func TestAnInterruptedNeedSaysSoOnTheAppsAndTheEnvironmentsViews(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	act := activityFixture(now)
	snap := act.snaps["s1"]
	snap.Agents[0].Projection = interrupted(day.Add(time.Hour))
	act.snaps["s1"] = snap
	env := usecase.EnvViews{Apps: func(context.Context) ([]usecase.AppSummary, error) { return []usecase.AppSummary{{App: "care"}}, nil },
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) { return nil, nil }, Coord: act, Catalog: catmem.New(), Clock: fixedClock{now}}
	ctx := domain.WithIdentity(context.Background(), employee)
	heldIn := func(ns []usecase.SessionNeedIn) *usecase.SessionNeedIn {
		for i := range ns {
			if ns[i].Kind == "held" {
				return &ns[i]
			}
		}
		return nil
	}

	home, err := env.Home(ctx, usecase.DayQuery{})
	require.NoError(t, err)
	h := heldIn(home.NeedsMe)
	require.NotNil(t, h)
	assert.True(t, h.Interrupted, "views/home needs_me[]")
	b, err := json.Marshal(h)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"interrupted":true`, "on the embedded need's JSON")

	apps, err := env.AppsList(ctx, usecase.EnvAppsQuery{App: "care"})
	require.NoError(t, err)
	require.NotNil(t, apps.Apps[0].Items)
	h = heldIn(apps.Apps[0].Items.Sessions)
	require.NotNil(t, h)
	assert.True(t, h.Interrupted, "views/apps?app= items.sessions[]")

	app := usecase.AppViews{Env: env, Coord: sessionsCoord{fakeActivity: act}}
	o, err := app.Overview(ctx, "care", usecase.DayQuery{})
	require.NoError(t, err)
	h = heldIn(o.NeedsMe)
	require.NotNil(t, h)
	assert.True(t, h.Interrupted, "view/overview of the app needs_me[]")

	s, err := app.Sessions(ctx, "care", usecase.AppSessionsQuery{})
	require.NoError(t, err)
	var found bool
	for _, r := range s.Rows {
		for _, n := range r.NeedsMe {
			if n.Kind == "held" {
				found = true
				assert.True(t, n.Interrupted, "view/sessions rows[].needs_me[]")
			}
		}
	}
	assert.True(t, found, "the app's sessions list the held need")
}
