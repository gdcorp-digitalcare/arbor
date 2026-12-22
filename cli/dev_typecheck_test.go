package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/build"
)

// The line says whether builds will be type-checked: on with the tsc's
// version, on before the version came (said plainly), or off with the
// remedy that fits the install.
func TestTheTypecheckLineSaysWhetherBuildsAreChecked(t *testing.T) {
	const path = "/bin/tsc"
	for _, tc := range []struct {
		name    string
		tc      *domain.NodeTypecheck
		install build.Install
		want    string
	}{
		{"on", &domain.NodeTypecheck{Available: true, TSC: &domain.NodeTSC{Path: path, Version: "Version 7.0.2"}}, build.InstallOther,
			"type check: on (tsc 7.0.2)"},
		{"on, version not read yet", &domain.NodeTypecheck{Available: true, TSC: &domain.NodeTSC{Path: path}}, build.InstallOther,
			"type check: on (tsc found at /bin/tsc; its version is not read yet)"},
		{"on, another major", &domain.NodeTypecheck{Available: true, TSC: &domain.NodeTSC{Path: path, Version: "Version 5.9.3"}}, build.InstallOther,
			"type check: on (tsc 5.9.3; the SDK is checked against TypeScript " + build.SDKTypeScript + ", so type errors may differ)"},
		{"off, homebrew", &domain.NodeTypecheck{Looked: []string{"/x"}}, build.InstallHomebrew,
			"type check: off: no tsc found; run brew install typescript"},
		{"off, checkout", &domain.NodeTypecheck{}, build.InstallCheckout,
			"type check: off: no tsc found; run pnpm -C sdk install"},
		{"off, other", &domain.NodeTypecheck{}, build.InstallOther,
			"type check: off: no tsc found; run npm install -g typescript"},
		{"off, the tsc did not run", &domain.NodeTypecheck{TSC: &domain.NodeTSC{Path: path}, Reason: "exit status 1"}, build.InstallOther,
			"type check: off: the tsc at /bin/tsc did not run: exit status 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, typecheckLine(tc.tc, tc.install))
		})
	}
	assert.Empty(t, typecheckLine(nil, build.InstallOther), "nothing reflected, nothing said")
}

// runWithOptions is runArbor over a tree whose nodes take opts.
func runWithOptions(t *testing.T, opts []arbor.Option, args ...string) (string, string, error) {
	t.Helper()
	root := NewRoot(opts...)
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	return out.String(), errb.String(), err
}

// arbor dev watch says it at its start, from the node it started: with no
// tsc, off and the remedy of the install it was told.
func TestDevWatchSaysItsBuildsAreNotTypeChecked(t *testing.T) {
	newProject(t, "hello")
	t.Setenv(devPortEnv, "")
	bins := t.TempDir() // no tsc in it
	opts := []arbor.Option{arbor.WithTSCDirs(func() []string { return []string{bins} }), arbor.WithInstall(build.InstallHomebrew)}
	_, errOut, err := runWithOptions(t, opts, "dev", "watch", "--once", "--port", strconv.Itoa(freePort(t)), "--sdk", sdkWithoutTSC(t))
	require.NoError(t, err, errOut)
	assert.Equal(t, 1, strings.Count(errOut, "type check: off: no tsc found; run brew install typescript\n"), errOut)
	assert.Contains(t, errOut, "typecheck/skipped", "the build's own diagnostic still says it")
	assert.Contains(t, errOut, "run brew install typescript", "and it fits the same install")
}

// With a tsc the line says on; its version arrives in the background, so
// the line names the tsc either way and is not waited for.
func TestDevWatchSaysItsBuildsAreTypeChecked(t *testing.T) {
	newProject(t, "hello")
	t.Setenv(devPortEnv, "")
	bins := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bins, "tsc"), []byte("#!/bin/sh\necho 'Version 7.0.2'\n"), 0o755))
	opts := []arbor.Option{arbor.WithTSCDirs(func() []string { return []string{bins} }), arbor.WithInstall(build.InstallOther)}
	_, errOut, err := runWithOptions(t, opts, "dev", "watch", "--once", "--port", strconv.Itoa(freePort(t)))
	require.NoError(t, err, errOut)
	assert.Equal(t, 1, strings.Count(errOut, "type check: on ("), errOut)
	assert.NotContains(t, errOut, "type check: off")
}
