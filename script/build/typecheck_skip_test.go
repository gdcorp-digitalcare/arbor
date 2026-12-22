package build

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTSC writes an executable tsc into dir that prints a version.
func fakeTSC(t *testing.T, dir string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	p := filepath.Join(dir, "tsc")
	require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\necho 'Version 9.9.9'\n"), 0o755))
	return p
}

// sdkWithoutTSC is the SDK's copy with no node_modules beside it: a build
// against it finds no tsc through the SDK.
func sdkWithoutTSC(t *testing.T) string {
	t.Helper()
	sdk := sdkPath(t)
	require.NoError(t, os.RemoveAll(filepath.Join(sdk, "node_modules")))
	return sdk
}

func skippedOf(ds []Diagnostic) []Diagnostic {
	var out []Diagnostic
	for _, d := range ds {
		if d.Code == CodeTypecheckSkipped {
			out = append(out, d)
		}
	}
	return out
}

func withoutSkipped(ds []Diagnostic) []Diagnostic {
	var out []Diagnostic
	for _, d := range ds {
		if d.Code != CodeTypecheckSkipped {
			out = append(out, d)
		}
	}
	return out
}

// With no tsc anywhere the finder looks, the type check is not made, and the
// build's result says so: one warning diagnostic of its own code, naming
// where the finder looked and what to do. A warning: the build is ok.
func TestBuildSaysTheTypecheckWasNotMade(t *testing.T) {
	const app = "import { agent, bundle } from '@arbor/sdk';\nconst front = agent('front', { instructions: 'hi' });\nexport default bundle({ app: 'demo', roots: [front], session: { exposed: [front] } });\n"
	dir := t.TempDir()
	write(t, dir, "app.ts", app)
	sdk := sdkWithoutTSC(t)
	bins := t.TempDir() // no tsc in it
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdk, Typecheck: true, BinDirs: func() []string { return []string{bins} }})
	require.NoError(t, err, "a skipped check fails no build: %+v", res.Diagnostics)
	assert.Empty(t, errorsOf(res.Diagnostics))
	assert.NotEmpty(t, res.Hash)
	skipped := skippedOf(res.Diagnostics)
	require.Len(t, skipped, 1, "%+v", res.Diagnostics)
	d := skipped[0]
	assert.Equal(t, SeverityWarning, d.Severity)
	assert.Equal(t, "app.ts", d.File)
	assert.True(t, strings.HasPrefix(d.Message, CodeTypecheckSkipped+": the type check was not made: no tsc was found"), d.Message)
	assert.Contains(t, d.Message, "beside the node's SDK", "it names the places in words")
	assert.Contains(t, d.Message, "on the node's PATH")
	assert.NotContains(t, d.Message, bins, "never a directory of the process")
	assert.NotContains(t, d.Message, sdk, "nor the SDK's path")
	assert.Contains(t, d.Message, "run npm install -g typescript", "and what to do, for an install that is none of the others")
	for _, w := range res.Warnings {
		assert.NotContains(t, w, "typecheck", "said once, as a diagnostic, not again among the warnings")
	}

	// --no-typecheck asked for none: nothing to say
	res, err = Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdk, BinDirs: func() []string { return []string{bins} }})
	require.NoError(t, err)
	assert.Empty(t, skippedOf(res.Diagnostics))
}

// A tsc found, but no tsconfig.json and no SDK path to generate one over:
// the check is not made, and the result says why.
func TestBuildSaysTheTypecheckWasNotMadeWithoutATsconfig(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app.ts", "export default { manifest: () => ({ app: 'x' }) };\n")
	bins := t.TempDir()
	fakeTSC(t, bins)
	res, _ := Build(context.Background(), newLoader(t), Options{Dir: dir, Typecheck: true, BinDirs: func() []string { return []string{bins} }})
	skipped := skippedOf(res.Diagnostics)
	require.Len(t, skipped, 1, "%+v", res.Diagnostics)
	assert.Equal(t, SeverityWarning, skipped[0].Severity)
	assert.Contains(t, skipped[0].Message, "no tsconfig.json")
}

// PATH's directories first, then Homebrew's (/opt/homebrew/bin,
// /usr/local/bin), which a process launchd starts lacks on its PATH.
func TestTheFinderLooksInHomebrewAfterThePath(t *testing.T) {
	path, brew := t.TempDir(), t.TempDir()
	bins := BinDirs(path, []string{brew})
	assert.Equal(t, []string{path, brew}, bins)
	assert.Equal(t, TSCLookup{}.Path, FindTSC("", "", bins).Path, "no tsc in either")
	want := fakeTSC(t, brew)
	got := FindTSC("", "", bins)
	assert.Equal(t, want, got.Path, "found in the Homebrew directory when PATH lacks it")
	assert.Equal(t, []string{path, brew}, got.Looked)
	first := fakeTSC(t, path)
	assert.Equal(t, first, FindTSC("", "", bins).Path, "PATH wins")

	assert.Equal(t, []string{"/opt/homebrew/bin", "/usr/local/bin"}, HomebrewBinDirs())
	assert.Equal(t, []string{"/usr/bin", "/bin", "/opt/homebrew/bin", "/usr/local/bin"}, BinDirs("/usr/bin:/bin", HomebrewBinDirs()), "launchd's minimal PATH")
	assert.Equal(t, []string{"/usr/local/bin", "/usr/bin", "/opt/homebrew/bin"}, BinDirs("/usr/local/bin:/usr/bin", HomebrewBinDirs()), "never twice")
	t.Setenv("PATH", "/usr/bin:/bin")
	assert.Equal(t, []string{"/usr/bin", "/bin", "/opt/homebrew/bin", "/usr/local/bin"}, DefaultBinDirs())
}

// The node's own search (no app directory): beside the SDK and up, then the
// directories; the version is tsc's own answer.
func TestTheNodesOwnTSC(t *testing.T) {
	sdk := sdkWithoutTSC(t)
	bins := t.TempDir()
	got := FindTSC("", sdk, []string{bins})
	assert.Empty(t, got.Path)
	assert.Contains(t, got.Looked, filepath.Join(sdk, "node_modules", ".bin"))
	assert.Equal(t, bins, got.Looked[len(got.Looked)-1])
	p := fakeTSC(t, bins)
	got = FindTSC("", sdk, []string{bins})
	require.Equal(t, p, got.Path)
	v, err := TSCVersion(context.Background(), got.Path)
	require.NoError(t, err)
	assert.Equal(t, "Version 9.9.9", v)
}
