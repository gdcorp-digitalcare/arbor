package domain

import (
	"fmt"
	"regexp"
	"sort"
)

// Model roles (model.md §6 "Builds, releases, revisions", "Model roles"): a
// bundle names the roles its agents run on (`fast`, `smart`) and never an
// endpoint or a vendor model id; settings map each role to a concrete
// ModelConfig (AppSettings.Models). A role settings leave unmapped falls
// back to its declared Default role, then to the app's model, then to the
// node's base model, so a bundle with roles still runs on a node that maps
// none ("the bundle should always work, even when wrong").

// ModelRole is one declared role.
type ModelRole struct {
	Description string `json:"description,omitempty"`
	// Default is another declared role this one falls back to when
	// settings do not map it.
	Default string `json:"default,omitempty"`
}

var modelRoleRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ValidModelRoleName reports whether name can name a model role: a
// lower-case letter, then up to 31 of a-z, 0-9, '_' or '-'.
func ValidModelRoleName(name string) bool { return modelRoleRE.MatchString(name) }

// Where an unmapped role's agents run (ModelRoleRequirement.FallsBackTo)
// when no role down its default chain is mapped.
const (
	ModelFallbackApp  = "settings.model"
	ModelFallbackNode = "node"
)

// modelRoleDetails validates a manifest's roles: names, a default that
// names another declared role, no cycle through defaults.
func modelRoleDetails(roles map[string]ModelRole) []Detail {
	var details []Detail
	for _, name := range sortedKeys(roles) {
		f := "models." + name
		if !ValidModelRoleName(name) {
			details = append(details, FieldDetail(f, "format", fmt.Sprintf("model role %q: a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-'", name)))
			continue
		}
		d := roles[name].Default
		if d == "" {
			continue
		}
		if _, ok := roles[d]; !ok || d == name {
			details = append(details, FieldDetail(f+".default", "unknown_model_role", fmt.Sprintf("model role %q falls back to %q, which is not another declared role", name, d)))
			continue
		}
		seen := map[string]bool{name: true}
		for cur := d; cur != ""; cur = roles[cur].Default {
			if seen[cur] {
				details = append(details, FieldDetail(f+".default", "cycle", fmt.Sprintf("model role %q falls back in a cycle through %q", name, cur)))
				break
			}
			seen[cur] = true
		}
	}
	return details
}

// RoleChain is role followed by the roles its defaults fall back to, in
// order, stopping before a repeat or an undeclared role.
func (m Manifest) RoleChain(role string) []string {
	var out []string
	seen := map[string]bool{}
	for cur := role; cur != "" && !seen[cur]; cur = m.Models[cur].Default {
		if _, ok := m.Models[cur]; !ok && cur != role {
			break
		}
		seen[cur] = true
		out = append(out, cur)
	}
	return out
}

// ModelForRole is the settings' config for a role: the first role down its
// chain (RoleChain) that settings map, and the role that mapped it; ok is
// false when none does (the agent runs on the app's model, else the node's).
func (s AppSettings) ModelForRole(m Manifest, role string) (cfg ModelConfig, via string, ok bool) {
	for _, r := range m.RoleChain(role) {
		if c, mapped := s.Models[r]; mapped {
			return c, r, true
		}
	}
	return ModelConfig{}, "", false
}

// AgentsOnRole lists, sorted, the agents that name role as their model.
func (m Manifest) AgentsOnRole(role string) []string {
	var out []string
	for name, def := range m.Agents {
		if def.Model == role {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// modelRoleSettingsDetails validates settings.models: role names and each
// config (ModelConfig.Validate). Whether the release declares the role is
// a warning at publish (CheckRevision), not a shape error.
func modelRoleSettingsDetails(models map[string]ModelConfig, apis []string) []Detail {
	var details []Detail
	for _, role := range sortedKeys(models) {
		if !ValidModelRoleName(role) {
			details = append(details, FieldDetail("model."+role, "format", fmt.Sprintf("model role %q: a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-'", role)))
			continue
		}
		details = append(details, modelConfigDetails("model."+role, models[role], apis)...)
	}
	return details
}
