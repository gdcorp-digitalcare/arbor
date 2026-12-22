package cli

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/build/buildtest"
)

// `arbor run --data-dir d --settings f` over unchanged sources and settings
// mints its revision once: the second run puts no settings document and
// publishes no revision (the defect pass, D5: "a boot with --settings mints
// a revision each time").
func TestRunWithUnchangedSettingsOverADataDirMintsOnce(t *testing.T) {
	dir := t.TempDir()
	cfg := arbor.Config{SDK: buildtest.SDK(t), Behavior: "echo", Secret: "test", NodeID: "run-test", LeaseTTL: 5 * time.Second, DataDir: dir}
	read := func() (revisions, version int) {
		a, err := arbor.Build(context.Background(), arbor.Config{Store: "sqlite", Ephemeral: "memory", DataDir: dir, Secret: "test", NodeID: "read", Behavior: "echo"})
		require.NoError(t, err)
		defer func() { _ = a.Stores.Close(context.Background()) }()
		revs, err := a.Stores.Catalog.ListRevisions(context.Background(), "care")
		require.NoError(t, err)
		s, err := a.Stores.Catalog.GetAppSettingsDoc(context.Background(), "care", catalog.SettingsEnvironment)
		require.NoError(t, err)
		return len(revs), s.Version
	}
	run := func() {
		r := &runner{cfg: &cliConfig{Config: cfg}, out: &bytes.Buffer{}, errOut: &bytes.Buffer{}, quiet: true}
		res, err := r.run(context.Background(), runSpec{
			path: "../examples/care-ts", settings: "../examples/care.settings.yaml", task: "hi",
			identity: domain.Anonymous(), until: "reply", timeout: 20 * time.Second,
		})
		require.NoError(t, err)
		require.Equal(t, 0, res.exit)
	}
	run()
	revisions, version := read()
	run()
	r2, v2 := read()
	assert.Equal(t, revisions, r2, "no revision minted over unchanged settings")
	assert.Equal(t, version, v2, "the settings document is not put again")
}
