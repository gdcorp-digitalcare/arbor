package arbor

import (
	"context"
	"encoding/json"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/usecase"
)

// sheetTools is usecase.SheetTools over the script host and the module
// registry: what the capability sheet lists of an agent's tools beyond its
// manifest (docs/2026-10-07-design-drafter.md §2). A bundle's own tools are read from
// its code the way the build's linter reads them (script.DescribeAgents,
// script.DescribeSkills); a module's are what it offers the agent under the
// declaration (module.Capability.Tools for that agent, in no session).
type sheetTools struct {
	loader *script.Loader
	reg    *module.Registry
}

// BundleTools evaluates the bundle once for its agents' tools and once for
// its skills'.
func (s sheetTools) BundleTools(ctx context.Context, artifact []byte) (usecase.BundleTools, error) {
	out := usecase.BundleTools{Agents: map[string][]usecase.SheetTool{}, Skills: map[string][]usecase.SheetTool{}}
	agents, err := script.DescribeAgents(ctx, s.loader, artifact)
	if err != nil {
		return out, err
	}
	for name, mods := range agents {
		seen := map[string]bool{}
		for _, m := range mods {
			for _, t := range m.Tools {
				if t.Name == "" || seen[t.Name] {
					continue
				}
				seen[t.Name] = true
				out.Agents[name] = append(out.Agents[name], usecase.SheetTool{Name: t.Name, Description: t.Description, Client: t.RunsOn == "client"})
			}
		}
	}
	skills, err := script.DescribeSkills(ctx, s.loader, artifact)
	if err != nil {
		return out, nil // the agents' tools stand; a bundle without skills describes none
	}
	for name, tools := range skills {
		for _, t := range tools {
			if t.Name != "" {
				out.Skills[name] = append(out.Skills[name], usecase.SheetTool{Name: t.Name, Description: t.Description})
			}
		}
	}
	return out, nil
}

// ModuleTools is the tools module name offers agent under decl; none when
// the node has no such module (a release published on another node) or the
// module refuses the declaration.
func (s sheetTools) ModuleTools(_ context.Context, app, name string, decl json.RawMessage, agent string, def domain.AgentDef) ([]usecase.SheetTool, error) {
	m, ok := s.reg.Get(name)
	if !ok {
		return nil, nil
	}
	if len(decl) == 0 {
		decl = json.RawMessage(`null`)
	}
	declared, err := m.Declare(decl)
	if err != nil {
		return nil, nil
	}
	scope := module.ActorScope{Session: module.SessionRef{App: app}, Definition: agent, Kind: def.DefinitionKind(), Modules: def.Modules}
	var out []usecase.SheetTool
	for _, t := range m.For(scope, declared).Tools() {
		out = append(out, usecase.SheetTool{Name: t.Name, Description: t.Description})
	}
	return out, nil
}
