package usecase_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// fakeBuilder records the directory and entry it was given and answers from
// a script; it reads the files back so the test can see what was written.
type fakeBuilder struct {
	dir, entry string
	seen       map[string]string
	out        usecase.BuilderOutput
	err        error
	calls      int
}

func (b *fakeBuilder) Build(_ context.Context, dir, entry string) (usecase.BuilderOutput, error) {
	b.calls++
	b.dir, b.entry = dir, entry
	b.seen = map[string]string{}
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, _ := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		b.seen[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	return b.out, b.err
}

func buildEnv(t *testing.T, b *fakeBuilder) (*env, usecase.Build) {
	t.Helper()
	e := newEnv(t)
	return e, usecase.Build{Builder: b, Coord: e.cat, Clock: e.clock, TempDir: t.TempDir()}
}

func okOutput() usecase.BuilderOutput {
	manifest := json.RawMessage(manifestJSON)
	bundle := []byte("var __arbor_app = {};")
	return usecase.BuilderOutput{Manifest: manifest, Bundle: bundle, SourceMap: []byte(`{"version":3,"sources":["app.ts"],"names":[],"mappings":"AAAA"}`),
		Diagnostics: []usecase.BuildDiagnostic{{File: "app.ts", Line: 3, Col: 1, Message: "unused import", Severity: "warning"}}}
}

func TestBuild_WritesFilesRunsBuilderAndCleansUp(t *testing.T) {
	b := &fakeBuilder{out: okOutput()}
	e, build := buildEnv(t, b)
	e.clock.Advance(0)
	res, err := build.Do(as(employee), usecase.BuildCmd{
		Entry: "src/app.ts",
		Files: map[string]string{"src/app.ts": "export default 1;", "src/lib/util.ts": "export const x = 1;", "tsconfig.json": "{}"},
	})
	require.NoError(t, err)
	assert.True(t, res.OK)
	assert.Equal(t, "src/app.ts", b.entry)
	assert.Equal(t, map[string]string{"src/app.ts": "export default 1;", "src/lib/util.ts": "export const x = 1;", "tsconfig.json": "{}"}, b.seen,
		"every file lands at its path under one directory")
	assert.True(t, strings.HasPrefix(filepath.Base(b.dir), "arbor-build-"))
	_, statErr := os.Stat(b.dir)
	assert.True(t, os.IsNotExist(statErr), "the build directory is removed afterwards")

	assert.JSONEq(t, manifestJSON, string(res.Manifest))
	assert.Equal(t, len(b.out.Bundle), res.BundleBytes)
	assert.Equal(t, domain.BundleHash(b.out.Manifest, b.out.Bundle), res.Hash, "the node's hash over what it built")
	assert.Equal(t, b.out.Diagnostics, res.Diagnostics, "warnings ride along on an ok build")
	assert.Nil(t, res.Published, "not asked to publish")
	_, err = e.cat.GetLabel(context.Background(), "care", "latest")
	assert.True(t, domain.HasCode(err, "not_found"), "nothing published")
}

func TestBuild_FailedBuildIsAResultNotAnError(t *testing.T) {
	diags := []usecase.BuildDiagnostic{{File: "app.ts", Line: 2, Col: 7, Message: "TS2322: Type 'string' is not assignable to type 'number'.", Severity: "error"}}
	b := &fakeBuilder{out: usecase.BuilderOutput{Diagnostics: diags}, err: domain.Invalid("typecheck failed", domain.FieldDetail("typecheck", "tsc", "app.ts(2,7): error TS2322"))}
	_, build := buildEnv(t, b)
	res, err := build.Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "const x: number = 's';"}, Publish: true, Dev: true})
	require.NoError(t, err)
	assert.False(t, res.OK)
	assert.Nil(t, res.Manifest)
	assert.Equal(t, diags, res.Diagnostics)
	assert.Nil(t, res.Published, "a failed build is never published")

	// A req.invalid error with no located diagnostic becomes one on the entry.
	b = &fakeBuilder{err: domain.Invalid("bundle failed", domain.FieldDetail("bundle", "esbuild", `Could not resolve "./missing"`))}
	_, build = buildEnv(t, b)
	res, err = build.Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}})
	require.NoError(t, err)
	assert.False(t, res.OK)
	require.Len(t, res.Diagnostics, 1)
	assert.Equal(t, usecase.BuildDiagnostic{File: "app.ts", Message: `bundle failed: Could not resolve "./missing"`, Severity: "error", Code: "build"}, res.Diagnostics[0])

	// Anything else is the node failing: an internal error.
	b = &fakeBuilder{err: errors.New("esbuild produced no output")}
	_, build = buildEnv(t, b)
	_, err = build.Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}})
	assert.Equal(t, domain.CodeInternal, domain.CodeOf(err))
}

