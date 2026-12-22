package usecase_test

import (
	"context"
	"encoding/json"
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

// views/apps is every app by name: what is live and who published it, the
// newest ingress move, each ingress with the revision it resolves to, the
// exposed roots with their kinds, the day's figures and the tally of what
// waits on a human in the sessions and outside them; for one app its
// items too.
func TestEnvApps_EveryAppByName(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	act := activityFixture(now)
	cat := catmem.New()
	ctx := context.Background()
	rev := catalogtest.Publish(t, cat, "care", json.RawMessage(`{"app":"care","roots":["front"],"agents":{"front":{},"desk":{"kind":"actor","instance":"participant"}},"session":{"exposed":["front","desk"]}}`), []byte("a"))
	require.NoError(t, cat.PutIngress(ctx, catalog.Ingress{App: "care", Name: "beta", Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: rev.Number}, Public: true, UpdatedBy: "ops", UpdatedAt: now.Add(-time.Hour)}))
	views := usecase.EnvViews{
		Apps: func(context.Context) ([]usecase.AppSummary, error) {
			return []usecase.AppSummary{{App: "desk"}, {App: "care", LatestRevision: rev.Number, LatestVersion: "1.0.0",
				Exposed: []domain.ExposedRoot{{Root: "front"}, {Root: "desk"}},
				Agents:  []usecase.AppAgent{{Name: "desk", Kind: domain.DefinitionActor, Instance: "participant"}, {Name: "front", Kind: domain.DefinitionAgent}}}}, nil
		},
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) {
			return []usecase.NodeStatus{{NodeReflection: domain.NodeReflection{ID: "n1", Seen: now, Version: domain.NodeVersion{Version: "0.4.0"}}}}, nil
		},
		Schedules: func(context.Context) ([]usecase.FailingSchedule, error) {
			return []usecase.FailingSchedule{{App: "care", Name: "nightly", Streak: 3, Since: now.Add(-3 * time.Hour), LastAt: now}}, nil
		},
		Sheet: func(_ context.Context, app string) (usecase.Sheet, error) {
			return usecase.Sheet{Sections: []usecase.SheetSection{{Key: usecase.SheetAbout, Text: "# Care\n\nA care desk.\nMore."}}}, nil
		},
		Coord: act, Catalog: cat, Clock: fixedClock{now},
	}
	v, err := views.AppsList(ctx, usecase.EnvAppsQuery{})
	require.NoError(t, err)
	assert.Equal(t, usecase.EnvListHead{Version: "0.4.0", Health: "healthy"}, v.Head)
	require.Len(t, v.Apps, 2)
	care, desk := v.Apps[0], v.Apps[1]
	assert.Equal(t, "care", care.Name, "by name")
	assert.Equal(t, "serving", care.State)
	assert.Equal(t, "A care desk.", care.Summary, "no declared summary: the About's first sentence")
	require.NotNil(t, care.Live)
	assert.Equal(t, rev.Number, care.Live.Revision)
	require.NotNil(t, care.LastDeploy)
	assert.Equal(t, "beta", care.LastDeploy.Ingress)
	assert.Contains(t, care.Ingresses, usecase.EnvAppsIngress{Name: "beta", Kind: catalog.IngressHTTP, Public: true, Revision: rev.Number})
	assert.Equal(t, []usecase.EnvAppsRoot{{Name: "front", Kind: "agent"}, {Name: "desk", Kind: "actor", Instanced: true}}, care.Roots)
	assert.Equal(t, usecase.EnvSessions{Live: 1, OpenedToday: 1}, care.Sessions)
	assert.Equal(t, usecase.EnvAppsTally{Held: 1, Schedule: 1, Sessions: 1}, care.NeedsMe)
	assert.EqualValues(t, 350, care.SpentMicros)
	assert.Equal(t, usecase.DayTurns{Turns: 2, Failed: 1}, care.Turns)
	assert.Nil(t, care.Items, "items only for one app")
	assert.Equal(t, usecase.EnvAppsTally{Failed: 1, Sessions: 1}, desk.NeedsMe, "a park whose retries are spent")
	assert.Empty(t, desk.Summary, "an unpublished app has no sheet read")

	one, err := views.AppsList(ctx, usecase.EnvAppsQuery{App: "care"})
	require.NoError(t, err)
	require.Len(t, one.Apps, 1)
	require.NotNil(t, one.Apps[0].Items)
	require.Len(t, one.Apps[0].Items.Sessions, 1)
	assert.Equal(t, "held", one.Apps[0].Items.Sessions[0].Kind)
	require.Len(t, one.Apps[0].Items.Outside, 1)
	assert.Equal(t, "schedule", one.Apps[0].Items.Outside[0].Kind)
	_, err = views.AppsList(ctx, usecase.EnvAppsQuery{App: "nope"})
	assert.True(t, domain.HasCode(err, "not_found"))
}
