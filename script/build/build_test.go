package build

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"

	"github.com/loaapp/arbor/tooltest"
)

var t0 = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)

func newLoader(t *testing.T) *script.Loader {
	t.Helper()
	l, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id")})
	require.NoError(t, err)
	return l
}

// sdkPath is the checkout's SDK copied outside the module (buildtest.SDK):
// a build against the checkout's own would list sdk/ and the repository
// root, inputs of this package's cached result that move with any
// top-level change (CLAUDE.md "Test inputs").
func sdkPath(t *testing.T) string {
	t.Helper()
	return buildtest.SDK(t)
}

func write(t *testing.T, dir, name, src string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644))
}

func errorsOf(ds []Diagnostic) []Diagnostic {
	var out []Diagnostic
	for _, d := range ds {
		if d.Severity == SeverityError {
			out = append(out, d)
		}
	}
	return out
}

// The example app builds with the SDK resolved through the SDK option and
// typechecks over a generated tsconfig when the directory has none.
func TestBuildExampleWithSDKOption(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "examples", "care-ts", "app.ts"))
	require.NoError(t, err)
	dir := t.TempDir() // no tsconfig.json, no node_modules: an editor's files
	write(t, dir, "app.ts", string(src))
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t), Typecheck: true})
	require.NoError(t, err)
	assert.Contains(t, string(res.Manifest), `"app": "care"`)
	assert.NotEmpty(t, res.Hash)
	assert.Empty(t, errorsOf(res.Diagnostics))
	var m domain.Manifest
	require.NoError(t, json.Unmarshal(res.Manifest, &m))
	assert.Empty(t, m.Imports, "the example imports no host module")
	assert.NotContains(t, string(res.Manifest), `"imports"`)
	if tooltest.HasAt(t, tooltest.TSC, FindTSC(dir, sdkPath(t), DefaultBinDirs()).Path) {
		assert.Empty(t, res.Warnings, "with tsc at hand and an SDK path the typecheck runs instead of warning")
		assert.Empty(t, skippedOf(res.Diagnostics), "and the check was made")
	} else {
		require.Len(t, skippedOf(res.Diagnostics), 1, "without one the result says the check was not made")
	}
}

// A build carries its source map (JSON v3): the app's files by their path
// in the app directory, the SDK's under @arbor/sdk/ rather than a path
// climbing out of the build directory, and no sourceMappingURL comment in
// the bundle (the map travels beside it, stored with the version).
func TestBuildEmitsSourceMap(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "examples", "care-ts", "app.ts"))
	require.NoError(t, err)
	dir := t.TempDir()
	write(t, dir, "app.ts", string(src))
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t)})
	require.NoError(t, err)
	require.NotEmpty(t, res.SourceMap)
	var sm struct {
		Version  int      `json:"version"`
		Sources  []string `json:"sources"`
		Mappings string   `json:"mappings"`
	}
	require.NoError(t, json.Unmarshal(res.SourceMap, &sm))
	assert.Equal(t, 3, sm.Version)
	assert.Contains(t, sm.Sources, "app.ts")
	assert.NotEmpty(t, sm.Mappings)
	sdk := 0
	for _, s := range sm.Sources {
		assert.False(t, strings.HasPrefix(s, ".."), "no source climbs out of the app directory: %s", s)
		if strings.HasPrefix(s, "@arbor/sdk/") {
			sdk++
		}
	}
	assert.Positive(t, sdk, "the SDK's files are named by package")
	assert.NotContains(t, string(res.Bundle), "sourceMappingURL")
	assert.Equal(t, domain.BundleHash(res.Manifest, res.Bundle), res.Hash, "the map is not part of the hash")
}

// esbuild's messages become located diagnostics (1-based line and column)
// beside the req.invalid error the CLI reports.
func TestBuildEsbuildDiagnostics(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app.ts", "const a = 1;\nimport { nope } from './missing';\nexport default nope;\n")
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	errs := errorsOf(res.Diagnostics)
	require.Len(t, errs, 1)
	assert.Equal(t, "app.ts", errs[0].File)
	assert.Equal(t, 2, errs[0].Line)
	assert.Equal(t, 22, errs[0].Col, "column of the specifier, 1-based")
	assert.Contains(t, errs[0].Message, `Could not resolve "./missing"`)
	assert.Equal(t, "esbuild", errs[0].Code, "the stage is the code")
}