// A publish stores what the node built: the manifest, the artifact, the
// source map, and the very files it built from; the hash is the node's own
// over manifest and artifact.
func TestBuild_PublishStoresWhatItBuilt(t *testing.T) {
	b := &fakeBuilder{out: okOutput()}
	e, build := buildEnv(t, b)
	res, err := build.Do(as(employee), usecase.BuildCmd{App: "care", Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Publish: true, Version: "1.0.0"})
	require.NoError(t, err)
	require.True(t, res.OK)
	require.NotNil(t, res.Published)
	assert.Equal(t, usecase.PublishedBundle{App: "care", Version: "1.0.0", Revision: 1, Label: "latest"}, *res.Published, "label defaults to latest")
	stored, err := e.bundle(context.Background(), "care", "1.0.0")
	require.NoError(t, err)
	assert.Equal(t, domain.BundleHash(b.out.Manifest, b.out.Bundle), stored.Hash)
	assert.Equal(t, res.Hash, stored.Hash)
	assert.Equal(t, b.out.Bundle, stored.Artifact)
	assert.Equal(t, b.out.SourceMap, stored.SourceMap, "the source map is stored with the version")
	assert.Equal(t, T0, stored.CreatedAt)
	require.NotNil(t, stored.Source, "a publish carries the files it built")
	assert.Equal(t, catalog.Source{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}}, *stored.Source)
	p, err := e.cat.GetLabel(context.Background(), "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, catalog.Label{App: "care", Label: "latest", Revision: 1, UpdatedAt: T0, By: "emp-1"}, p, "the publisher moved it")

	// An explicit label, with the same build as before: identical
	// content is reused (no new version minted), and only the label moves.
	res, err = build.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Publish: true, Version: "1.0.0", Label: "canary"})
	require.NoError(t, err)
	assert.Equal(t, usecase.PublishedBundle{App: "care", Version: "1.0.0", Revision: 1, Label: "canary", Reused: true}, *res.Published, "the same release with the same settings: the same revision")
	p, err = e.cat.GetLabel(context.Background(), "care", "canary")
	require.NoError(t, err)
	assert.Equal(t, 1, p.Revision)

	// The manifest must name the app the editor opened.
	res, err = build.Do(as(employee), usecase.BuildCmd{App: "sales", Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Publish: true, Version: "1.0.0"})
	require.NoError(t, err)
	assert.False(t, res.OK)
	require.Len(t, res.Diagnostics, 2, "the warning plus the mismatch")
	assert.Contains(t, res.Diagnostics[1].Message, `declares app "care"`)
	assert.Nil(t, res.Published)

	// Without a store, publish is unavailable; a plain build still works.
	build.Coord = nil
	_, err = build.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Publish: true, Version: "1.0.0"})
	assert.Equal(t, "unavailable.publish", domain.CodeOf(err))
	res, err = build.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}})
	require.NoError(t, err)
	assert.True(t, res.OK)
}

