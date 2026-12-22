package tsgen_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/tsgen"

	"github.com/loaapp/arbor/tooltest"
)

// The generated host-module file declares every registered module with its
// exports, and the registry carries arbor:crypto with the fixed signature
// the host implements.
func TestRenderHostModules(t *testing.T) {
	src := tsgen.RenderHostModules(tsgen.HostModules())
	assert.Contains(t, src, `declare module "arbor:crypto" {`)
	assert.Contains(t, src, "export function sha256(data: string | Uint8Array): string;")
	assert.Contains(t, src, "export function hmacSha256(key: string | Uint8Array | KeyHandle, data: string | Uint8Array): string;")
	assert.Contains(t, src, "export function randomUUID(): string;")
	assert.Contains(t, src, `declare module "arbor:prompt" {`)
	assert.Contains(t, src, "export function loadPrompt(id: string, opts?: { source?: PromptSource; ref?: string }): string;")
	assert.Contains(t, src, `declare module "arbor:http" {`)
	assert.Contains(t, src, "export function endpoint(name: string): Endpoint;")
	assert.Contains(t, src, "export function isHttpError(e: unknown): e is HttpError;")
	assert.Contains(t, src, `declare module "arbor:node" {`)
	assert.Contains(t, src, "export const node: NodeApi;")
	assert.Contains(t, src, "export function isNodeError(e: unknown): e is NodeError;")
	assert.Equal(t, []string{"arbor:crypto", "arbor:prompt", "arbor:http", "arbor:node", "arbor:relay"}, tsgen.HostModuleNames())

	// Deterministic, and braces balance.
	assert.Equal(t, src, tsgen.RenderHostModules(tsgen.HostModules()))
	assert.Equal(t, strings.Count(src, "{"), strings.Count(src, "}"))

	// Docs become JSDoc; a trailing semicolon on a decl is not doubled.
	custom := tsgen.RenderHostModules([]tsgen.HostModule{{Name: "arbor:x", Doc: "X.", Exports: []tsgen.Export{{Decl: "const n: number;", Doc: "N."}}}})
	assert.Contains(t, custom, "/** X. */\ndeclare module \"arbor:x\" {\n  /** N. */\n  export const n: number;\n}\n")
}

// Generate publishes arbor.d.ts always and the SDK under node_modules when
// the declarations were built; the version tracks the content.
func TestGenerate(t *testing.T) {
	lib := tsgen.Generate()
	files, version := lib.Declarations()
	require.Contains(t, files, tsgen.HostModulesFile)
	assert.Len(t, version, 16)
	assert.Equal(t, lib.Version, tsgen.Generate().Version, "stable across calls")

	if !lib.SDKEmbedded {
		assert.Len(t, files, 1, "without the SDK's declarations only the host modules are served")
		tooltest.Need(t, tooltest.SDKTypes, sdkTypes(lib))
	}
	for _, p := range []string{"index.d.ts", "agent.d.ts", "bundle.d.ts", "types.d.ts", "runtime.d.ts", "modules/host.d.ts", "modules/labels.d.ts", "modules/schedule.d.ts", "modules/subagents.d.ts"} {
		assert.Contains(t, files, tsgen.SDKPrefix+p)
	}
	assert.Contains(t, files[tsgen.SDKPrefix+"index.d.ts"], "export { bundle,")
	assert.Contains(t, files[tsgen.SDKPrefix+"agent.d.ts"], "export declare function agent")
	for p := range files {
		assert.False(t, strings.HasPrefix(p, "/"), "paths are relative: %s", p)
		assert.False(t, strings.Contains(p, ".."), "paths are clean: %s", p)
	}
}

// When a tsc is at hand, a bundle that imports the SDK and a host module
// typechecks against exactly what the endpoint serves (and a wrong call does
// not), so the declarations are valid TypeScript, not just well-shaped text.
func TestDeclarationsTypecheck(t *testing.T) {
	tsc := tooltest.At(t, tooltest.TSC, findTSC(t))
	lib := tsgen.Generate()
	tooltest.Need(t, tooltest.SDKTypes, sdkTypes(lib))
	dir := t.TempDir()
	for p, src := range lib.Files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(src), 0o644))
	}
	tsconfig := `{"compilerOptions":{"target":"ES2020","module":"ESNext","moduleResolution":"bundler","lib":["ES2020"],"strict":true,"noEmit":true,"types":[],"noUncheckedIndexedAccess":true},"include":["*.ts","*.d.ts"]}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tsconfig.json"), []byte(tsconfig), 0o644))

	run := func(app string) (string, error) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(app), 0o644))
		cmd := exec.Command(tsc, "--noEmit", "-p", "tsconfig.json", "--pretty", "false")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	out, err := run(`import { agent, bundle } from '@arbor/sdk';
