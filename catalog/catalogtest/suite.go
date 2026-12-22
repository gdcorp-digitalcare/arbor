// Package catalogtest is the catalog's store contract: one suite every
// catalog.Store implementation runs (catalog/store/memory, sqlite,
// postgres). A behavior difference between them is a bug in the contract.
// RunFaults is the in-memory store's failure modes; Publish is a fixture
// for other packages' tests.
package catalogtest

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// T0 is the suite's clock origin (microsecond precision, as every store
// keeps it); scenarios advance from here explicitly.
var T0 = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)

// Open builds a fresh, empty store for one scenario.
type Open func(t *testing.T) catalog.Store

type scenario struct {
	name string
	run  func(t *testing.T, s catalog.Store)
}

// groups is every scenario, by the interface it tests: subtests are named
// <group>/<scenario>.
var groups = []struct {
	name      string
	scenarios []scenario
}{
	{"Builds", []scenario{
		{"DedupeByDigest", testBuildsDedupe},
		{"Source", testBuildSource},
		{"SourceMap", testBuildSourceMap},
		{"ListOrder", testListBuilds},
	}},
	{"Releases", []scenario{
		{"Versions", testReleaseVersions},
		{"VersionsConcurrent", testReleaseVersionsConcurrent},
		{"Package", testReleasePackage},
	}},
	{"Revisions", []scenario{
		{"Revisions", testRevisions},
	}},
	{"Labels", []scenario{
		{"PutGetMove", testLabels},
		{"Delete", testDeleteLabel},
		{"List", testListLabels},
		{"OverRevisions", testLabelsOverRevisions},
	}},
	{"Publishing", []scenario{
		{"AllOrNothing", testPublishAllOrNothing},
		{"Reuse", testPublishReuse},
		{"Revise", testRevise},
		{"ConcurrentSameBuild", testPublishConcurrentSameBuild},
		{"ConcurrentDifferentBuilds", testPublishConcurrentDifferentBuilds},
		{"Draft", testPublishDraft},
		{"DraftReuse", testPublishDraftReuse},
		{"DraftOverrides", testPublishDraftOverrides},
		{"DraftIngresses", testPublishDraftIngresses},
		{"DraftIngressRefusals", testPublishDraftIngressRefusals},
		{"DraftRefusals", testPublishDraftRefusals},
		{"DraftAllOrNothing", testPublishDraftAllOrNothing},
		{"DraftConcurrent", testPublishDraftConcurrent},
		{"DraftKey", testPublishDraftKey},
		{"DraftKeyUnique", testPublishDraftKeyUnique},
		{"DraftKeyConcurrent", testPublishDraftKeyConcurrent},
	}},
	{"Drafts", []scenario{
		{"PutGetDelete", testDrafts},
		{"StaleBase", testDraftStale},
		{"StagedKeys", testDraftStaged},
	}},
	{"Settings", []scenario{
		{"Documents", testSettingsDocs},
		{"Effective", testEffectiveSettings},
	}},
	{"Prompts", []scenario{
		{"Prompts", testPrompts},
		{"Tags", testPromptTags},
	}},
	{"Config", []scenario{
		{"PriceSheet", testPriceSheet},
		{"Tunables", testTunables},
	}},
	{"Providers", []scenario{
		{"PutGetReplace", testProviders},
		{"List", testListProviders},
		{"Delete", testDeleteProvider},
	}},
	{"ConnectionRecipes", []scenario{
		{"PutGetReplace", testRecipes},
		{"AddKeepsWhatIsThere", testAddRecipe},
		{"List", testListRecipes},
		{"Delete", testDeleteRecipe},
	}},
	{"Spend", []scenario{
		{"RecordOnce", testSpendRecordOnce},
		{"ReadWindow", testSpendReadWindow},
		{"ByTheHourSpent", testSpendByTheHourSpent},
	}},
	{"Ingresses", []scenario{
		{"PutGetReplace", testIngresses},
		{"Refusals", testIngressRefusals},
		{"List", testListIngresses},
		{"Delete", testDeleteIngress},
		{"Log", testIngressLog},
		{"LatestWithTheFirstRevision", testLatestWithTheFirstRevision},
	}},
	{"Store", []scenario{
		{"DoneContextRefused", testDoneContext},
		{"PublishFixture", testPublish},
		{"InstantsReadBackToTheMicrosecond", testInstantsReadBackToTheMicrosecond},
		{"BoundsAreCutLikeStoredTimes", testBoundsAreCutLikeStoredTimes},
	}},
}

