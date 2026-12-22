package script

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/grafana/sobek"

	"github.com/loaapp/arbor/domain"
)

// The module allow-list (docs/model.md §8 "What a module may carry"): a
// module attached to an agent (the SDK's .use(), .tool() and every agent
// method that attaches one) is a plain object the bundle builds, so what
// it may carry, and so what it may stage, is a positive list, checked by
// the SDK when the module is attached (sdk/src/modules/allow.ts, the same
// list: TestTheSDKsAllowListIsTheHosts) and by the host whenever a bundle
// loads (loadBundle: the build's evaluation and every activation), so a
// module mutated after its attach, or a bundle built against an SDK that
// did not check, is refused too. A module stages effects only through
// ctx, and ctx's effects are a positive list as well (EffectKinds): no
// path reaches the journal or the model's items.

// AllowList is what a module may carry.
type AllowList struct {
	// Keys are a module's own keys (sdk/src/types.ts Module).
	Keys []string
	// Hosts are the host capabilities a module may configure (host:
	// HostModuleName, the fixed set whose config the runtime reads).
	Hosts []string
	// Hooks are the hooks a module may bring (the hook set, Hooks).
	Hooks []string
	// ToolKeys are a tool's keys (ToolDef).
	ToolKeys []string
}

// ModuleAllowList is the list.
func ModuleAllowList() AllowList {
	return AllowList{
		Keys:     []string{"name", "config", "host", "tools", "extend", "hooks", "delivers", "refs"},
		Hosts:    []string{"wake", "wiretap", "subagents", "clientEvents", "labels", "context", "supervisor", "docs", "artifacts", "heard", "run"},
		Hooks:    []string{"boot", "beforeTurn", "afterTurn", "turn", "report", "terminate", "onModelFailure"},
		ToolKeys: []string{"name", "description", "params", "output", "before", "needsApproval", "annotations", "runsOn", "to", "timeout", "retry", "handler", "after"},
	}
}

// EffectKinds are the effects a hook or a tool handler may stage through
// ctx (the host protocol's effect, sdk/src/runtime.ts EffectKind); apply
// refuses any other kind.
func EffectKinds() []string {
	return []string{"emit", "send", "spawn", "wake", "terminate", "setState", "transition", "setLabel", "toolCost", "event", "progress", "extract",
		"hold", "callInfo", "callToken", "replay", "subscribe", "journalFirst", "heard", "close", "endSession", "inbox", "show", "summary", "withdraw"}
}

// refuseEffect is apply's refusal of a kind outside EffectKinds.
func refuseEffect(kind string) error {
	return domain.Invalid(fmt.Sprintf("unknown effect %q: a module may not stage it", kind),
		domain.Detail{Field: "effect", Code: "allow_list", Value: kind, Message: fmt.Sprintf("effect %s: a module stages only %s", kind, strings.Join(EffectKinds(), ", "))})
}

// checkModules runs over the app object: each agent's modules against the
// list, the first breach of each module as {agent, module, kind, value}.
const checkModules = `(function (app, list) {
  var out = [];
  var agents = app && app.agents;
  if (!agents || typeof agents.forEach !== 'function') return out;
  var has = function (xs, x) { return xs.indexOf(x) >= 0; };
  agents.forEach(function (a, agentName) {
    var mods = (a && a.modules) || [];
    Array.prototype.forEach.call(mods, function (m) {
      var name = String(m && m.name || '');
      var breach = function (kind, value) { out.push({ agent: String(agentName), module: name, kind: kind, value: String(value) }); };
      if (!m || typeof m !== 'object') return breach('key', typeof m);
      var keys = Object.keys(m);
      for (var i = 0; i < keys.length; i++) if (!has(list.keys, keys[i])) return breach('key', keys[i]);
      if (m.host !== undefined && !has(list.hosts, m.host)) return breach('host', m.host);
      if (m.extend !== undefined && typeof m.extend !== 'function') return breach('key', 'extend');
      if (m.hooks !== undefined) {
        if (!m.hooks || typeof m.hooks !== 'object') return breach('key', 'hooks');
        var hooks = Object.keys(m.hooks);
        for (var h = 0; h < hooks.length; h++) {
          if (!has(list.hooks, hooks[h]) || (m.hooks[hooks[h]] !== undefined && typeof m.hooks[hooks[h]] !== 'function')) return breach('hook', hooks[h]);
        }
      }
      if (m.tools !== undefined) {
        if (!Array.isArray(m.tools) && !(m.tools && typeof m.tools.length === 'number')) return breach('key', 'tools');
        for (var t = 0; t < m.tools.length; t++) {
          var tool = m.tools[t];
          if (!tool || typeof tool !== 'object') return breach('tool key', typeof tool);
          var tk = Object.keys(tool);
          for (var k = 0; k < tk.length; k++) if (!has(list.toolKeys, tk[k])) return breach('tool key', tk[k]);
        }
      }
    });
  });
  return out;
})`