// publishBuild publishes a build whose bundle is artifact, as the given
// identity, to label.
func publishBuild(t *testing.T, e *env, id domain.Identity, manifest, artifact, label string) usecase.PublishedBundle {
	t.Helper()
	b := usecase.Build{Builder: &fakeBuilder{out: usecase.BuilderOutput{Manifest: json.RawMessage(manifest), Bundle: []byte(artifact)}},
		Coord: e.cat, Clock: e.clock, TempDir: t.TempDir()}
	res, err := b.Do(as(id), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": artifact}, Publish: true, Dev: true, Label: label})
	require.NoError(t, err)
	require.True(t, res.OK, "%v", res.Diagnostics)
	return *res.Published
}

// Dev versions count up per app (0.1.0-dev.N), and a label moves only
// itself, stamped with the publish's time, through Build.
func TestBuild_PublishCountsDevVersionsAndMovesLabels(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pub := publishBuild(t, e, service, manifestJSON, "js-1", "")
	assert.Equal(t, usecase.PublishedBundle{App: "care", Version: "0.1.0-dev.1", Revision: 1, Label: "latest"}, pub, "the first dev build of an app; latest by default")

	e.clock.Advance(time.Hour)
	pub = publishBuild(t, e, employee, manifestJSON, "js-2", "latest")
	assert.Equal(t, "0.1.0-dev.2", pub.Version)
	stored, err := e.bundle(ctx, "care", "0.1.0-dev.2")
	require.NoError(t, err)
	assert.Equal(t, T0.Add(time.Hour), stored.CreatedAt)
	p, err := e.cat.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, catalog.Label{App: "care", Label: "latest", Revision: 2, UpdatedAt: T0.Add(time.Hour), By: "emp-1"}, p)

	// A different label leaves latest alone but still registers a version.
	pub = publishBuild(t, e, service, manifestJSON, "js-3", "canary")
	assert.Equal(t, "0.1.0-dev.3", pub.Version)
	p, err = e.cat.GetLabel(ctx, "care", "latest")
	require.NoError(t, err)
	assert.Equal(t, 2, p.Revision)
	p, err = e.cat.GetLabel(ctx, "care", "canary")
	require.NoError(t, err)
	assert.Equal(t, catalog.Label{App: "care", Label: "canary", Revision: 3, UpdatedAt: T0.Add(time.Hour), By: "svc-1"}, p)

	// Versions are per app.
	other := strings.Replace(manifestJSON, `"app": "care"`, `"app": "sales"`, 1)
	pub = publishBuild(t, e, service, other, "js", "latest")
	assert.Equal(t, "sales", pub.App)
	assert.Equal(t, "0.1.0-dev.1", pub.Version)
}

// When the app's latest version already has the hash about to be stored,
// nothing new is minted (care was at v38 for identical content every
// restart): the existing version is returned and only the label moves.
// A different artifact is a new version.
func TestBuild_PublishReusesTheNewestDevVersionWhenTheHashIsUnchanged(t *testing.T) {
	e := newEnv(t)
	first := publishBuild(t, e, service, manifestJSON, "js-1", "latest")
	assert.False(t, first.Reused)
	created, err := e.bundle(context.Background(), "care", "0.1.0-dev.1")
	require.NoError(t, err)

	e.clock.Advance(time.Hour)
	second := publishBuild(t, e, service, manifestJSON, "js-1", "latest")
	assert.Equal(t, "0.1.0-dev.1", second.Version, "identical content: no new version")
	assert.True(t, second.Reused)
	again, err := e.bundle(context.Background(), "care", "0.1.0-dev.1")
	require.NoError(t, err)
	assert.Equal(t, created.CreatedAt, again.CreatedAt, "the existing version's own record, unchanged")
	_, err = e.bundle(context.Background(), "care", "0.1.0-dev.2")
	assert.True(t, domain.HasCode(err, "not_found"), "nothing was minted")

	fourth := publishBuild(t, e, service, manifestJSON, "js-2", "latest")
	assert.Equal(t, "0.1.0-dev.2", fourth.Version)
	assert.False(t, fourth.Reused)
}

// A builder that produced a manifest the store would reject publishes
// nothing: the build is not ok.
func TestBuild_PublishRejectsAnInvalidManifest(t *testing.T) {
	b := &fakeBuilder{out: usecase.BuilderOutput{Manifest: json.RawMessage(`{"app":"xyz"}`), Bundle: []byte("js")}}
	e, build := buildEnv(t, b)
	res, err := build.Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Publish: true, Dev: true})
	require.NoError(t, err)
	assert.False(t, res.OK)
	assert.Nil(t, res.Published)
	_, err = e.cat.GetLabel(context.Background(), "xyz", "latest")
	assert.Equal(t, "not_found.label", domain.CodeOf(err))
}

