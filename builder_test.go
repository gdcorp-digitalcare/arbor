package arbor

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	catmem "github.com/loaapp/arbor/catalog/store/memory"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	memmod "github.com/loaapp/arbor/module/memory"
	memstore "github.com/loaapp/arbor/module/memory/store/memory"
	sbuild "github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tooltest"
	"github.com/loaapp/arbor/usecase"
)

// The real pipeline behind POST /v1/admin/build: the example app's source,
// sent as an editor would (one file, no tsconfig), builds and publishes
// through the use case with the SDK found beside the working directory
// (copied outside the module for the build).
func TestScriptBuilderEndToEnd(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("examples", "care-ts", "app.ts"))
	require.NoError(t, err)
	clock := memory.NewClock(time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC))
	builder, err := newScriptBuilder(Config{}, clock, memory.NewIDGen("id"))
	require.NoError(t, err)
	require.NotEmpty(t, builder.sdk, "the repo's sdk/src/index.ts is found from the module root")
	// and builds against its copy outside the module (the same files): a
	// build against the checkout's own lists sdk/ and the repository root,
	// inputs of this package's cached result (CLAUDE.md "Test inputs")
	builder.sdk = buildtest.SDK(t)

	coord := catmem.New() // the catalog
	// care-ts declares the memory module, which every node has
	mods, err := module.NewRegistry(memmod.New(memstore.New(), clock))
	require.NoError(t, err)
	build := usecase.Build{Builder: builder, Coord: coord, Clock: clock, TempDir: t.TempDir(), Modules: mods}
	ctx := domain.WithIdentity(context.Background(), domain.Identity{Subject: "emp", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}})
	res, err := build.Do(ctx, usecase.BuildCmd{App: "care", Entry: "app.ts", Files: map[string]string{"app.ts": string(src)}, Publish: true, Version: "1.0.0"})
	require.NoError(t, err)
	require.True(t, res.OK, "diagnostics: %+v", res.Diagnostics)
	assert.Contains(t, string(res.Manifest), `"app": "care"`)
	assert.NotZero(t, res.BundleBytes)
	require.NotNil(t, res.Published)
	assert.Equal(t, usecase.PublishedBundle{App: "care", Version: "1.0.0", Revision: 1, Label: "latest"}, *res.Published)
	rel, err := coord.GetRelease(context.Background(), "care", "1.0.0")
	require.NoError(t, err)
	stored, err := coord.GetBuild(context.Background(), "care", rel.Digest)
	require.NoError(t, err)
	assert.Equal(t, res.Hash, stored.Digest)
	assert.NotEmpty(t, stored.SourceMap, "the build's source map is stored with the version")

	// A type error comes back as a located diagnostic, not a 500, where
	// the build finds a tsc (TestScriptBuilderSaysTheTypecheckWasNotMade
	// is the build that finds none).
	found := false
	for _, d := range res.Diagnostics {
		found = found || d.Code == sbuild.CodeTypecheckSkipped
	}
	tooltest.Need(t, tooltest.TSC, func() tooltest.Probe {
		if found {
			return tooltest.Probe{Answer: "the build found no tsc (pnpm -C sdk install gives the checkout one)"}
		}
		return tooltest.Probe{Present: true}
	})
	res, err = build.Do(ctx, usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "import { agent } from '@arbor/sdk';\nexport default agent(42);\n"}})
	require.NoError(t, err)
	assert.False(t, res.OK)
	require.NotEmpty(t, res.Diagnostics)
	assert.Equal(t, "app.ts", res.Diagnostics[0].File)
	assert.Equal(t, 2, res.Diagnostics[0].Line)
	assert.Equal(t, "error", res.Diagnostics[0].Severity)
}

// A build that finds no tsc (the SDK's copy without node_modules, bin
// directories without one) is ok, and the skipped check's warning
// survives into the builder's output and the use case's result.
func TestScriptBuilderSaysTheTypecheckWasNotMade(t *testing.T) {
	clock := memory.NewClock(time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC))
	builder, err := newScriptBuilder(Config{}, clock, memory.NewIDGen("id"))
	require.NoError(t, err)
	builder.sdk = buildtest.SDK(t)
	require.NoError(t, os.RemoveAll(filepath.Join(builder.sdk, "node_modules")))
	bins := t.TempDir()
	builder.bins = func() []string { return []string{bins} }
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte("import { agent, bundle } from '@arbor/sdk';\nconst front = agent('front', { instructions: 'hi' });\nexport default bundle({ app: 'demo', roots: [front], session: { exposed: [front] } });\n"), 0o644))
	out, err := builder.Build(context.Background(), dir, "app.ts")
	require.NoError(t, err)
	require.Len(t, out.Diagnostics, 1, "%+v", out.Diagnostics)
	d := out.Diagnostics[0]
	assert.Equal(t, sbuild.CodeTypecheckSkipped, d.Code)
	assert.Equal(t, "warning", d.Severity)
	assert.Equal(t, "app.ts", d.File)
	assert.Contains(t, d.Message, "the type check was not made")
	assert.NotContains(t, d.Message, bins, "no directory of the node in a builder's message")

	src, err := os.ReadFile(filepath.Join(dir, "app.ts"))
	require.NoError(t, err)
	res, err := usecase.Build{Builder: builder, Clock: clock, TempDir: t.TempDir()}.Do(context.Background(), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": string(src)}})
	require.NoError(t, err)
	assert.True(t, res.OK, "a warning is no failure: %+v", res.Diagnostics)
	require.Len(t, res.Diagnostics, 1)
	assert.Equal(t, sbuild.CodeTypecheckSkipped, res.Diagnostics[0].Code)
}
