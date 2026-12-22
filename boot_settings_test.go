package arbor_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/build/buildtest"
)

// A boot with --settings over one data directory mints a revision the first
// time and nothing on the next boot over the same sources and settings
// (the defect pass, D5: "a boot with --settings mints a revision each
// time"); the settings document keeps its version.
func TestABootWithUnchangedSettingsMintsNoRevision(t *testing.T) {
	ctx := context.Background()
	cfg := arbor.Config{SDK: buildtest.SDK(t), Store: "sqlite", Ephemeral: "memory", DataDir: t.TempDir(), Secret: "test-secret", NodeID: "boot-settings", Behavior: "echo",
		Apps: []string{filepath.Join("examples", "care-ts")}, Settings: []string{filepath.Join("examples", "care.settings.yaml")}}
	svc := domain.WithIdentity(ctx, domain.ServiceIdentity("ci"))
	boot := func() (latest int, revisions int, version int) {
		a := arbortest.BootApp(t, cfg)
		require.NoError(t, a.Boot(ctx))
		l, err := a.Stores.Catalog.GetLabel(ctx, "care", catalog.LabelLatest)
		require.NoError(t, err)
		revs, err := a.Stores.Catalog.ListRevisions(ctx, "care")
		require.NoError(t, err)
		s, err := a.GetAppSettings.Do(svc, "care")
		require.NoError(t, err)
		require.NoError(t, a.Stores.Close(ctx))
		return l.Revision, len(revs), s.Version
	}
	latest, revisions, version := boot()
	assert.Equal(t, 2, revisions, "the build's revision, then the settings'")
	for i := range 2 {
		l, r, v := boot()
		assert.Equal(t, latest, l, "boot %d: latest stays", i+2)
		assert.Equal(t, revisions, r, "boot %d: no revision minted", i+2)
		assert.Equal(t, version, v, "boot %d: the settings document is not put again", i+2)
	}
}