// Run runs the contract against fresh stores from open.
func Run(t *testing.T, open Open) {
	t.Helper()
	for _, g := range groups {
		t.Run(g.name, func(t *testing.T) {
			for _, sc := range g.scenarios {
				t.Run(sc.name, func(t *testing.T) { sc.run(t, open(t)) })
			}
		})
	}
}

// Publish stores a build of manifest and artifact for app (digest
// domain.BundleHash of the two), releases it as "N.0.0" (N one past the
// app's count of releases: a fixture's choice, the store picks none),
// publishes the next revision over that release with the app's current
// settings (none: the zero settings with App set, SettingsVersion 0), and
// puts the label "latest" on it (UpdatedAt T0); the app's first revision
// brings the latest ingress (catalog.Ingresses). Every step must succeed.
func Publish(t testing.TB, s catalog.Store, app string, manifest json.RawMessage, artifact []byte) catalog.Revision {
	t.Helper()
	ctx := context.Background()
	digest := domain.BundleHash(manifest, artifact)
	_, _, err := s.PutBuild(ctx, catalog.Build{App: app, Digest: digest, Manifest: manifest, Artifact: artifact, CreatedAt: T0})
	require.NoError(t, err)
	rels, err := s.ListReleases(ctx, app)
	require.NoError(t, err)
	rel, err := s.CreateRelease(ctx, catalog.Release{App: app, Version: fmt.Sprintf("%d.0.0", len(rels)+1), Digest: digest, CreatedAt: T0})
	require.NoError(t, err)
	settings, err := s.GetAppSettings(ctx, app)
	if domain.HasCode(err, "not_found.app_settings") {
		settings, err = domain.AppSettings{App: app}, nil
	}
	require.NoError(t, err)
	rev, err := s.CreateRevision(ctx, catalog.Revision{App: app, ReleaseVersion: rel.Version, SettingsVersion: settings.Version,
		Settings: settings, CreatedAt: T0})
	require.NoError(t, err)
	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: app, Label: "latest", Revision: rev.Number, UpdatedAt: T0}))
	return rev
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

// testInstantsReadBackToTheMicrosecond: an instant with a sub-microsecond
// part is read back to the microsecond, the finest time Postgres keeps, by
// every store. The part is below half a microsecond, so cutting and
// rounding agree.
func testInstantsReadBackToTheMicrosecond(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	fine := T0.Add(1234*time.Microsecond + 400*time.Nanosecond)
	cut := T0.Add(1234 * time.Microsecond)
	m := raw(`{"name":"care"}`)
	digest := domain.BundleHash(m, []byte("a"))
	_, _, err := s.PutBuild(ctx, catalog.Build{App: "care", Digest: digest, Manifest: m, Artifact: []byte("a"), CreatedAt: fine})
	require.NoError(t, err)
	b, err := s.GetBuild(ctx, "care", digest)
	require.NoError(t, err)
	require.Equal(t, cut, b.CreatedAt, "build created_at")
	_, err = s.CreateRelease(ctx, catalog.Release{App: "care", Version: "1.0.0", Digest: digest, CreatedAt: fine.Add(time.Second)})
	require.NoError(t, err)
	r, err := s.GetRelease(ctx, "care", "1.0.0")
	require.NoError(t, err)
	require.Equal(t, cut.Add(time.Second), r.CreatedAt, "release created_at")
	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: "care", Label: "latest", Revision: 1, UpdatedAt: fine.Add(time.Minute)}))
	l, err := s.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	require.Equal(t, cut.Add(time.Minute), l.UpdatedAt, "label updated_at")
}

// A time a read is bounded by is cut the way a stored time is: the spend
// hours since an instant X with a sub-microsecond part (cut down to its hour)
// hold the hour X is in, whose first commit was at X.
func testBoundsAreCutLikeStoredTimes(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	x := T0.Add(400 * time.Nanosecond)
	hour := x.Truncate(time.Hour)
	ok, err := s.RecordSpend(ctx, catalog.SpendRecord{Session: "s1", App: "care", Revision: 1, Opened: x,
		Spent: []catalog.SpendHour{{Hour: hour, At: x, ModelMicros: 5}}})
	require.NoError(t, err)
	require.True(t, ok)
	rows, err := s.ReadSpendHours(ctx, "care", x)
	require.NoError(t, err)
	require.Len(t, rows, 1, "the hour holding X is since X")
	require.Equal(t, x.Truncate(time.Microsecond), rows[0].At, "at, cut")
	rows, err = s.ReadSpendHours(ctx, "care", hour.Add(time.Hour+400*time.Nanosecond))
	require.NoError(t, err)
	require.Empty(t, rows, "and not since the hour after")
}