import { sha256, randomUUID } from 'arbor:crypto';
import { loadPrompt } from 'arbor:prompt';
const a = agent('a', { instructions: 'hi' }).prompts('store:greeting').hooks({ boot: (ctx) => ctx.emit('reply', { text: sha256(randomUUID()) + loadPrompt('greeting', { source: 'store' }) }) });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`)
	assert.NoError(t, err, "valid program must typecheck against the served declarations:\n%s", out)

	out, err = run(`import { actor, bundle } from '@arbor/sdk';
import { endpoint, request, isHttpError, type HttpResponse } from 'arbor:http';
const billing = endpoint('billing');
const a = actor('a', { async receive(ctx) {
  try {
    const r: HttpResponse = await billing.get('/invoices/42', { query: { expand: 'lines', n: [1, 2] }, timeout: '5s' });
    if (r.ok && !r.replayed) ctx.emit('invoice', r.json ?? null);
    await request({ endpoint: 'billing', method: 'POST', path: '/refunds', json: { invoice: 42 } });
  } catch (e) { if (isHttpError(e)) ctx.emit('failed', { code: e.code, retryable: e.retryable }); }
} });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, http: { billing: { url: 'https://billing.example/api', auth: { header: 'Authorization', prefix: 'Bearer ' }, methods: ['GET', 'POST'] } } });
`)
	assert.NoError(t, err, "a program calling arbor:http must typecheck:\n%s", out)

	out, err = run(`import { endpoint } from 'arbor:http';
void endpoint('billing').get('/x', { headers: { 'X-N': 1 } });
`)
	assert.Error(t, err, "a header value is a string")
	assert.Contains(t, out, "app.ts(2,")

	out, err = run(`import { hmacSha256 } from 'arbor:crypto';
const x: number = hmacSha256('k');
`)
	assert.Error(t, err, "a wrong call must be rejected")
	assert.Contains(t, out, "app.ts(2,")

	out, err = run(`import { loadPrompt } from 'arbor:prompt';
const t: string = loadPrompt('greeting', { source: 'disk' });
`)
	assert.Error(t, err, "a source is one of store, file, service")
	assert.Contains(t, out, "app.ts(2,")
}

// The JSON-schema renderer, as the tool typings will use it.
func TestTypeString(t *testing.T) {
	cases := map[string]string{
		`{"type":"string"}`:                           "string",
		`{"type":"integer"}`:                          "number",
		`{"type":"array","items":{"type":"boolean"}}`: "boolean[]",
		`{"type":"array"}`:                            "unknown[]",
		`{"enum":["a","b",1,null]}`:                   `"a" | "b" | 1 | null`,
		`{"anyOf":[{"type":"string"}]}`:               "unknown",
		`{"type":"object"}`:                           "{}",
		`{"type":["integer","null"]}`:                 "number | null",
		`{"type":"object","properties":{"zone":{"type":"string"},"ttl":{"type":"integer"},"a-b":{}},"required":["zone"]}`: `{ "a-b"?: {}; ttl?: number; zone: string }`,
	}
	for in, want := range cases {
		got, err := tsgen.TypeString(json.RawMessage(in))
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	_, err := tsgen.TypeString(json.RawMessage(`nope`))
	assert.Error(t, err)
}

// sdkTypes probes the SDK's declarations: built (make sdk-types) and
// embedded in this test binary, or not.
func sdkTypes(lib tsgen.Lib) func() tooltest.Probe {
	return func() tooltest.Probe {
		if lib.SDKEmbedded {
			return tooltest.Probe{Present: true, Answer: "the SDK's declarations are embedded"}
		}
		return tooltest.Probe{Answer: "the SDK's declarations are not embedded in this binary (lib.SDKEmbedded false: run make sdk-types before the tests)"}
	}
}

// findTSC looks where the repo keeps tsc (sdk/node_modules), then PATH.
func findTSC(t *testing.T) string {
	t.Helper()
	for _, p := range []string{
		filepath.Join("..", "..", "sdk", "node_modules", ".bin", "tsc"),
		filepath.Join("..", "..", "web", "node_modules", ".bin", "tsc"),
		filepath.Join("..", "..", "node_modules", ".bin", "tsc"),
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			abs, _ := filepath.Abs(p)
			return abs
		}
	}
	if p, err := exec.LookPath("tsc"); err == nil {
		return p
	}
	return ""
}

// The typings registry names every module the sandbox builds in: a module
// added to one without the other is a build that typechecks and fails at
// load, or the reverse. arbor:http is the node's (the root registers it
// with the node's configuration), so the whole set is pinned at the root
// (TestHostModulesMatchTheTypings in the arbor package).
func TestHostModulesMatchTheSandbox(t *testing.T) {
	for _, name := range script.NewModules().Names() {
		assert.Contains(t, tsgen.HostModuleNames(), name)
	}
}
