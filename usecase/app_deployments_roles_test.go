package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A5: on view/deployments each ingress's exposed roots say who may speak
// to each, from the revision the ingress resolves to now: the roles the
// root's gate takes (its participants) in that revision's manifest, and
// whom that revision's role map admits to each.
func TestAppDeployments_RolesPerRootPerIngress(t *testing.T) {
	now := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	cat := catmem.New()
	ctx := context.Background()
	customer := []domain.Admit{domain.AdmitAudience(domain.AudienceCustomer)}
	employee := []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)}
	publish := func(version string, manifest string, roles map[string][]domain.Admit) int {
		m := json.RawMessage(manifest)
		digest := domain.BundleHash(m, []byte(version))
		_, _, err := cat.PutBuild(ctx, catalog.Build{App: "care", Digest: digest, Manifest: m, Artifact: []byte(version), CreatedAt: now})
		require.NoError(t, err)
		_, err = cat.CreateRelease(ctx, catalog.Release{App: "care", Version: version, Digest: digest, CreatedAt: now})
		require.NoError(t, err)
		rev, err := cat.CreateRevision(ctx, catalog.Revision{App: "care", ReleaseVersion: version, SettingsVersion: 1, Settings: domain.AppSettings{App: "care", Version: 1, Roles: roles}, CreatedAt: now})
		require.NoError(t, err)
		return rev.Number
	}
	r1 := publish("1.0.0", `{"app":"care","roots":["front"],"agents":{"front":{"participants":["customer"]}},"session":{"roles":{"customer":{"principal":true,"max":1},"employee":{"max":3}},"exposed":["front"]}}`,
		map[string][]domain.Admit{"customer": customer})
	r2 := publish("2.0.0", `{"app":"care","roots":["front"],"agents":{"front":{"participants":["customer","employee"]}},"session":{"roles":{"customer":{"principal":true,"max":1},"employee":{"max":3}},"exposed":["front"]}}`,
		map[string][]domain.Admit{"customer": customer, "employee": employee})
	require.NoError(t, cat.PutLabel(ctx, catalog.Label{App: "care", Label: "latest", Revision: r2, UpdatedAt: now}))
	require.NoError(t, cat.PutIngress(ctx, catalog.Ingress{App: "care", Name: "beta", Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: r1}, UpdatedBy: "ops", UpdatedAt: now}))
	views := usecase.AppViews{Env: usecase.EnvViews{
		Apps: func(context.Context) ([]usecase.AppSummary, error) {
			return []usecase.AppSummary{{App: "care", LatestRevision: r2, Exposed: []domain.ExposedRoot{{Root: "front"}}, Agents: []usecase.AppAgent{{Name: "front", Kind: "agent"}}}}, nil
		},
		Catalog: cat, Clock: fixedClock{now}}}
	v, err := views.Deployments(ctx, "care", usecase.DeploymentsQuery{})
	require.NoError(t, err)
	roles := map[string][]usecase.DeployRole{}
	for _, in := range v.Ingresses {
		require.Len(t, in.Entrances.Roots, 1)
		roles[in.Name] = in.Entrances.Roots[0].Roles
	}
	assert.Equal(t, []usecase.DeployRole{{Role: "customer", Admits: customer}}, roles["beta"], "r1: the desk takes customers")
	assert.Equal(t, []usecase.DeployRole{{Role: "customer", Admits: customer}, {Role: "employee", Admits: employee}}, roles["latest"], "r2: and employees")
}

// A6/E4: the node's public origin on view/deployments (and views/settings'
// source), absent when the node has none (--public-url unset).
func TestAppDeployments_ThePublicOrigin(t *testing.T) {
	now := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	cat := catmem.New()
	env := usecase.EnvViews{Apps: func(context.Context) ([]usecase.AppSummary, error) { return []usecase.AppSummary{{App: "care"}}, nil },
		Catalog: cat, Clock: fixedClock{now}, PublicURL: "https://agents.example.com/"}
	v, err := usecase.AppViews{Env: env}.Deployments(context.Background(), "care", usecase.DeploymentsQuery{})
	require.NoError(t, err)
	assert.Equal(t, "https://agents.example.com", v.Origin, "no trailing slash")
	s, err := env.SettingsView(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "https://agents.example.com", s.Source.PublicURL)

	env.PublicURL = ""
	v, err = usecase.AppViews{Env: env}.Deployments(context.Background(), "care", usecase.DeploymentsQuery{})
	require.NoError(t, err)
	assert.Empty(t, v.Origin)
	raw, _ := json.Marshal(v)
	assert.NotContains(t, string(raw), `"origin"`)
}