// A bundle that evaluates but declares no manifest, or an invalid one, is a
// diagnostic on the entry and a req.invalid error, never an internal one.
func TestBuildManifestDiagnostics(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app.ts", "export default { hello: 1 };\n")
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	errs := errorsOf(res.Diagnostics)
	require.Len(t, errs, 1)
	assert.Equal(t, Diagnostic{File: "app.ts", Message: "bundle app has no manifest(): export default bundle({...}) is required", Severity: SeverityError, Code: "manifest"}, errs[0])

	write(t, dir, "app.ts", "export default { manifest: () => { throw new Error('boom'); } };\n")
	res, err = Build(context.Background(), newLoader(t), Options{Dir: dir})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	errs = errorsOf(res.Diagnostics)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Message, "boom")
}

// Instructions that are no string or object are refused in the SDK's words,
// naming the field and what it takes, never the engine's "Cannot use 'in'
// operator" (the defect pass, D5).
func TestBuildRefusesInstructionsOfTheWrongTypeInTheSDKsWords(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app.ts", `import { agent, bundle } from '@arbor/sdk';
const a = agent('front', { instructions: 42 as never });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`)
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t)})
	require.Error(t, err)
	errs := errorsOf(res.Diagnostics)
	require.NotEmpty(t, errs, "%v", err)
	var msgs []string
	for _, d := range errs {
		msgs = append(msgs, d.Message)
	}
	all := strings.Join(msgs, "\n")
	assert.Contains(t, all, "agent front: instructions must be a string, fromPrompt(id) or fromVar(name)")
	assert.NotContains(t, all, "Cannot use 'in' operator")
}

// A tool's retry is part of the manifest (agents[name].tool_retry), and one
// that cannot run fails the build with the field it names (tasks item 9).
func TestBuildChecksAToolsRetry(t *testing.T) {
	src := func(attempts int) string {
		return `import { agent, bundle, ToolError } from '@arbor/sdk';
const a = agent('front', { instructions: 'x' }).tool({
  name: 'fetch_order', description: 'Fetches an order.', params: { type: 'object' },
  retry: { attempts: ` + strconv.Itoa(attempts) + `, backoff: { initial: '500ms' }, deadline: '30s' },
  handler: () => { throw new ToolError('busy', { retryable: true }); },
});
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`
	}
	dir := t.TempDir()
	write(t, dir, "app.ts", src(3))
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t)})
	require.NoError(t, err, "%+v", res.Diagnostics)
	m, err := domain.ParseManifest(res.Manifest)
	require.NoError(t, err)
	assert.Equal(t, map[string]domain.ToolRetry{"fetch_order": {Attempts: 3, Backoff: domain.ToolBackoff{Initial: domain.Duration(500 * time.Millisecond)}, Deadline: domain.Duration(30 * time.Second)}},
		m.Agents["front"].ToolRetry)

	write(t, dir, "app.ts", src(40))
	_, err = Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	de := domain.As(err)
	require.NotNil(t, de)
	var fields []string
	for _, d := range de.Details {
		fields = append(fields, d.Field)
	}
	assert.Contains(t, fields, "agents.front.tool_retry.fetch_order.attempts")
}

// tsc, when found, contributes located diagnostics and fails the build.
func TestBuildTypecheckDiagnostics(t *testing.T) {
	dir := t.TempDir()
	tooltest.At(t, tooltest.TSC, FindTSC(dir, sdkPath(t), DefaultBinDirs()).Path)
	write(t, dir, "app.ts", "import { agent } from '@arbor/sdk';\nconst x: number = 's';\nexport default agent(x as unknown as string);\n")
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t), Typecheck: true})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, err.Error(), "typecheck failed")
	errs := errorsOf(res.Diagnostics)
	require.Len(t, errs, 1)
	assert.Equal(t, "app.ts", errs[0].File)
	assert.Equal(t, 2, errs[0].Line)
	assert.Equal(t, 7, errs[0].Col)
	assert.True(t, strings.HasPrefix(errs[0].Message, "TS2322: "), errs[0].Message)
	assert.Equal(t, "TS2322", errs[0].Code, "tsc's code is the code")

	// Without a tsconfig or an SDK path the typecheck is skipped (no SDK to
	// find tsc beside, or none to generate a tsconfig over) with a warning
	// diagnostic that says so.
	res, err = Build(context.Background(), newLoader(t), Options{Dir: dir, Typecheck: true})
	require.Error(t, err, "esbuild cannot resolve @arbor/sdk without the alias")
	skipped := skippedOf(res.Diagnostics)
	require.Len(t, skipped, 1, "%+v", res.Diagnostics)
	assert.Equal(t, SeverityWarning, skipped[0].Severity)
	assert.Contains(t, skipped[0].Message, "the type check was not made")
}

// arbor:* host modules are externals: esbuild leaves them to the sandbox
// instead of failing to resolve them.
func TestBuildHostModulesAreExternal(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app.ts", "import { sha256 } from 'arbor:crypto';\nexport default { manifest: () => ({ app: sha256('x') }) };\n")
	res, _ := Build(context.Background(), newLoader(t), Options{Dir: dir})
	for _, d := range res.Diagnostics {
		assert.NotContains(t, d.Message, `Could not resolve "arbor:crypto"`)
	}
}

// A host module (arbor:*) is an esbuild external the sandbox resolves at
// load; the generated tsconfig sees its declarations too, so an editor's
// program importing one typechecks and builds.
func TestBuildResolvesHostModules(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app.ts", `import { agent, bundle } from '@arbor/sdk';
import { sha256, randomUUID } from 'arbor:crypto';
const a = agent('front', { instructions: 'hi ' + sha256('x').slice(0, 4) + randomUUID() });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`)
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t), Typecheck: true})
	require.NoError(t, err, "%+v", res.Diagnostics)
	assert.Empty(t, errorsOf(res.Diagnostics))
	assert.Contains(t, string(res.Manifest), `"app": "demo"`)
	assert.Contains(t, string(res.Bundle), `__require("arbor:crypto")`, "the module stays external")
	var m domain.Manifest
	require.NoError(t, json.Unmarshal(res.Manifest, &m))
	assert.Equal(t, []string{"arbor:crypto"}, m.Imports, "the build records the bundle's host-module imports")
	assert.Equal(t, domain.BundleHash(res.Manifest, res.Bundle), res.Hash, "the hash covers the recorded imports")
}

// Imports are recorded at the bundle level, sorted and once each, from
// every file of the program.
func TestBuildRecordsImportsAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "util.ts", "import { randomUUID } from 'arbor:crypto';\nimport * as k from 'arbor:kv';\nexport const id = () => randomUUID() + String(k);\n")
	write(t, dir, "app.ts", `import { agent, bundle } from '@arbor/sdk';
import { sha256 } from 'arbor:crypto';
import { id } from './util';
const a = agent('front', { instructions: 'hi ' + sha256('x') + id });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`)
	mods := script.NewModules()
	require.NoError(t, mods.Register("arbor:kv", func(*script.ModuleHost) (map[string]any, error) { return map[string]any{}, nil }))
	l, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Modules: mods})
	require.NoError(t, err)
	res, err := Build(context.Background(), l, Options{Dir: dir, SDK: sdkPath(t)})
	require.NoError(t, err, "%+v", res.Diagnostics)
	var m domain.Manifest
	require.NoError(t, json.Unmarshal(res.Manifest, &m))
	assert.Equal(t, []string{"arbor:crypto", "arbor:kv"}, m.Imports, "arbor:kv needs a grant at run time; the build links everything")
}

// The build ships prompts/<id>.md as manifest.prompt_files, declares each
// file the bundle did not as {id, source: file}, keeps the bundle's key
// order, and replaces whatever prompt_files the bundle's manifest() claimed.
func TestBuildShipsPromptFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app.ts", `import { agent, bundle, fromPromptFile } from '@arbor/sdk';
const a = agent('front', { instructions: fromPromptFile('rules') }).prompts('store:dm_intro', 'file:greeting');
const b = bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
export default { ...b, manifest: () => ({ ...b.manifest(), prompt_files: { forged: 'not from a file' } }) };
`)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "prompts", "drafts"), 0o755))
	write(t, dir, "prompts/rules.md", "The rules.\n")
	write(t, dir, "prompts/greeting.md", "Hello.\n")
	write(t, dir, "prompts/extra.md", "Extra.\n")
	write(t, dir, "prompts/notes.txt", "not a prompt")
	write(t, dir, "prompts/drafts/later.md", "a subdirectory is not read")
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t)})
	require.NoError(t, err, "%+v", res.Diagnostics)
	m, err := domain.ParseManifest(res.Manifest)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"rules": "The rules.\n", "greeting": "Hello.\n", "extra": "Extra.\n"}, m.PromptFiles)
	assert.Equal(t, []domain.PromptDecl{
		{ID: "rules", Source: "file"},
		{ID: "dm_intro", Source: "store"}, // a bundle names no store version (prompts/ref-in-bundle)
		{ID: "greeting", Source: "file"},
		{ID: "extra", Source: "file"}, // implicitly declared: shipped, not named by the bundle
	}, m.Prompts)
	var keys []string
	dec := json.NewDecoder(strings.NewReader(string(res.Manifest)))
	_, _ = dec.Token()
	for dec.More() {
		tok, _ := dec.Token()
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		require.NoError(t, dec.Decode(&skip))
	}
	assert.Equal(t, []string{"app", "roots", "session", "agents", "prompts", "prompt_files"}, keys)
}

// A prompt file whose name is not a prompt id fails the build, located on
// the file.
func TestBuildRefusesABadPromptFileName(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app.ts", "import { agent, bundle } from '@arbor/sdk';\nconst front = agent('front');\nexport default bundle({ app: 'demo', roots: [front], session: { exposed: [front] } });\n")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "prompts"), 0o755))
	write(t, dir, "prompts/Bad Name.md", "x")
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	errs := errorsOf(res.Diagnostics)
	require.Len(t, errs, 1)
	assert.Equal(t, "prompts/Bad Name.md", errs[0].File)
	assert.Contains(t, errs[0].Message, "is not a prompt id")
}

// A README.md beside the sources (CollectBundleSources sends it so the
// version stores it) is ignored by the build: no diagnostic, no warning,
// the same manifest and bundle as without it, typecheck included.
func TestBuildIgnoresAReadme(t *testing.T) {
	const app = "import { agent, bundle } from '@arbor/sdk';\nconst front = agent('front', { instructions: 'hi' });\nexport default bundle({ app: 'demo', roots: [front], session: { exposed: [front] } });\n"
	sdk := sdkPath(t)
	plain := t.TempDir()
	write(t, plain, "app.ts", app)
	want, err := Build(context.Background(), newLoader(t), Options{Dir: plain, SDK: sdk, Typecheck: true})
	require.NoError(t, err, "%+v", want.Diagnostics)

	dir := t.TempDir()
	write(t, dir, "app.ts", app)
	write(t, dir, "README.md", "# Demo\n\nSee `app.ts`. ```ts\nconst x: number = 'not checked';\n```\n")
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdk, Typecheck: true})
	require.NoError(t, err, "%+v", res.Diagnostics)
	// nothing but the skipped check's warning where this machine has no tsc
	assert.Empty(t, withoutSkipped(res.Diagnostics))
	assert.Equal(t, want.Diagnostics, res.Diagnostics)
	assert.Equal(t, want.Warnings, res.Warnings)
	assert.Equal(t, string(want.Manifest), string(res.Manifest))
	assert.Equal(t, want.Hash, res.Hash)
	assert.NotContains(t, string(res.Manifest), "README")
}

// The reference files under docs/ (any depth, .md and .txt) ship as
// manifest.doc_files by their path in the app; anything else under docs/,
// dot-files, and what the bundle's manifest() claimed are not.
func TestBuildShipsDocFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app.ts", `import { agent, bundle } from '@arbor/sdk';
const a = agent('front', { instructions: 'x' }).docs({ search: true });
const b = bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, uses: { artifacts: {} } });
export default { ...b, manifest: () => ({ ...b.manifest(), doc_files: { 'docs/forged.md': 'not from a file' } }) };
`)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "docs", "rules", ".drafts"), 0o755))
	write(t, dir, "docs/rules/combat.md", "# Combat\n")
	write(t, dir, "docs/lore.txt", "Lore.\n")
	write(t, dir, "docs/map.png", "binary")
	write(t, dir, "docs/.hidden.md", "hidden")
	write(t, dir, "docs/rules/.drafts/later.md", "a dot-directory is not read")
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t)})
	require.NoError(t, err, "%+v", res.Diagnostics)
	m, err := domain.ParseManifest(res.Manifest)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"docs/rules/combat.md": "# Combat\n", "docs/lore.txt": "Lore.\n"}, m.DocFiles)
}

// A build is a function of its sources (the digest names the code: a second
// node, a second machine and a retried publish must arrive at the same
// one): the same app built from two directories, at different depths from
// the SDK, is the same bundle, source map and hash. esbuild names each
// module it bundles by its path from the build directory, in a comment
// above it; the SDK's used to carry the path between the two directories.
func TestBuildIsAFunctionOfItsSources(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "examples", "care-ts", "app.ts"))
	require.NoError(t, err)
	shallow := t.TempDir()
	deep := filepath.Join(t.TempDir(), "a", "longer", "way", "down")
	require.NoError(t, os.MkdirAll(deep, 0o755))
	write(t, shallow, "app.ts", string(src))
	write(t, deep, "app.ts", string(src))
	one, err := Build(context.Background(), newLoader(t), Options{Dir: shallow, SDK: sdkPath(t)})
	require.NoError(t, err)
	two, err := Build(context.Background(), newLoader(t), Options{Dir: deep, SDK: sdkPath(t)})
	require.NoError(t, err)
	assert.Equal(t, one.Hash, two.Hash, "the hash")
	assert.Equal(t, string(one.SourceMap), string(two.SourceMap), "the source map")
	assert.True(t, bytes.Equal(one.Bundle, two.Bundle), "the bundle")
	assert.NotContains(t, string(one.Bundle), "../", "no path climbs out of the build directory in the bundle")
	assert.Contains(t, string(one.Bundle), "// @arbor/sdk/src/", "an SDK module is named as the source map names it")
}
