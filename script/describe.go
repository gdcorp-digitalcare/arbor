package script

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/grafana/sobek"
)

// ModuleInfo is one module attached to an agent as the SDK holds it: its
// name, the host capability it configures (empty for a plain module), and
// the tools it gives the model. The manifest carries a module's name and
// config only; the build's linter reads the rest from here.
type ModuleInfo struct {
	Name  string     `json:"name"`
	Host  string     `json:"host,omitempty"`
	Tools []ToolInfo `json:"tools,omitempty"`
}

// ToolInfo is one tool a module offers: what the model reads, for a client
// tool (clientTool()) where it runs, its addressee and the names of its
// parameters (the linter checks a per-call addressee's argument), and the
// role its declared approval is addressed to (needsApproval: { to: { role
// } }; the linter checks the bundle declares it).
type ToolInfo struct {
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	RunsOn       string          `json:"runs_on,omitempty"`
	To           json.RawMessage `json:"to,omitempty"`
	Params       []string        `json:"params,omitempty"`
	ApprovalRole string          `json:"approval_role,omitempty"`
}

// describeAgents runs over the app object: every definition in the bundle's
// agents map, its modules in attach order, each module's tools.
const describeAgents = `(function (app) {
  var out = {};
  var agents = app && app.agents;
  if (!agents || typeof agents.forEach !== 'function') return out;
  agents.forEach(function (a, name) {
    var mods = (a && a.modules) || [];
    out[name] = Array.prototype.map.call(mods, function (m) {
      var tools = (m && m.tools) || [];
      return {
        name: String(m && m.name || ''),
        host: typeof m.host === 'string' ? m.host : undefined,
        tools: tools.length ? Array.prototype.map.call(tools, function (t) {
          var info = { name: String(t && t.name || ''), description: typeof t.description === 'string' ? t.description : undefined };
          var na = t && t.needsApproval;
          if (na && typeof na === 'object' && na.to && typeof na.to === 'object' && typeof na.to.role === 'string') info.approval_role = na.to.role;
          if (t && t.runsOn === 'client') {
            info.runs_on = 'client';
            if (t.to !== undefined) info.to = t.to;
            var props = t.params && t.params.properties;
            info.params = props && typeof props === 'object' ? Object.keys(props) : [];
          }
          return info;
        }) : undefined,
      };
    });
  });
  return out;
})`

// DescribeAgents evaluates a bundle and returns, per agent name, the modules
// the SDK attached and the tools they offer. A bundle that has no agents map
// (one not built with bundle()) describes as empty. The build step uses it;
// the runtime never does.
func DescribeAgents(ctx context.Context, l *Loader, artifact []byte) (map[string][]ModuleInfo, error) {
	prg, err := sobek.Compile("bundle.js", string(artifact), true)
	if err != nil {
		return nil, fmt.Errorf("script: compile bundle: %w", err)
	}
	app := &App{loader: l, program: prg}
	vm := l.newRuntime()
	appObj, err := app.loadBundle(ctx, vm, l.loadHost(vm), nil)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	err = guard(ctx, vm, func() error {
		fnVal, err := vm.RunString(describeAgents)
		if err != nil {
			return err
		}
		fn, ok := sobek.AssertFunction(fnVal)
		if !ok {
			return fmt.Errorf("describe is not a function")
		}
		v, err := fn(sobek.Undefined(), appObj)
		if err != nil {
			return err
		}
		raw, err = stringify(vm, v)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("script: describe agents: %w", jsErr(err))
	}
	out := map[string][]ModuleInfo{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("script: describe agents: %w", err)
	}
	for k, v := range out {
		if v == nil {
			out[k] = []ModuleInfo{}
		}
	}
	return out, nil
}

// ModuleNames lists the host modules (arbor:*) bundles loaded by l may
// import: the built-ins and whatever else was registered.
func (l *Loader) ModuleNames() []string { return l.opts.Modules.Names() }

// describeSkills runs over the app object: every skill the bundle holds
// (Bundle.skills) and the tools it carries.
const describeSkills = `(function (app) {
  var out = {};
  var skills = app && app.skills;
  if (!skills || typeof skills.forEach !== 'function') return out;
  skills.forEach(function (s, name) {
    var tools = (s && s.tools) || [];
    out[name] = Array.prototype.map.call(tools, function (t) {
      return { name: String(t && t.name || ''), description: typeof t.description === 'string' ? t.description : undefined };
    });
  });
  return out;
})`

// DescribeSkills evaluates a bundle and returns, per skill name, the tools
// the skill carries (model.md §6 "Skills"). A bundle with no skills map (one
// not built with bundle(), or an SDK without skills) describes as empty.
// The build's linter uses it; the runtime never does.
func DescribeSkills(ctx context.Context, l *Loader, artifact []byte) (map[string][]ToolInfo, error) {
	prg, err := sobek.Compile("bundle.js", string(artifact), true)
	if err != nil {
		return nil, fmt.Errorf("script: compile bundle: %w", err)
	}
	app := &App{loader: l, program: prg}
	vm := l.newRuntime()
	appObj, err := app.loadBundle(ctx, vm, l.loadHost(vm), nil)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	err = guard(ctx, vm, func() error {
		fnVal, err := vm.RunString(describeSkills)
		if err != nil {
			return err
		}
		fn, ok := sobek.AssertFunction(fnVal)
		if !ok {
			return fmt.Errorf("describe is not a function")
		}
		v, err := fn(sobek.Undefined(), appObj)
		if err != nil {
			return err
		}
		raw, err = stringify(vm, v)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("script: describe skills: %w", jsErr(err))
	}
	out := map[string][]ToolInfo{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("script: describe skills: %w", err)
	}
	return out, nil
}