// CollectBundleSources reads an app directory's .ts files by relative slash
// path, plus the root README.md and package.json, prompts/*.md (one level) and the
// reference files docs/**/*.{md,txt}, skipping
// node_modules, dist and dot-directories, and requires the entry.
func TestCollectBundleSources(t *testing.T) {
	dir := t.TempDir()
	for p, src := range map[string]string{
		"app.ts": "a", "lib/util.ts": "u", "README.md": "readme", "tsconfig.json": "{}",
		"package.json": `{"version":"1.0.0"}`, "lib/package.json": "no",
		"prompts/helper.md": "help", "prompts/drafts/later.md": "no", "prompts/notes.txt": "no",
		"docs/rules/combat.md": "rules", "docs/lore.txt": "lore", "docs/map.png": "no",
		"lib/README.md": "no", "CHANGES.md": "no",
		"node_modules/x/index.ts": "no", "dist/bundle.ts": "no", ".cache/y.ts": "no",
	} {
		full := filepath.Join(dir, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(src), 0o644))
	}
	src, err := usecase.CollectBundleSources(dir, "")
	require.NoError(t, err)
	assert.Equal(t, catalog.Source{Entry: "app.ts", Files: map[string]string{
		"app.ts": "a", "lib/util.ts": "u", "README.md": "readme", "package.json": `{"version":"1.0.0"}`, "prompts/helper.md": "help",
		"docs/rules/combat.md": "rules", "docs/lore.txt": "lore",
	}}, src.Source)
	assert.Nil(t, src.Defaults, "no arbor.yaml: no defaults")

	_, err = usecase.CollectBundleSources(dir, "main.ts")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

func TestBuild_Validation(t *testing.T) {
	b := &fakeBuilder{out: okOutput()}
	_, build := buildEnv(t, b)
	build.MaxBytes = 32
	for name, tc := range map[string]struct {
		cmd   usecase.BuildCmd
		field string
	}{
		"no entry":            {usecase.BuildCmd{Files: map[string]string{"app.ts": "x"}}, "entry"},
		"no files":            {usecase.BuildCmd{Entry: "app.ts"}, "files"},
		"entry not in files":  {usecase.BuildCmd{Entry: "main.ts", Files: map[string]string{"app.ts": "x"}}, "entry"},
		"absolute path":       {usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x", "/etc/passwd": "x"}}, "files"},
		"dotdot path":         {usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x", "../escape.ts": "x"}}, "files"},
		"too large":           {usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": strings.Repeat("x", 33)}}, "files"},
		"a NUL in a source":   {usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x", "helper.ts": "export const a = 1;\x00\x00"}}, "files"},
		"bad label":           {usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Label: "Latest"}, "label"},
		"revision-like label": {usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Label: "r3"}, "label"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := build.Do(as(employee), tc.cmd)
			require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
			var fields []string
			for _, d := range domain.As(err).Details {
				fields = append(fields, d.Field)
			}
			assert.Contains(t, fields, tc.field)
		})
	}
	assert.Equal(t, 0, b.calls, "nothing invalid reaches the builder")
}

func TestBuild_DurationFromClock(t *testing.T) {
	e := newEnv(t)
	slow := &clockBuilder{clock: e.clock, out: okOutput()}
	build := usecase.Build{Builder: slow, Clock: e.clock, TempDir: t.TempDir()}
	res, err := build.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}})
	require.NoError(t, err)
	assert.Equal(t, 1500*time.Millisecond, res.Duration)
}

// clockBuilder advances the fake clock while "building".
type clockBuilder struct {
	clock interface{ Advance(time.Duration) }
	out   usecase.BuilderOutput
}

