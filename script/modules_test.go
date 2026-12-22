package script_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/grafana/sobek"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
)

// requireBundle is what esbuild emits for a bundle importing arbor:*
// externals, by hand: the modules are required once while the bundle
// evaluates (esbuild's __require reads the require global at that moment),
// and body runs on each turn with `mods`, `emit`, and `call` in scope. Its
// result is emitted as a status event. A module may be given as
// "alias=name" to require it under another key.
func requireBundle(body string, modules ...string) string {
	var reqs []string
	for _, m := range modules {
		alias, name, ok := strings.Cut(m, "=")
		if !ok {
			alias, name = m, m
		}
		reqs = append(reqs, fmt.Sprintf("%q: __require(%q)", alias, name))
	}
	return `var __arbor_app = (() => {
  var __require = typeof require !== "undefined" ? require : function (x) { throw Error('Dynamic require of "' + x + '" is not supported'); };
  var mods = { ` + strings.Join(reqs, ", ") + ` };
  return { default: {
    manifest() { return {}; },
    activate(name, host) {
      const fx = (k, p) => JSON.parse(host.effect(k, JSON.stringify(p)));
      const emit = (kind, payload) => fx('emit', { kind, payload });
      const call = async (op, a) => JSON.parse(await host.call(op, JSON.stringify(a)));
      return {
        instructions: '', defaults: {}, hooks: ['beforeTurn'],
        async receive(msgs) {
          if (JSON.parse(msgs).some((m) => m.kind === 'boot' || m.kind === 'terminate')) return '{}';
          const out = await (async () => { ` + body + ` })();
          emit('probe', out);
          return '{}';
        },
        tools() { return '[]'; },
        async callTool(name) { throw new Error('no tool ' + name); },
      };
    },
  } };
})();
`
}

const moduleManifest = `{"app": "care", "entry": "m", "roots": ["m"], "session": {"exposed": ["m"]}, "agents": {"m": {"modules": {"http": {"path": "/m", "audiences": ["anonymous"]}}}}}`

// testModules is a registry with the built-ins and an arbor:test module
// exercising the module host: sync functions, bridged async ones, a key
// handle, and panics on both paths.
func testModules(t *testing.T) *script.Modules {
	t.Helper()
	mods := script.NewModules()
	require.NoError(t, mods.Register("arbor:test", func(h *script.ModuleHost) (map[string]any, error) {
		return map[string]any{
			"boom": func(sobek.FunctionCall) sobek.Value { panic(errors.New("kaboom")) },
			"later": func(sobek.FunctionCall) sobek.Value {
				return h.VM.ToValue(h.Async(func(context.Context) (any, error) { panic("async kaboom") }))
			},
			"double": func(c sobek.FunctionCall) sobek.Value {
				n := c.Argument(0).ToInteger()
				return h.VM.ToValue(h.Async(func(context.Context) (any, error) { return n * 2, nil }))
			},
			"fail": func(sobek.FunctionCall) sobek.Value {
				return h.VM.ToValue(h.Async(func(context.Context) (any, error) { return nil, errors.New("nope") }))
			},
			"key": func(sobek.FunctionCall) sobek.Value { return h.VM.ToValue(script.HMACKey(h, "jefe", []byte("Jefe"))) },
			"now": func(sobek.FunctionCall) sobek.Value {
				return h.VM.ToValue(h.Clock.Now().UTC().Format("2006-01-02T15:04:05Z"))
			},
			"log": func(c sobek.FunctionCall) sobek.Value {
				h.Log.Info(c.Argument(0).String())
				return sobek.Undefined()
			},
			"spend": func(c sobek.FunctionCall) sobek.Value {
				h.Cost(context.Background(), c.Argument(0).String(), c.Argument(1).ToInteger())
				return sobek.Undefined()
			},
		}, nil
	}))
	return mods
}

