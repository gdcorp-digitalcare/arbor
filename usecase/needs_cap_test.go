package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/usecase"
)

// The three views that list every need of many sessions (the app's
// view/overview needs_me, views/home needs_me, views/apps items.sessions of
// one app) list at most usecase.NeedsListed of them, the newest first, with
// the total beside the list, and read each need's state for the listed
// needs only (a ruling on pull request 264: no view costs reads that grow
// with every session of the app).

func capViews(e *env, cs *countingStore) (usecase.EnvViews, usecase.AppViews) {
	env := usecase.EnvViews{Answers: usecase.CallAnswers{Coord: cs, Clock: e.clock}, Clock: e.clock, Coord: cs, Catalog: e.cat,
		Apps: func(context.Context) ([]usecase.AppSummary, error) {
			return []usecase.AppSummary{{App: "care", LatestRevision: 1, LatestVersion: "1.0.0"}}, nil
		},
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) { return nil, nil }}
	return env, usecase.AppViews{Env: env, Coord: cs}
}

// capRead is a view's listed needs and its total.
type capRead struct {
	needs []usecase.SessionNeedIn
	total int
}

func capReads(t *testing.T, e *env, cs *countingStore) map[string]capRead {
	t.Helper()
	ctx := as(employee)
	env, app := capViews(e, cs)
	out := map[string]capRead{}
	ao, err := app.Overview(ctx, "care", usecase.DayQuery{})
	require.NoError(t, err)
	out["app view/overview"] = capRead{ao.NeedsMe, ao.NeedsMeTotal}
	home, err := env.Home(ctx, usecase.DayQuery{})
	require.NoError(t, err)
	out["env views/home"] = capRead{home.NeedsMe, home.NeedsMeTotal}
	apps, err := env.AppsList(ctx, usecase.EnvAppsQuery{App: "care"})
	require.NoError(t, err)
	out["env views/apps"] = capRead{apps.Apps[0].Items.Sessions, apps.Apps[0].Items.SessionsTotal}
	return out
}

func TestNeedsCap_SixtySessionsListFiftyNewestFirstWithTheTotal(t *testing.T) {
	e := newEnv(t)
	cs := &countingStore{CoordinationStore: e.coord, n: map[string]int{}}
	held := seedSessions(t, e, 60, 1)
	require.Len(t, held, 60)
	env, app := capViews(e, cs)
	ctx := as(employee)
	views := map[string]func() capRead{
		"app view/overview": func() capRead {
			v, err := app.Overview(ctx, "care", usecase.DayQuery{})
			require.NoError(t, err)
			return capRead{v.NeedsMe, v.NeedsMeTotal}
		},
		"env views/home": func() capRead {
			v, err := env.Home(ctx, usecase.DayQuery{})
			require.NoError(t, err)
			return capRead{v.NeedsMe, v.NeedsMeTotal}
		},
		"env views/apps": func() capRead {
			v, err := env.AppsList(ctx, usecase.EnvAppsQuery{App: "care"})
			require.NoError(t, err)
			return capRead{v.Apps[0].Items.Sessions, v.Apps[0].Items.SessionsTotal}
		},
	}
	require.Equal(t, 50, usecase.NeedsListed)
	for name, run := range views {
		cs.reset()
		got := run()
		calls := cs.snapshot()
		require.Len(t, got.needs, 50, name)
		assert.Equal(t, 60, got.total, name)
		for i, n := range got.needs {
			assert.Equal(t, held[59-i], n.Session, "%s: newest first, the hold's time (item %d)", name, i)
			assert.Equal(t, usecase.CallWaiting, n.State, "%s: state is read for the listed", name)
		}
		assert.LessOrEqual(t, calls["PeekDue"], 50, name)
		assert.LessOrEqual(t, calls["ActorLedger"], 50, name)
		assert.Equal(t, 50, calls["PeekDue"], name)
	}
}

func TestNeedsCap_UnderTheCapEveryNeedIsListedWithItsStateAndTheTotalIsTheLength(t *testing.T) {
	e := newEnv(t)
	cs := &countingStore{CoordinationStore: e.coord, n: map[string]int{}}
	held := seedSessions(t, e, 5, 1)
	cs.reset()
	for name, r := range capReads(t, e, cs) {
		require.Len(t, r.needs, 5, name)
		assert.Equal(t, 5, r.total, name)
		assert.Equal(t, held[4], r.needs[0].Session, name+": newest first")
		for _, n := range r.needs {
			assert.Equal(t, usecase.CallWaiting, n.State, name)
		}
	}
}
