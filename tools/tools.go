// Package tools is the node's tool registry (model.md §6): sources of tools
// composed into one, resolved against a bundle's selectors at activation.
// Every tool comes back as a domain.LoopTool with its annotations, so the
// loop's resume rule and cost accounting treat a built-in, an MCP server's
// tool, and a company registry's tool alike. No source is implied by a
// selector: moving a tool between sources is a settings change.
package tools

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// Source offers tools by selector. Selectors are exact names or `prefix.*`
// (and `*` for everything the source has); a selector nothing matches is
// not an error, the tool is simply not offered.
type Source interface {
	Tools(ctx context.Context, agent domain.Agent, selectors []string) ([]domain.LoopTool, error)
}

// Match says whether selector selects name (domain.MatchSelector: the loop
// matches core tools and guardrail rules the same way).
func Match(selector, name string) bool { return domain.MatchSelector(selector, name) }

// Selected says whether any selector selects name.
func Selected(selectors []string, name string) bool {
	for _, s := range selectors {
		if Match(s, name) {
			return true
		}
	}
	return false
}

// Static is a source over a fixed list: built-in extras, and tests.
type Static []domain.LoopTool

// Tools implements Source.
func (s Static) Tools(_ context.Context, _ domain.Agent, selectors []string) ([]domain.LoopTool, error) {
	var out []domain.LoopTool
	for _, t := range s {
		if Selected(selectors, t.Name) {
			out = append(out, t)
		}
	}
	return out, nil
}

// Registry composes sources into one. A later source's tool with a name an
// earlier one also offers replaces it, so a deployment layers its sources
// in order of trust: the last word wins.
type Registry struct {
	sources []Source
}

// NewRegistry composes sources in order.
func NewRegistry(sources ...Source) *Registry {
	return &Registry{sources: sources}
}

// Add appends a source.
func (r *Registry) Add(s Source) { r.sources = append(r.sources, s) }

// Tools implements Source over every source.
func (r *Registry) Tools(ctx context.Context, agent domain.Agent, selectors []string) ([]domain.LoopTool, error) {
	if len(selectors) == 0 {
		return nil, nil
	}
	var out []domain.LoopTool
	at := map[string]int{}
	for _, s := range r.sources {
		ts, err := s.Tools(ctx, agent, selectors)
		if err != nil {
			return nil, err
		}
		for _, t := range ts {
			if i, ok := at[t.Name]; ok {
				out[i] = t
				continue
			}
			at[t.Name] = len(out)
			out = append(out, t)
		}
	}
	return out, nil
}
