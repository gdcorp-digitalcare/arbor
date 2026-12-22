package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
)

// sdkWithoutTSC is the SDK's copy with nothing beside it to find a tsc by.
func sdkWithoutTSC(t *testing.T) string {
	t.Helper()
	sdk := buildtest.SDK(t)
	require.NoError(t, os.RemoveAll(filepath.Join(sdk, "node_modules")))
	return sdk
}

// A deploy to a node that finds no tsc ships, and says the type check was
// not made: a warning line on stderr, and in --json's diagnostics.
func TestDeploySaysTheTypecheckWasNotMade(t *testing.T) {
	newProject(t, "hello")
	sdk, bins := sdkWithoutTSC(t), t.TempDir()
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.SDK = sdk }),
		arbortest.WithArborOptions(arbor.WithTSCDirs(func() []string { return []string{bins} })))
	addEnv(t, "test", n)

	out, errOut, err := runArbor(t, "", "deploy", "--env", "test")
	require.NoError(t, err, "a warning fails no deploy: %s", errOut)
	assert.Contains(t, out, "hello@0.1.0")
	assert.Equal(t, 1, strings.Count(errOut, build.CodeTypecheckSkipped+": the type check was not made"), errOut)
	assert.Contains(t, errOut, "app.ts:0:0: warning: "+build.CodeTypecheckSkipped)

	var res struct {
		Version     string               `json:"version"`
		Diagnostics []buildDiagnosticOut `json:"diagnostics"`
	}
	out, errOut, err = runArbor(t, "", "deploy", "--env", "test", "--json")
	require.NoError(t, err, errOut)
	require.NoError(t, json.Unmarshal([]byte(out), &res), out)
	assert.Equal(t, "0.1.0", res.Version)
	require.Len(t, res.Diagnostics, 1, out)
	assert.Equal(t, build.CodeTypecheckSkipped, res.Diagnostics[0].Code)
	assert.Equal(t, "warning", res.Diagnostics[0].Severity)
}

// arbor build says a check it did not make once: one diagnostic line, not
// again among the warnings; --json carries it among the diagnostics.
func TestBuildSaysTheTypecheckWasNotMadeOnce(t *testing.T) {
	dir, _ := newProject(t, "hello")
	sdk := sdkWithoutTSC(t)
	if build.FindTSC(dir, sdk, build.DefaultBinDirs()).Path != "" {
		t.Skip("a tsc on this machine's PATH or Homebrew's directories: the check is made")
	}
	out, errOut := captureBuild(t, "build", "--sdk", sdk)
	assert.Contains(t, out, "built hello")
	assert.Equal(t, 1, strings.Count(errOut, "the type check was not made"), errOut)
	assert.Contains(t, errOut, "app.ts:0:0: warning: "+build.CodeTypecheckSkipped)

	out, _ = captureBuild(t, "build", "--sdk", sdk, "--json")
	var res struct {
		OK          bool              `json:"ok"`
		Warnings    []string          `json:"warnings"`
		Diagnostics []buildDiagnostic `json:"diagnostics"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &res), out)
	assert.True(t, res.OK)
	require.Len(t, res.Diagnostics, 1, out)
	assert.Equal(t, build.CodeTypecheckSkipped, res.Diagnostics[0].Code)
	assert.Equal(t, "warning", res.Diagnostics[0].Severity)
	for _, w := range res.Warnings {
		assert.NotContains(t, w, "type check")
	}
}

// captureBuild runs arbor args, whose build writes to the process's own
// stdout and stderr, and returns what it wrote there.
func captureBuild(t *testing.T, args ...string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	outF, err := os.Create(filepath.Join(dir, "out"))
	require.NoError(t, err)
	errF, err := os.Create(filepath.Join(dir, "err"))
	require.NoError(t, err)
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outF, errF
	_, _, runErr := runArbor(t, "", args...)
	os.Stdout, os.Stderr = stdout, stderr
	require.NoError(t, outF.Close())
	require.NoError(t, errF.Close())
	require.NoError(t, runErr)
	return readFile(t, outF.Name()), readFile(t, errF.Name())
}
