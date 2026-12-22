package loop

import (
	"context"
	"log/slog"
	"maps"
	"slices"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// A tool's model-facing name (docs/2026-10-23-design-overlay.md §3.1, tool.{name}.name;
// domain.LoopTool.ModelName): the model is shown the tool by that name and
// calls it by that name, and the loop maps the call back to the declared
// tool at the model's boundary, so everything else (the table, the
// journal, the ledger, guardrails, approvals, intercepts, a fork's record,
// a compare) speaks the declared name, the tool's identity. The ledger
// therefore records a call under the declared name: a variant renaming a
// tool changes what the model reads, never what its record says, and a
// compare of the two sides lines their calls up.

// modelNames is the table's tools shown to the model by another name:
// declared → model-facing, and its inverse; nil when none is.
type modelNames struct {
	toModel    map[string]string
	toDeclared map[string]string
}

// namesOf is the model-facing names of tools, nil when every one is shown
// by its declared name.
func namesOf(tools []domain.LoopTool) *modelNames {
	var n *modelNames
	for _, t := range tools {
		if t.ModelName == "" || t.ModelName == t.Name {
			continue
		}
		if n == nil {
			n = &modelNames{toModel: map[string]string{}, toDeclared: map[string]string{}}
		}
		n.toModel[t.Name] = t.ModelName
		n.toDeclared[t.ModelName] = t.Name
	}
	return n
}

// request is req as the model must see it: its tools, and the calls and
// results in its history, under their model-facing names. req is not
// changed.
func (n *modelNames) request(req model.Request) model.Request {
	if n == nil {
		return req
	}
	if len(req.Tools) > 0 {
		tools := slices.Clone(req.Tools)
		for i := range tools {
			if as, ok := n.toModel[tools[i].Name]; ok {
				tools[i].Name = as
			}
		}
		req.Tools = tools
	}
	var items []domain.Item
	for i, it := range req.Items {
		if k := it.Kind(); k != domain.ItemFunctionCall && k != domain.ItemFunctionCallResult {
			continue
		}
		as, ok := n.toModel[it.Name]
		if !ok {
			continue
		}
		if items == nil {
			items = slices.Clone(req.Items)
		}
		items[i].Name = as
	}
	if items != nil {
		req.Items = items
	}
	return req
}

// response puts resp's calls back under their declared names.
func (n *modelNames) response(resp *model.Response) {
	if n == nil || resp == nil {
		return
	}
	for i := range resp.Output {
		if resp.Output[i].Kind() != domain.ItemFunctionCall {
			continue
		}
		if name, ok := n.toDeclared[resp.Output[i].Name]; ok {
			resp.Output[i].Name = name
		}
	}
}

// withholdTools drops from the table each tool the agent's entry in the
// session's document says it may not load (actor.<name>.tools.<tool>:
// false, SessionParams.ActorTools): it is never offered, and a call of it
// finds no tool. An audit row names each.
func (r *run) withholdTools(ctx context.Context) {
	off := pinnedParams(r.req.Turn.Session).ActorTools[domain.DefinitionName(r.agent)]
	for _, name := range slices.Sorted(maps.Keys(off)) {
		if off[name] {
			continue
		}
		if _, ok := r.tools.get(name); !ok {
			continue
		}
		r.tools.drop(name)
		r.b.audit(map[string]any{"event": "tools.withheld", "tool": name})
		r.log.DebugContext(ctx, "a tool the agent may not load is withheld", slog.String("tool", name))
	}
}
