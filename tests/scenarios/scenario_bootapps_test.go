package scenarios_test

import (
	"context"
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/apps"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/usecase"
)

// The boot apps: the apps Arbor itself ships (apps/embed.go, the quality app),
// embedded in the binary and published at boot like any --app.

const storefrontApp = `import { agent, bundle } from '@arbor/sdk';

const front = agent('front', { instructions: 'Sell books.' }).wake('chat');

export default bundle({ app: 'storefront', roots: [front], session: { exposed: [front] } });
`

// Every node boots the quality app (the CLI adds it; a test asks for it): its
// first boot builds and publishes it with the defaults its arbor.yaml
// carries as one revision, latest on it, and a restart over the same store
// mints nothing, since neither its sources nor its defaults changed. Its
// version is quality_judge_test.go's to pin.
func TestBootAppPublishIsIdempotent(t *testing.T) {
	ctx := context.Background()
	cfg := arbor.Config{Store: "sqlite", Ephemeral: "memory", DataDir: t.TempDir(), SDK: buildtest.SDK(t), Secret: "test-secret", NodeID: "boot-apps", Behavior: "echo",
		AppSources: []arbor.AppSource{apps.Quality()}}
	svc := domain.WithIdentity(ctx, domain.ServiceIdentity("ci"))

	var first []int
	var release string
	for boot := 1; boot <= 2; boot++ {
		a := arbortest.BootApp(t, cfg)
		require.NoError(t, a.Boot(ctx), "boot %d", boot)
		revs, err := a.ListRevisions.Do(svc, apps.QualityApp)
		require.NoError(t, err)
		require.NotEmpty(t, revs)
		var numbers []int
		for _, r := range revs {
			numbers = append(numbers, r.Number)
			if release == "" {
				release = r.ReleaseVersion
			}
			assert.Equal(t, release, r.ReleaseVersion, "boot %d: one code release, package.json's version", boot)
		}
		if boot == 1 {
			first = numbers
		} else {
			assert.Equal(t, first, numbers, "a restart mints no revision")
		}
		latest, err := a.Stores.Catalog.GetLabel(ctx, apps.QualityApp, "latest")
		require.NoError(t, err)
		assert.Equal(t, revs[0].Number, latest.Revision, "latest is the newest revision, the one with the settings")
		assert.Equal(t, 1, len(first), "the first boot: one revision, the build's with its defaults")
		s, err := a.GetAppSettings.Do(svc, apps.QualityApp)
		require.NoError(t, err)
		require.NotNil(t, s.Budget)
		assert.Equal(t, int64(500000), s.Budget.SessionMicros, "its settings are put with it: $0.50 a session")
		assert.Equal(t, []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)}, s.Roles["user"], "operators and the platform only")
		require.NoError(t, a.Stores.Close(ctx))
	}
}

// The boot path's settings put is a no-op when the stored settings already
// say the same (a restart), and a put when they do not.
func TestBootSettingsPutOnlyWhenChanged(t *testing.T) {
	n := arbortest.New(t)
	require.Equal(t, "storefront", n.Publish(fstest.MapFS{"app.ts": {Data: []byte(storefrontApp)}}))
	svc := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)
	settings := func(micros int64) domain.AppSettings {
		return domain.AppSettings{App: "storefront", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
			AppWideSettings: domain.AppWideSettings{Budget: &domain.BudgetConfig{SessionMicros: micros}}}
	}
	state := func() (int, int) {
		s, err := n.App.GetAppSettings.Do(svc, "storefront")
		require.NoError(t, err)
		revs, err := n.App.ListRevisions.Do(svc, "storefront")
		require.NoError(t, err)
		return s.Version, len(revs)
	}

	n.PutSettings(settings(100000))
	version, revisions := state()
	n.PutSettings(settings(100000))
	v, r := state()
	assert.Equal(t, version, v, "the same settings again: no new version")
	assert.Equal(t, revisions, r, "and no new revision")

	n.PutSettings(settings(50000))
	v, r = state()
	assert.Equal(t, version+1, v, "changed settings are put")
	assert.Equal(t, revisions+1, r, "and published as a revision")
}

// A boot app's shipped settings are its defaults: an operator's change (a
// model mapped to the evals role) is an override, which survives a restart;
// the restart publishes a revision only if one is owed.
func TestBootAppOverridesSurviveARestart(t *testing.T) {
	ctx := context.Background()
	cfg := arbor.Config{Store: "sqlite", Ephemeral: "memory", DataDir: t.TempDir(), SDK: buildtest.SDK(t), Secret: "test-secret", NodeID: "boot-apps-seed", Behavior: "echo",
		AppSources: []arbor.AppSource{apps.Quality()}}
	svc := domain.WithIdentity(ctx, domain.ServiceIdentity("ci"))

	a := arbortest.BootApp(t, cfg)
	require.NoError(t, a.Boot(ctx))
	_, err := a.PutAppSettings.Do(svc, usecase.PutAppSettingsCmd{App: apps.QualityApp, Kind: catalog.SettingsOverrides,
		Doc: json.RawMessage(`{"model":{"quality":{"model":"a-better-one","api":"chat","base_url":"http://127.0.0.1:1/v1"}}}`)})
	require.NoError(t, err, "the operator maps the evals role")
	revsBefore, err := a.ListRevisions.Do(svc, apps.QualityApp)
	require.NoError(t, err)
	require.NoError(t, a.Stores.Close(ctx))

	a = arbortest.BootApp(t, cfg)
	require.NoError(t, a.Boot(ctx), "a restart")
	s, err := a.GetAppSettings.Do(svc, apps.QualityApp)
	require.NoError(t, err)
	require.Contains(t, s.Models, "quality", "the operator's mapping survives the restart")
	require.NotNil(t, s.Budget)
	assert.Equal(t, int64(500000), s.Budget.SessionMicros, "over the defaults")
	assert.Equal(t, "a-better-one", s.Models["quality"].Model)
	revsAfter, err := a.ListRevisions.Do(svc, apps.QualityApp)
	require.NoError(t, err)
	assert.Len(t, revsAfter, len(revsBefore)+1, "the restart publishes the revision the operator's put was owed, once")
	require.NoError(t, a.Stores.Close(ctx))
}
