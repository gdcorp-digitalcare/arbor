package cli

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/usecase"
)

// releaseOnLocalNode releases the project's sources on its local node the
// way the console's Release button does: release true, no scope, no
// version (package.json's), as the operator. The node is booted on the
// local node's data directory and closed again.
func releaseOnLocalNode(t *testing.T, p string) usecase.BuildResult {
	t.Helper()
	dataDir, err := localDataDir(p)
	require.NoError(t, err)
	cfg := &cliConfig{Config: arbor.Config{SDK: buildtest.SDK(t), Store: "sqlite", DataDir: dataDir, Ephemeral: "memory", Auth: "local,jwt",
		NodeID: "dev-" + p, Behavior: "echo"}, noQualityApp: true}
	a, err := cfg.newNode(context.Background(), cfg.Config)
	require.NoError(t, err)
	defer func() {
		_ = a.Stores.Close(context.Background())
		_ = a.Telemetry.Shutdown(context.Background())
	}()
	dir, err := filepath.Abs(".")
	require.NoError(t, err)
	src, err := usecase.CollectBundleSources(dir, "")
	require.NoError(t, err)
	ctx := domain.WithIdentity(context.Background(), domain.ServiceIdentity("console"))
	res, err := a.Build.Do(ctx, usecase.BuildCmd{Entry: src.Entry, Files: src.Files, Release: true})
	require.NoError(t, err)
	require.True(t, res.OK, "%v", res.Diagnostics)
	return res
}

// Field report 2026-10-28, finding 3: a plain release of package.json's
// version on the local node (the console's Release) and dev watch after
// it. dev watch warns that its dev builds sort below the release, and a
// dev build that changed nothing says so rather than printing an old
// revision as new.
func TestDevWatchWarnsWhenTheVersionIsReleasedAndSaysWhenNothingChanged(t *testing.T) {
	dir, _ := newProject(t, "hello")
	port := strconv.Itoa(freePort(t))
	t.Setenv(devPortEnv, "")
	mustArbor(t, "npm", "setup")

	out, errOut, err := runArbor(t, "", "dev", "watch", "--once", "--port", port)
	require.NoError(t, err, errOut)
	assert.Contains(t, out, "hello@0.1.0-dev.1")
	assert.Contains(t, out, "- revision 1 - OK")
	assert.NotContains(t, errOut, "is released on this node")

	// the same sources again: the dev build is reused, and says so
	out, errOut, err = runArbor(t, "", "dev", "watch", "--once", "--port", port)
	require.NoError(t, err, errOut)
	assert.Contains(t, out, "hello@0.1.0-dev.1")
	assert.Contains(t, out, "unchanged: r1", "a reused build is not printed as new")

	// a stray plain release of package.json's version
	rel := releaseOnLocalNode(t, "hello")
	require.Equal(t, "0.1.0", rel.Release.Version)

	// changed sources after it: a new dev build and a new revision, and the warning
	app := readFile(t, filepath.Join(dir, "app.ts"))
	writeFile(t, filepath.Join(dir, "app.ts"), strings.Replace(app, "hello: ", "hi there: ", 1))
	out, errOut, err = runArbor(t, "", "dev", "watch", "--once", "--port", port)
	require.NoError(t, err, errOut)
	assert.Contains(t, out, "hello@0.1.0-dev.2", "the sources changed: a new dev build")
	assert.Contains(t, out, "- revision 2 - OK", "and a new revision")
	assert.NotContains(t, out, "unchanged")
	assert.Contains(t, errOut, "warning: 0.1.0 is released on this node; dev builds 0.1.0-dev.N sort below it and `arbor deploy` will refuse it: bump package.json")
}