// breach is one module outside the list.
type breach struct {
	Agent  string `json:"agent"`
	Module string `json:"module"`
	Kind   string `json:"kind"`
	Value  string `json:"value"`
}

// checkAllowList refuses a bundle whose agents carry a module outside
// ModuleAllowList: req.invalid, a detail per module on
// agents.<agent>.modules.<module>, naming the kind and the value.
//
// It is a courtesy to an honest bundle, an early and plain refusal, never
// the gate: it walks the app object's agents, and an object that did not
// come from bundle() (no agents) passes it. What holds is checked at each
// call: the require a bundle evaluates with resolves only the imports the
// session pinned, which are what the build saw (modules.go link,
// build/imports.go); the session's open refuses an import or a module the
// environment's capabilities refuse (catalog.CheckCapabilities);
// module.call runs only a module the session's pinned uses declare (the
// root's moduleHost.Call); a connection only one the manifest declares
// (connections.go); a tool source is asked only by the pinned definition's
// selectors (loop buildTools). The root's TestForgedBundle… tests pin it.
// check is checkModules compiled (the Loader's, once).
func checkAllowList(ctx context.Context, vm *sobek.Runtime, check *sobek.Program, appObj *sobek.Object) error {
	var raw json.RawMessage
	err := guard(ctx, vm, func() error {
		fnVal, err := vm.RunProgram(check)
		if err != nil {
			return err
		}
		fn, ok := sobek.AssertFunction(fnVal)
		if !ok {
			return fmt.Errorf("the allow-list check is not a function")
		}
		l := ModuleAllowList()
		v, err := fn(sobek.Undefined(), appObj, vm.ToValue(map[string]any{"keys": l.Keys, "hosts": l.Hosts, "hooks": l.Hooks, "toolKeys": l.ToolKeys}))
		if err != nil {
			return err
		}
		raw, err = stringify(vm, v)
		return err
	})
	if err != nil {
		return fmt.Errorf("script: check the modules: %w", jsErr(err))
	}
	var bs []breach
	if err := json.Unmarshal(raw, &bs); err != nil {
		return fmt.Errorf("script: check the modules: %w", err)
	}
	if len(bs) == 0 {
		return nil
	}
	l := ModuleAllowList()
	details := make([]domain.Detail, 0, len(bs))
	for _, b := range bs {
		allowed := map[string][]string{"key": l.Keys, "host": l.Hosts, "hook": l.Hooks, "tool key": l.ToolKeys}[b.Kind]
		details = append(details, domain.Detail{Field: "agents." + b.Agent + ".modules." + b.Module, Code: "allow_list", Value: b.Value,
			Message: fmt.Sprintf("module %q of agent %q carries %s %s, outside the allow-list (%s)", b.Module, b.Agent, b.Kind, b.Value, strings.Join(allowed, ", "))})
	}
	first := bs[0]
	return domain.Invalid(fmt.Sprintf("module %q of agent %q carries %s %q, which a module may not", first.Module, first.Agent, first.Kind, first.Value), details...)
}