// moduleStatus loads a requireBundle over the test registry, runs one turn
// of agent m, and returns the status it emitted.
func moduleStatus(t *testing.T, f *fixture, bundle string) map[string]any {
	t.Helper()
	app, err := f.loader.Load(json.RawMessage(moduleManifest), []byte(bundle))
	require.NoError(t, err)
	f.app = app
	var m domain.Manifest
	require.NoError(t, json.Unmarshal([]byte(moduleManifest), &m))
	agent := domain.Agent{ID: "m-1", SessionID: "s1", DefinitionURN: domain.DefinitionURN("care", "m", "1"), Modules: m.Agents["m"].Modules, Status: domain.AgentRunning, State: json.RawMessage(`{}`)}
	out, err := f.step(t, agent, msg(1, domain.KindUserMsg, `{}`))
	require.NoError(t, err)
	require.Len(t, outboxOf(out), 1)
	var status map[string]any
	require.NoError(t, json.Unmarshal(outboxOf(out)[0].Payload, &status))
	return status
}

func TestModulesResolveOnceAndRequireIsGoneAfterLoad(t *testing.T) {
	f := newFixture(t, func(o *script.Options) { o.Modules = testModules(t) })
	f.imports = []string{"arbor:crypto"}
	s := moduleStatus(t, f, requireBundle(`
		const c = mods['arbor:crypto'];
		return { require: typeof require, same: c === mods['again'], sha: c.sha256('abc'), keys: Object.keys(c).sort() };
	`, "arbor:crypto", "again=arbor:crypto"))
	assert.Equal(t, "undefined", s["require"], "require exists only while the bundle links")
	assert.Equal(t, true, s["same"], "one instance per VM, as CommonJS does")
	assert.Equal(t, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", s["sha"])
	assert.Equal(t, []any{"hmacSha256", "randomUUID", "sha256"}, s["keys"])
}

func TestModuleHostFunctionsSeeTheActivation(t *testing.T) {
	f := newFixture(t, func(o *script.Options) { o.Modules = testModules(t) })
	f.imports = []string{"arbor:test"}
	s := moduleStatus(t, f, requireBundle(`
		const test = mods['arbor:test'];
		test.log('from a module');
		return { now: test.now(), doubled: await test.double(21) };
	`, "arbor:test"))
	assert.Equal(t, "2026-09-14T12:00:00Z", s["now"], "the injected clock")
	assert.Equal(t, float64(42), s["doubled"], "an async module op settles through the loop")
	assert.Contains(t, f.logs.String(), `msg="from a module"`)
	assert.Contains(t, f.logs.String(), `agent.id=m-1`, "module logs carry the agent facets")
}

func TestModulePanicsBecomeCatchableExceptionsNotCrashes(t *testing.T) {
	f := newFixture(t, func(o *script.Options) { o.Modules = testModules(t) })
	f.imports = []string{"arbor:test"}
	s := moduleStatus(t, f, requireBundle(`
		const test = mods['arbor:test'];
		const out = {};
		try { test.boom(); } catch (e) { out.sync = String(e); }
		try { await test.later(); } catch (e) { out.async = String(e); }
		try { await test.fail(); } catch (e) { out.failed = String(e); }
		return out;
	`, "arbor:test"))
	assert.Contains(t, s["sync"], "kaboom")
	assert.Contains(t, s["async"], "async kaboom")
	assert.Contains(t, s["failed"], "nope")
}

// ModuleHost.Cost (§1 "Extension cost"): an arbor:* module's own cost
// record on the step, the same path a hook's ctx.cost takes outside a tool
// call (domain.ToolMeter, on the step's meter).
func TestModuleHostCostBecomesAnExtRecordOnTheStep(t *testing.T) {
	f := newFixture(t, func(o *script.Options) { o.Modules = testModules(t) })
	f.imports = []string{"arbor:test"}
	app, err := f.loader.Load(json.RawMessage(moduleManifest), []byte(requireBundle(`
		mods['arbor:test'].spend('embedding', 250);
		return {};
	`, "arbor:test")))
	require.NoError(t, err)
	f.app = app
	var m domain.Manifest
	require.NoError(t, json.Unmarshal([]byte(moduleManifest), &m))
	agent := domain.Agent{ID: "m-1", SessionID: "s1", DefinitionURN: domain.DefinitionURN("care", "m", "1"), Modules: m.Agents["m"].Modules, Status: domain.AgentRunning, State: json.RawMessage(`{}`)}
	out, err := f.step(t, agent, msg(1, domain.KindUserMsg, `{}`))
	require.NoError(t, err)
	assert.Equal(t, domain.ToolMeter(domain.Priced(250, domain.CostReported, "")), out.Meter, "a non-model cost: the tool counters")
}

func TestUnknownModuleFailsTheActivationLoudly(t *testing.T) {
	f := newFixture(t, func(o *script.Options) { o.Modules = testModules(t) })
	app, err := f.loader.Load(json.RawMessage(moduleManifest), []byte(requireBundle(`return {}`, "arbor:ghost")))
	require.NoError(t, err, "linking happens at activation, like the rest of evaluation")
	_, err = app.Receive(context.Background(), domain.Activation{Session: f.session(), Agent: domain.Agent{ID: "m-1", SessionID: "s1", DefinitionURN: "care:m:1", Status: domain.AgentRunning}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `no such module "arbor:ghost"`)
	assert.Contains(t, err.Error(), "arbor:crypto", "the error names what is available")
}

func TestModuleRegistryValidatesNames(t *testing.T) {
	mods := script.NewModules()
	noop := func(*script.ModuleHost) (map[string]any, error) { return map[string]any{}, nil }
	assert.Error(t, mods.Register("crypto", noop), "host modules live under arbor:")
	assert.Error(t, mods.Register("arbor:", noop))
	assert.Error(t, mods.Register("arbor:has space", noop))
	assert.Error(t, mods.Register("arbor:crypto", noop), "the built-in is already there")
	require.NoError(t, mods.Register("arbor:http", noop))
	assert.Error(t, mods.Register("arbor:http", noop), "no silent replacement")
	assert.Equal(t, []string{"arbor:crypto", "arbor:http", "arbor:prompt"}, mods.Names())
}

func TestExtractManifestLinksModulesToo(t *testing.T) {
	f := newFixture(t, func(o *script.Options) { o.Modules = testModules(t) })
	manifest, err := script.ExtractManifest(context.Background(), f.loader, []byte(requireBundle(`return {}`, "arbor:crypto", "arbor:test")))
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(manifest))
}

// The import is the grant: a session resolves only the modules it pinned
// (SessionParams.Imports: every module its bundle imports), whatever the
// module; the build's manifest extraction has no session and links
// everything.
func TestModulesResolveOnlyWhatTheSessionPinned(t *testing.T) {
	f := newFixture(t, func(o *script.Options) { o.Modules = testModules(t) })
	app, err := f.loader.Load(json.RawMessage(moduleManifest), []byte(requireBundle(`return {}`, "arbor:crypto", "arbor:test")))
	require.NoError(t, err)
	_, err = app.Receive(context.Background(), domain.Activation{Session: f.session(), Agent: domain.Agent{ID: "m-1", SessionID: "s1", DefinitionURN: "care:m:1", Status: domain.AgentRunning}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "was not pinned by this session")

	f.imports = []string{"arbor:crypto"}
	_, err = app.Receive(context.Background(), domain.Activation{Session: f.session(), Agent: domain.Agent{ID: "m-1", SessionID: "s1", DefinitionURN: "care:m:1", Status: domain.AgentRunning}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "arbor:test was not pinned by this session", "the one the session did not pin does not resolve")
	s := moduleStatus(t, f, requireBundle(`return { crypto: typeof mods['arbor:crypto'].sha256 }`, "arbor:crypto"))
	assert.Equal(t, "function", s["crypto"], "pinned, it resolves")

	f.imports = []string{"arbor:test"}
	s = moduleStatus(t, f, requireBundle(`return { now: mods['arbor:test'].now() }`, "arbor:test"))
	assert.Equal(t, "2026-09-14T12:00:00Z", s["now"], "pinned, it resolves")
}
