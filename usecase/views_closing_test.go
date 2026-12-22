package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A session stuck in closing that opened before the day before is live:
// the environment's views count it and list its need, as view/sessions does.
func TestAClosingSessionOlderThanADayStillNeedsMeOnTheEnvironmentsViews(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	act := activityFixture(now)
	held := domain.ProjectAgent(domain.WithHeld(nil, &domain.HoldState{Calls: []domain.HeldCall{{CallID: "c9", Tool: "refund", Reason: domain.HoldApproval, RequestedAt: day.Add(-47 * time.Hour)}}}))
	stuck := domain.Session{ID: "s5", Definition: domain.Definition{App: "care"}, Status: domain.SessionClosing, CreatedAt: day.Add(-72 * time.Hour)}
	act.sessions = append(act.sessions, stuck)
	act.snaps["s5"] = domain.SessionSnapshot{Session: stuck, Agents: []domain.Agent{{ID: "a5", DefinitionURN: "care:front:1", Status: domain.AgentRunning, Projection: held}}}
	env := usecase.EnvViews{Apps: func(context.Context) ([]usecase.AppSummary, error) { return []usecase.AppSummary{{App: "care"}}, nil },
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) { return nil, nil }, Coord: act, Catalog: catmem.New(), Clock: fixedClock{now}}
	ctx := domain.WithIdentity(context.Background(), employee)

	home, err := env.Home(ctx, usecase.DayQuery{})
	require.NoError(t, err)
	var listed bool
	for _, n := range home.NeedsMe {
		if n.Session == "s5" {
			listed = true
		}
	}
	assert.True(t, listed, "views/home needs_me lists the closing session's need")
	var care usecase.EnvApp
	for _, a := range home.Apps {
		if a.Name == "care" {
			care = a
		}
	}
	assert.Equal(t, 2, care.NeedsMeSessions, "the app's row counts the closing session (s1 and s5)")

	apps, err := env.AppsList(ctx, usecase.EnvAppsQuery{App: "care"})
	require.NoError(t, err)
	require.NotNil(t, apps.Apps[0].Items)
	var inItems bool
	for _, n := range apps.Apps[0].Items.Sessions {
		if n.Session == "s5" {
			inItems = true
		}
	}
	assert.True(t, inItems, "views/apps items lists it")
}
