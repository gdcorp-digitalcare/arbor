package catalog

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// CodingRequirement is what a bundle that declares uses.coding needs of
// the environment (docs/2026-11-09-design-coding-tools.md §1): a repository alias
// with a URL, or the dev node's local clone. Satisfied is whether one is
// there; Sandbox is the coding.sandbox in force (auto unless the
// environment names a strategy). Nil when the bundle does not use the module.
type CodingRequirement struct {
	Repos     []string `json:"repos"`
	Local     string   `json:"local,omitempty"`
	Sandbox   string   `json:"sandbox"`
	Satisfied bool     `json:"satisfied"`
	// Trifecta is which legs of the lethal trifecta a coding actor holds,
	// and whether a person acknowledged all three (coding.trifecta).
	Trifecta     Trifecta `json:"trifecta"`
	Acknowledged bool     `json:"trifecta_acknowledged,omitempty"`
}

// Trifecta is the three legs (docs/2026-11-09-design-coding-tools.md §3): untrusted
// content read (always: the repository), private data or credentials held
// (a coding.env or repository auth reference), a way out (a host
// coding.network.allow names, or a repository a push may reach).
type Trifecta struct {
	Untrusted bool `json:"untrusted"`
	Private   bool `json:"private"`
	Outward   bool `json:"outward"`
}

// The coding module's sandbox values the requirement reads (the module's
// own: coding.SandboxAuto, coding.SandboxNone).
const (
	codingSandboxAuto = "auto"
	codingSandboxNone = "none"
)

// codingRequirement is m's need of s's coding section, nil when m does not
// declare uses.coding. The section is the module's (AppSettings.Sections);
// the requirement reads its keys (coding.repo.<alias>.url,
// coding.workspace.local, coding.sandbox) by name, as Resolve reads a key.
func codingRequirement(m domain.Manifest, s domain.AppSettings) *CodingRequirement {
	if _, ok := m.Uses[domain.CodingModule]; !ok {
		return nil
	}
	r := &CodingRequirement{Repos: []string{}, Sandbox: codingSandboxAuto}
	keys, _ := domain.Flatten(s.Sections[domain.CodingModule])
	str := func(k string) string {
		var v string
		_ = json.Unmarshal(keys[k], &v)
		return strings.TrimSpace(v)
	}
	for k := range keys {
		segs, err := domain.SplitKey(k)
		if err == nil && len(segs) == 3 && segs[0] == "repo" && segs[2] == "url" && str(k) != "" {
			r.Repos = append(r.Repos, segs[1])
		}
	}
	sort.Strings(r.Repos)
	r.Local = str("workspace.local")
	if sb := str("sandbox"); sb != "" {
		r.Sandbox = sb
	}
	r.Satisfied = len(r.Repos) > 0 || r.Local != ""
	r.Trifecta.Untrusted = true
	for k := range keys {
		segs, err := domain.SplitKey(k)
		if err != nil || len(segs) == 0 {
			continue
		}
		v := str(k)
		switch {
		case segs[0] == "env" && len(segs) == 2 && (strings.HasPrefix(v, domain.SecretRefPrefix) || domain.IsSecretRef(v)):
			r.Trifecta.Private = true
		case segs[0] == "repo" && len(segs) == 3 && segs[2] == "auth" && v != "":
			r.Trifecta.Private = true
		case segs[0] == "network" && len(segs) >= 2 && segs[1] == "allow" && string(keys[k]) != "[]" && string(keys[k]) != "null":
			r.Trifecta.Outward = true
		}
	}
	for _, alias := range r.Repos {
		if str("repo."+alias+".push") != "none" {
			r.Trifecta.Outward = true
		}
	}
	r.Acknowledged = str("trifecta") == "acknowledged"
	return r
}

// codingMissingDetails is coding.repo required for a bundle that uses the
// module where the environment names no repository and no local clone: a
// workspace could open nothing.
func codingMissingDetails(m domain.Manifest, s domain.AppSettings) []domain.Detail {
	r := codingRequirement(m, s)
	if r == nil || r.Satisfied {
		return nil
	}
	return []domain.Detail{domain.FieldDetail("coding.repo", "required",
		"the bundle uses the coding module, and the environment names no repository: set coding.repo.<alias>.url (or coding.workspace.local on a dev node)")}
}

// codingWarnings is what an operator should see of the coding policy: the
// sandbox off.
func codingWarnings(r *CodingRequirement) []domain.Detail {
	if r == nil {
		return nil
	}
	var out []domain.Detail
	if t := r.Trifecta; t.Untrusted && t.Private && t.Outward && !r.Acknowledged {
		out = append(out, domain.FieldDetail("coding.trifecta", "trifecta",
			"a workspace reads untrusted content (the repository), holds credentials (a coding.env or repository auth reference) and can reach out (coding.network.allow, or a push): an instruction planted in the repository could send the credentials out. Not a control: a fact; set coding.trifecta: acknowledged once a person has read it"))
	}
	if r.Sandbox != codingSandboxNone {
		return out
	}
	return append(out, domain.FieldDetail("coding.sandbox", "sandbox_off",
		fmt.Sprintf("coding.sandbox is %s: a workspace's commands run without the OS sandbox; write it only for a dev box, on a node that lists none in --coding-sandbox (a command there can write the repository's git configuration, so a repository's auth is refused with it (at the settings' write, at a workspace's open and at its push): it could redirect the push or the mirror's fetch and obtain the token)", r.Sandbox)))
}
