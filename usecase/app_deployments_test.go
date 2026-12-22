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

// view/deployments: per ingress its target as routes with the revision
// and release each gives now, what it exposes, its outbound target with
// the dead letters to it, its traffic today, its log, and the schedules
// posting through it; the role map.
func TestAppDeployments_EveryIngress(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	act := activityFixture(now)
	act.sessions[0].Labels = map[string]string{domain.LabelIngress: "beta"}
	snap := act.snaps["s1"]
	snap.Session = act.sessions[0]
	act.snaps["s1"] = snap
	cat := catmem.New()
	ctx := context.Background()
	rev := catalogtest.Publish(t, cat, "care", json.RawMessage(`{"app":"care","roots":["front"],"agents":{"front":{}},"session":{"exposed":["front"]}}`), []byte("a"))
	require.NoError(t, cat.PutIngress(ctx, catalog.Ingress{App: "care", Name: "beta", Target: catalog.IngressTarget{Kind: catalog.IngressSplit, Split: []catalog.IngressShare{{Label: "latest", Weight: 90}, {Revision: rev.Number, Weight: 10}}},
		Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://hooks.example.com/x"}, UpdatedBy: "ops", UpdatedAt: now.Add(-time.Hour)}))
	views := usecase.AppViews{Env: usecase.EnvViews{
		Apps: func(context.Context) ([]usecase.AppSummary, error) {
			return []usecase.AppSummary{{App: "care", LatestRevision: rev.Number, Exposed: []domain.ExposedRoot{{Root: "front"}}, Agents: []usecase.AppAgent{{Name: "front", Kind: "agent"}},
				Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience(domain.AudienceCustomer)}}}}, nil
		},
		Webhooks: func(context.Context, time.Time) ([]usecase.DeadLetterGroup, error) {
			return []usecase.DeadLetterGroup{{App: "care", Ingress: "beta", Count: 3, FirstAt: now.Add(-2 * time.Hour), LastError: "503"}}, nil
		},
		Coord: act, Catalog: cat, Clock: fixedClock{now}},
		Schedules: func(context.Context, string) (usecase.ReadSchedulesResult, error) {
			return usecase.ReadSchedulesResult{App: "care", Schedules: []usecase.ScheduleView{{Name: "nightly", Spec: "0 3 * * *", Ingress: "beta", Overlap: "skip", Armed: true,
				Firings: []usecase.ScheduleFiring{{Outcome: "ok"}, {Outcome: "failed"}, {Outcome: "failed"}}}}}, nil
		}}
	v, err := views.Deployments(ctx, "care", usecase.DeploymentsQuery{})
	require.NoError(t, err)
	assert.Equal(t, "24h", v.Window)
	assert.Equal(t, []usecase.DeployRole{{Role: "customer", Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceCustomer)}}}, v.Roles)
	var beta, latest *usecase.DeployIngress
	for i := range v.Ingresses {
		switch v.Ingresses[i].Name {
		case "beta":
			beta = &v.Ingresses[i]
		case "latest":
			latest = &v.Ingresses[i]
		}
	}
	require.NotNil(t, beta)
	require.NotNil(t, latest)
	assert.True(t, latest.System)
	assert.Equal(t, []usecase.DeployRoute{{Via: "latest", Revision: rev.Number, Release: rev.ReleaseVersion}}, latest.Target.Routes)
	assert.Equal(t, usecase.DeployTarget{Kind: catalog.IngressSplit, Routes: []usecase.DeployRoute{
		{Via: "latest", Revision: rev.Number, Release: rev.ReleaseVersion, Weight: 90}, {Revision: rev.Number, Release: rev.ReleaseVersion, Weight: 10}}}, beta.Target)
	require.NotNil(t, beta.Outbound)
	assert.Equal(t, "hooks.example.com", beta.Outbound.Host)
	assert.EqualValues(t, 3, beta.Outbound.DeadLetters)
	assert.Equal(t, usecase.DeployTraffic{Open: 1, OpenedToday: 1, StepsPerSecond: 1.0 / 60}, beta.Traffic)
	require.NotNil(t, beta.Created)
	assert.Equal(t, "ops", beta.Created.By)
	require.Len(t, beta.Schedules, 1)
	assert.Equal(t, 2, beta.Schedules[0].Failing)
	assert.True(t, beta.Entrances.All)
	require.Len(t, beta.Entrances.Roots, 1)

	_, err = views.Deployments(ctx, "nope", usecase.DeploymentsQuery{})
	assert.True(t, domain.HasCode(err, "not_found"))
}