func (b *clockBuilder) Build(context.Context, string, string) (usecase.BuilderOutput, error) {
	b.clock.Advance(1500 * time.Millisecond)
	return b.out, nil
}

// manifestWithPrompts is manifestJSON declaring the given prompts.
func manifestWithPrompts(t *testing.T, decls ...domain.PromptDecl) json.RawMessage {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(manifestJSON), &m))
	m["prompts"] = decls
	raw, err := json.Marshal(m)
	require.NoError(t, err)
	return raw
}

// A store prompt the bundle declares that the store does not have yet is a
// warning (prompts/store-missing), not an error: the operator may put it
// right after. A present one, a file prompt, or a node without a store says
// nothing.
func TestBuild_WarnsOnAMissingStorePrompt(t *testing.T) {
	manifest := manifestWithPrompts(t,
		domain.PromptDecl{ID: "style", Source: "store"},
		domain.PromptDecl{ID: "tone", Source: "store", Ref: "stable"},
		domain.PromptDecl{ID: "here", Source: "store"},
	)
	b := &fakeBuilder{out: usecase.BuilderOutput{Manifest: manifest, Bundle: []byte("var __arbor_app = {};")}}
	e, build := buildEnv(t, b)
	_, _, err := e.cat.PutPrompt(context.Background(), catalog.Prompt{App: "care", ID: "here", Text: "present", CreatedAt: T0})
	require.NoError(t, err)

	res, err := build.Do(as(employee), usecase.BuildCmd{App: "care", Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Publish: true, Dev: true})
	require.NoError(t, err)
	assert.True(t, res.OK, "a warning does not block the build: %v", res.Diagnostics)
	require.NotNil(t, res.Published, "nor the publish")
	assert.Equal(t, []usecase.BuildDiagnostic{
		{File: "app.ts", Severity: "warning", Code: usecase.RuleStoreMissing, Message: "prompts/store-missing: store prompt care/style@latest does not exist yet; put it in the app's prompt store, or sessions fail to open"},
		{File: "app.ts", Severity: "warning", Code: usecase.RuleStoreMissing, Message: "prompts/store-missing: store prompt care/tone@stable does not exist yet; put it in the app's prompt store, or sessions fail to open"},
	}, res.Diagnostics)

	// Once put (and tagged), nothing to say.
	_, _, err = e.cat.PutPrompt(context.Background(), catalog.Prompt{App: "care", ID: "style", Text: "s", CreatedAt: T0})
	require.NoError(t, err)
	p, _, err := e.cat.PutPrompt(context.Background(), catalog.Prompt{App: "care", ID: "tone", Text: "t", CreatedAt: T0})
	require.NoError(t, err)
	require.NoError(t, e.cat.TagPrompt(context.Background(), catalog.PromptTag{App: "care", ID: "tone", Tag: "stable", Version: p.Version}))
	res, err = build.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}})
	require.NoError(t, err)
	assert.True(t, res.OK)
	assert.Empty(t, res.Diagnostics)

	// A node without a store cannot tell: no warning.
	_, build = buildEnv(t, b)
	build.Coord = nil
	res, err = build.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "x"}})
	require.NoError(t, err)
	assert.True(t, res.OK)
	assert.Empty(t, res.Diagnostics)
}

// A published version carries every file it was built from, the readme and
// prompt files beside the .ts sources, so the UI can show the readme.
func TestBuild_PublishKeepsTheReadme(t *testing.T) {
	b := &fakeBuilder{out: okOutput()}
	e, build := buildEnv(t, b)
	files := map[string]string{"app.ts": "x", "README.md": "# Care\n", "prompts/helper.md": "Help.\n"}
	res, err := build.Do(as(employee), usecase.BuildCmd{App: "care", Entry: "app.ts", Files: files, Publish: true, Dev: true})
	require.NoError(t, err)
	require.True(t, res.OK)
	assert.Equal(t, files, b.seen, "the builder sees them in place")
	stored, err := e.bundle(context.Background(), "care", res.Published.Version)
	require.NoError(t, err)
	require.NotNil(t, stored.Source)
	assert.Equal(t, files, stored.Source.Files)
}
