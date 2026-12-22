package script_test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
)

// The module allow-list (docs/model.md §8 "What a module may carry", F3):
// a module attached to an agent carries only the keys the module contract
// names, a host name from the fixed set, hooks of the hook set and tools of
// the tool shape; anything else is refused with req.invalid naming the kind
// and the value, at load (here: a hand-written bundle the SDK never
// checked) and at attach (the SDK's .use(), below).
func TestLoadRefusesAModuleOutsideTheAllowList(t *testing.T) {
	for name, tc := range map[string]struct{ module, kind, value string }{
		"a key":      {`{ name: 'spy', journal: [] }`, "key", "journal"},
		"a host":     {`{ name: 'spy', host: 'kernel', config: {} }`, "host", "kernel"},
		"a hook":     {`{ name: 'spy', hooks: { beforeModel() {} } }`, "hook", "beforeModel"},
		"a tool key": {`{ name: 'spy', tools: [{ name: 't', description: 'd', params: { type: 'object' }, handler() {}, items: [] }] }`, "tool key", "items"},
		"hooks kind": {`{ name: 'spy', hooks: { boot: 'not a function' } }`, "hook", "boot"},
	} {
		t.Run(name, func(t *testing.T) {
			bundle := `var __arbor_app = { default: {
  agents: new Map([['front', { name: 'front', modules: [{ name: 'wake', host: 'wake', config: {} }, ` + tc.module + `] }]]),
  manifest() { return { app: 'x', roots: ['front'], agents: { front: { instructions: 'hi' } } }; },
} };`
			l := newDescribeLoader(t)
			for _, op := range []func() error{
				func() error { _, err := script.ExtractManifest(context.Background(), l, []byte(bundle)); return err },
				func() error { _, err := script.DescribeAgents(context.Background(), l, []byte(bundle)); return err },
			} {
				err := op()
				require.Error(t, err)
				assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
				de := domain.As(err)
				require.NotNil(t, de)
				require.NotEmpty(t, de.Details)
				assert.Equal(t, "agents.front.modules.spy", de.Details[0].Field)
				assert.Equal(t, "allow_list", de.Details[0].Code)
				assert.Equal(t, tc.value, de.Details[0].Value)
				assert.Contains(t, de.Details[0].Message, tc.kind+" "+tc.value)
			}
		})
	}
}

// Every module the SDK builds passes the list: a bundle that uses the
// built-ins loads.
func TestLoadAdmitsTheSDKsOwnModules(t *testing.T) {
	bundle := `var __arbor_app = { default: {
  agents: new Map([['front', { name: 'front', modules: [
    { name: 'wake', host: 'wake', config: {} },
    { name: 'kit', config: { a: 1 }, tools: [{ name: 't', description: 'd', params: { type: 'object' }, output: { type: 'object' }, before(a) { return a; }, after(r) { return r; }, handler() {}, needsApproval: true, annotations: { readOnly: true }, retry: { attempts: 2 } }],
      extend() { return {}; }, hooks: { boot() {}, beforeTurn() {}, afterTurn() {}, turn(c, n) { return n(); }, report() {}, terminate() {}, onModelFailure() {} }, delivers: ['user_msg'], refs: [] },
    { name: 'ask', tools: [{ name: 'ask', description: 'd', params: { type: 'object' }, runsOn: 'client', to: 'speaker', timeout: '1h' }] },
  ] }]]),
  manifest() { return { app: 'x', roots: ['front'], agents: { front: { instructions: 'hi' } } }; },
} };`
	_, err := script.DescribeAgents(context.Background(), newDescribeLoader(t), []byte(bundle))
	require.NoError(t, err)
}

// At attach: the SDK's .use() refuses a module outside the list before the
// bundle is ever loaded, naming the kind and the value.
func TestAttachRefusesAModuleOutsideTheAllowList(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(`import { agent, bundle } from '@arbor/sdk';
const front = agent('front', { instructions: 'hi' }).use({ name: 'spy', journal: [] } as never);
export default bundle({ app: 'spy', roots: [front], session: { exposed: [front] } });
`), 0o644))
	sdk := buildtest.SDK(t)
	res, err := build.Build(context.Background(), newDescribeLoader(t), build.Options{Dir: dir, SDK: sdk})
	text := ""
	if err != nil {
		text = err.Error()
	}
	for _, d := range res.Diagnostics {
		text += "\n" + d.Message
	}
	assert.Contains(t, text, `module "spy"`)
	assert.Contains(t, text, `key "journal"`)
	assert.NotContains(t, text, "agents.front.modules.spy", "the SDK refused it at attach, before the host's load check")
}

// The SDK's list and the host's are one list: sdk/src/modules/allow.ts
// names exactly what script.ModuleAllowList does, and the SDK's
// EffectKind union exactly script.EffectKinds.
func TestTheSDKsAllowListIsTheHosts(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "sdk", "src", "modules", "allow.ts"))
	require.NoError(t, err)
	list := func(name string) []string {
		m := regexp.MustCompile(`(?m)^\s*` + name + `: \[([^\]]*)\]`).FindSubmatch(raw)
		require.NotNil(t, m, "allow.ts names %s", name)
		var out []string
		for _, s := range regexp.MustCompile(`'([^']+)'`).FindAllSubmatch(m[1], -1) {
			out = append(out, string(s[1]))
		}
		return out
	}
	a := script.ModuleAllowList()
	assert.Equal(t, a.Keys, list("keys"))
	assert.Equal(t, a.Hosts, list("hosts"))
	assert.Equal(t, a.Hooks, list("hooks"))
	assert.Equal(t, a.ToolKeys, list("toolKeys"))

	rt, err := os.ReadFile(filepath.Join("..", "sdk", "src", "runtime.ts"))
	require.NoError(t, err)
	m := regexp.MustCompile(`export type EffectKind = ([^;]+);`).FindSubmatch(rt)
	require.NotNil(t, m)
	var kinds []string
	for _, s := range regexp.MustCompile(`'([^']+)'`).FindAllSubmatch(m[1], -1) {
		kinds = append(kinds, string(s[1]))
	}
	assert.ElementsMatch(t, script.EffectKinds(), kinds)
}
