package script

import (
	"context"
	"log/slog"
	"slices"

	"github.com/loaapp/arbor/domain"
)

// skills resolves the skills this agent may load (model.md §6 "Skills")
// for the loop: each listed skill's pinned prompt text (a declared prompt,
// so the session pinned it at creation; a settings override reads as the
// override) and its own tools, the skill-only tools the bundle handed over
// by name. A tool a skill names that is a base tool stays a base tool; one
// the bundle does not have is dropped with a warning (the linter's
// skills/unknown-tool).
func (a *activation) skills(ctx context.Context, base []Tool, skillOnly map[string]Tool) ([]domain.LoopSkill, int, error) {
	m := a.app.Manifest
	def := m.Agents[a.name]
	if len(def.Skills) == 0 {
		return nil, 0, nil
	}
	out := make([]domain.LoopSkill, 0, len(def.Skills))
	for _, s := range def.Skills {
		decl, ok := m.Skills[s.Name]
		if !ok {
			continue // ParseManifest refuses this; a skill not declared has nothing to load
		}
		text, err := resolveInstructions(decl.Prompt, a.tc.Session)
		if err != nil {
			return nil, 0, err
		}
		sk := domain.LoopSkill{Name: s.Name, Description: decl.Description, Prompt: text, Loaded: s.Loaded}
		for _, name := range decl.Tools {
			if t, ok := skillOnly[name]; ok {
				sk.Tools = append(sk.Tools, t)
				continue
			}
			if !slices.ContainsFunc(base, func(t Tool) bool { return t.Name == name }) {
				a.log.WarnContext(ctx, "a skill names a tool the bundle does not define; it is left out", slog.String("skill", s.Name), slog.String("tool", name))
			}
		}
		out = append(out, sk)
	}
	return out, def.MaxSkillsOrDefault(), nil
}
