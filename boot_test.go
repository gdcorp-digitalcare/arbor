package arbor_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/loaapp/arbor/catalog/catalogtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/usecase"
)

// seedBundle puts a manifest-only bundle (the plain program: no hooks, every
// turn is the loop) straight into the store as latest. Arbor takes no such
// bundle from outside any more (sources only, model.md §6); these tests
// exercise the runtime and the edge, not the build, so they seed the store.
func seedBundle(t *testing.T, a *arbor.App, manifest string) {
	t.Helper()
	ctx := context.Background()
	m, err := domain.ParseManifest(json.RawMessage(manifest))
	require.NoError(t, err)
	_ = ctx
	catalogtest.Publish(t, a.Stores.Catalog, m.App, json.RawMessage(manifest), nil)
}

// stored is release version of app and the build it tags, as a test reads a
// published version back from the catalog.
type stored struct {
	catalog.Build
	Hash string
}

func storedVersion(ctx context.Context, a *arbor.App, app string, version string) (stored, error) {
	r, err := a.Stores.Catalog.GetRelease(ctx, app, version)
	if err != nil {
		return stored{}, err
	}
	b, err := a.Stores.Catalog.GetBuild(ctx, app, r.Digest)
	if err != nil {
		return stored{}, err
	}
	return stored{Build: b, Hash: b.Digest}, nil
}

// revise publishes the release latest runs with the app's current settings
// as a revision and moves latest to it: a session runs a revision's
// settings, never the live record (model.md §6 "Builds, releases,
// revisions"), so a test that puts settings after seeding revises before
// opening sessions, as the boot path does after --settings.
func revise(t *testing.T, a *arbor.App, app string) {
	t.Helper()
	svc := domain.WithIdentity(context.Background(), domain.ServiceIdentity("ci"))
	_, err := a.PublishRevision.Do(svc, usecase.PublishRevisionCmd{App: app})
	require.NoError(t, err)
}

// The boot path (--app): the node builds the app directory from its sources
// and publishes it as latest, storing the artifact, the sources it built
// and the source map; a restart over unchanged sources reuses the version.
func TestBootBuildsAppsFromSources(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	careDir := filepath.Join("examples", "care-ts")
	cfg := arbor.Config{SDK: buildtest.SDK(t), Store: "sqlite", Ephemeral: "memory", DataDir: dataDir, Secret: "test-secret", NodeID: "boot-test", Behavior: "echo",
		Apps: []string{careDir}}

	a := arbortest.BootApp(t, cfg)
	require.NoError(t, a.BuildApps(ctx, a.Cfg.Apps))
	p, err := a.Stores.Catalog.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, 1, p.Revision)
	b, err := storedVersion(ctx, a, "care", "0.1.0-dev.1")
	require.NoError(t, err)
	assert.Equal(t, domain.BundleHash(b.Manifest, b.Artifact), b.Hash, "the node's hash over what it built")
	assert.NotEmpty(t, b.Artifact)
	assert.NotEmpty(t, b.SourceMap, "the source map is stored with the version")
	require.NotNil(t, b.Source)
	appTS, err := os.ReadFile(filepath.Join(careDir, "app.ts"))
	require.NoError(t, err)
	assert.Equal(t, "app.ts", b.Source.Entry)
	assert.Equal(t, map[string]string{"app.ts": string(appTS)}, b.Source.Files, "the very files it built from")
	require.NoError(t, a.Stores.Close(ctx))

	// Restart over the same data dir: unchanged sources, the same version.
	a = arbortest.BootApp(t, cfg)
	require.NoError(t, a.BuildApps(ctx, a.Cfg.Apps))
	p, err = a.Stores.Catalog.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, 1, p.Revision)
	_, err = storedVersion(ctx, a, "care", "0.1.0-dev.2")
	assert.True(t, domain.HasCode(err, "not_found"), "nothing minted for unchanged sources")

	require.NoError(t, a.Stores.Close(ctx))
}

// An app that does not build refuses the start: Run fails before it
// listens, and nothing is published for it.
func TestBootRefusesToStartWhenAnAppDoesNotBuild(t *testing.T) {
	bad := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bad, "app.ts"), []byte("import { nope } from './missing';\nexport default nope;\n"), 0o644))
	a := arbortest.BootApp(t, arbor.Config{SDK: buildtest.SDK(t), InMemory: true, Secret: "test-secret", NodeID: "boot-bad", Behavior: "echo", Listen: "127.0.0.1:0",
		Apps: []string{bad}})
	err := a.Run(context.Background())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	require.NotEmpty(t, domain.As(err).Details)
	assert.Contains(t, domain.As(err).Details[0].Message, "app.ts:1:", "the located diagnostics travel with the error")
	assert.Contains(t, domain.As(err).Details[0].Message, "./missing")

	missing := arbortest.BootApp(t, arbor.Config{SDK: buildtest.SDK(t), InMemory: true, Secret: "test-secret", NodeID: "boot-none", Behavior: "echo", Apps: []string{t.TempDir()}})
	err = missing.BuildApps(context.Background(), missing.Cfg.Apps)
	assert.True(t, domain.HasCode(err, "req.invalid"), "a directory without app.ts: %v", err)
}

// An app given as a file tree (a go:embed of a bundle, as the quality app's is) boots the
// way an --app directory does: Boot builds it from its sources, publishes
// it as latest, and puts the settings file inside the tree, so the binary
// that ships it writes nothing to disk first.
func TestBootBuildsAnEmbeddedAppAndItsSettings(t *testing.T) {
	ctx := context.Background()
	appTS, err := os.ReadFile(filepath.Join("examples", "care-ts", "app.ts"))
	require.NoError(t, err)
	settings, err := os.ReadFile(filepath.Join("examples", "care.settings.yaml"))
	require.NoError(t, err)
	tree := fstest.MapFS{"app.ts": {Data: appTS}, "settings.yaml": {Data: settings}}
	a, err := arbor.New(ctx, arbor.Config{SDK: buildtest.SDK(t), InMemory: true, Secret: "test-secret", NodeID: "boot-fs", Behavior: "echo"},
		arbor.WithAppSource(arbor.AppSource{Name: "care (embedded)", FS: tree, Settings: "settings.yaml"}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Stores.Close(ctx) })
	require.Len(t, a.Cfg.AppSources, 1, "an option's app sources join the config's")

	require.NoError(t, a.Boot(ctx))
	p, err := a.Stores.Catalog.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	b, err := storedVersion(ctx, a, "care", "0.1.0-dev.1")
	require.NoError(t, err)
	require.NotNil(t, b.Source)
	assert.Equal(t, map[string]string{"app.ts": string(appTS)}, b.Source.Files, "the very files it built from")
	s, err := a.GetAppSettings.Do(domain.WithIdentity(ctx, domain.ServiceIdentity("ci")), "care")
	require.NoError(t, err)
	assert.Equal(t, 1, s.Version, "the tree's settings file was put")
	assert.Greater(t, p.Revision, 1, "and published as a revision of latest's release")

	// A tree without its entry refuses the start, named by the source.
	bad, err := arbor.New(ctx, arbor.Config{SDK: buildtest.SDK(t), InMemory: true, Secret: "test-secret", NodeID: "boot-fs-bad", Behavior: "echo",
		AppSources: []arbor.AppSource{{Name: "empty", FS: fstest.MapFS{}}}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = bad.Stores.Close(ctx) })
	err = bad.Boot(ctx)
	require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, domain.As(err).Details[0].Message, "empty: ")
}
