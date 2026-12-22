package catalog

import (
	"fmt"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// DeclarationDiff is what changed in what a bundle declares between two
// releases (model.md §6 "Builds, releases, revisions": "the hint is the
// declaration diff"): the operator's change list when a revision moves an
// app from one release to another. There is no second channel for a
// developer's hint; the manifests are the list.
//
// Every section but Prompts, Describe and Annotations is part of the contract (domain.ContractOf,
// docs/2026-10-10-design-application.md §4): ContractChanged says whether any of them
// differs, and the diff is the detail of conflict.contract_changed.
type DeclarationDiff struct {
	Vars    DeclSection `json:"vars"`
	Inputs  DeclSection `json:"inputs"`
	Labels  DeclSection `json:"labels"`
	Roles   DeclSection `json:"roles"` // the participant roles
	Imports DeclSection `json:"imports"`
	Prompts DeclSection `json:"prompts"`
	Models  DeclSection `json:"models"`
	Roots   DeclSection `json:"roots"`
	// Exposed is the roots the session declaration exposes, each
	// described by its place in the list and the signals its clients are
	// shown.
	Exposed DeclSection `json:"exposed"`
	// Peers is the peer edges, "<from> -> <to>".
	Peers DeclSection `json:"peers"`
	// Partition is the partition input (at most one item).
	Partition DeclSection `json:"partition"`
	// Kinds is uses.artifacts' kinds, each described by its declaration.
	Kinds DeclSection `json:"kinds"`
	// ClientTools is the client tools, "<definition>.<tool>", each
	// described by its description and parameters.
	ClientTools DeclSection `json:"client_tools"`
	// ClientEvents is each definition's clientEvents subscription.
	ClientEvents DeclSection `json:"client_events"`
	// HTTP is the outbound endpoints and their methods.
	HTTP DeclSection `json:"http"`
	// Replies is each typed reply's schema, by definition, described by
	// its canonical JSON.
	Replies DeclSection `json:"replies"`
	// Describe is each definition's describe (domain.Describe), described
	// by its JSON; Annotations each exposed root's annotations,
	// "<root>.<key>", described by the value's canonical JSON. Neither is
	// part of the contract: they document the app.
	Describe    DeclSection `json:"describe"`
	Annotations DeclSection `json:"annotations"`
}

// DeclSection is one kind of declaration: what was added, removed, or
// declared differently, each sorted by name. The lists are never nil.
type DeclSection struct {
	Added   []DeclItem   `json:"added"`
	Removed []DeclItem   `json:"removed"`
	Changed []DeclChange `json:"changed"`
}

// DeclItem is one declaration: its name (a prompt's is "<source>:<id>"), a
// short description ("string, required"), and whether settings must
// satisfy it (a required var, an import needing a grant, a store prompt, an
// audience or role to admit).
type DeclItem struct {
	Name          string `json:"name"`
	Desc          string `json:"desc"`
	NeedsSettings bool   `json:"needs_settings"`
}

// DeclChange is one declaration present in both releases and described
// differently; NeedsSettings is the new declaration's.
type DeclChange struct {
	Name          string `json:"name"`
	From          string `json:"from"`
	To            string `json:"to"`
	NeedsSettings bool   `json:"needs_settings"`
}

// Empty reports whether nothing differs.
func (d DeclarationDiff) Empty() bool {
	return d.Prompts.empty() && d.Describe.empty() && d.Annotations.empty() && !d.ContractChanged()
}

// ContractChanged reports whether a section of the contract differs (every
// section but Prompts, Describe and Annotations).
func (d DeclarationDiff) ContractChanged() bool {
	for _, s := range []DeclSection{d.Vars, d.Inputs, d.Labels, d.Roles, d.Imports, d.Models, d.Roots, d.Exposed,
		d.Peers, d.Partition, d.Kinds, d.ClientTools, d.ClientEvents, d.HTTP, d.Replies} {
		if !s.empty() {
			return true
		}
	}
	return false
}

func (s DeclSection) empty() bool { return len(s.Added)+len(s.Removed)+len(s.Changed) == 0 }

// declared is one declaration's description and whether settings must
// satisfy it.
type declared struct {
	desc  string
	needs bool
}

// DiffDeclarations compares what from and to declare. A zero from (no
// release before) makes every declaration of to an addition.
func DiffDeclarations(from, to domain.Manifest) DeclarationDiff {
	fc, tc := domain.ContractOf(from), domain.ContractOf(to)
	return DeclarationDiff{
		Peers:        diffDecls(peerDecls(from), peerDecls(to)),
		Partition:    diffDecls(partitionDecls(from), partitionDecls(to)),
		Kinds:        diffDecls(rawDecls(fc.Kinds), rawDecls(tc.Kinds)),
		ClientTools:  diffDecls(clientToolDecls(fc), clientToolDecls(tc)),
		ClientEvents: diffDecls(rawDecls(fc.ClientEvents), rawDecls(tc.ClientEvents)),
		HTTP:         diffDecls(httpDecls(fc), httpDecls(tc)),
		Replies:      diffDecls(rawDecls(fc.Replies), rawDecls(tc.Replies)),
		Vars:         diffDecls(varDecls(from.Vars), varDecls(to.Vars)),
		Inputs:       diffDecls(specDecls(from.Inputs, false), specDecls(to.Inputs, false)),
		Labels:       diffDecls(specDecls(from.Labels, false), specDecls(to.Labels, false)),
		Roles:        diffDecls(roleDecls(from), roleDecls(to)),
		Imports:      diffDecls(importDecls(from), importDecls(to)),
		Prompts:      diffDecls(promptDecls(from), promptDecls(to)),
		Models:       diffDecls(modelRoleDecls(from), modelRoleDecls(to)),
		Roots:        diffDecls(rootDecls(from), rootDecls(to)),
		Exposed:      diffDecls(exposedDecls(fc), exposedDecls(tc)),
		Describe:     diffDecls(describeDecls(from), describeDecls(to)),
		Annotations:  diffDecls(annotationDecls(from), annotationDecls(to)),
	}
}

func diffDecls(from, to map[string]declared) DeclSection {
	out := DeclSection{Added: []DeclItem{}, Removed: []DeclItem{}, Changed: []DeclChange{}}
	for _, k := range sortedKeys(to) {
		t := to[k]
		f, ok := from[k]
		switch {
		case !ok:
			out.Added = append(out.Added, DeclItem{Name: k, Desc: t.desc, NeedsSettings: t.needs})
		case f.desc != t.desc:
			out.Changed = append(out.Changed, DeclChange{Name: k, From: f.desc, To: t.desc, NeedsSettings: t.needs})
		}
	}
	for _, k := range sortedKeys(from) {
		if _, ok := to[k]; !ok {
			out.Removed = append(out.Removed, DeclItem{Name: k, Desc: from[k].desc})
		}
	}
	return out
}

// varDecls describes vars: required (no default: the operator's settings
// must supply it) or the default.
func varDecls(specs map[string]domain.LabelSpec) map[string]declared {
	out := map[string]declared{}
	for k, s := range specs {
		required := s.VarRequired()
		s.Required = required
		d := specDecls(map[string]domain.LabelSpec{k: s}, true)[k]
		if !required {
			d.desc += fmt.Sprintf(", default %q", *s.Default)
		}
		out[k] = d
	}
	return out
}

// modelRoleDecls describes model roles; settings never must map one.
func modelRoleDecls(m domain.Manifest) map[string]declared {
	out := map[string]declared{}
	for name, r := range m.Models {
		desc := "model role"
		if r.Default != "" {
			desc += ", falls back to " + r.Default
		}
		out[name] = declared{desc: desc}
	}
	return out
}

// specDecls describes vars, inputs or labels; requiredNeedsSettings marks a
// required one as the operator's (vars: settings supply them; inputs come
// from the caller, labels from the session).
func specDecls(specs map[string]domain.LabelSpec, requiredNeedsSettings bool) map[string]declared {
	out := map[string]declared{}
	for k, s := range specs {
		parts := []string{s.Type}
		if s.Required {
			parts = append(parts, "required")
		}
		if s.Mutable {
			parts = append(parts, "mutable")
		}
		if len(s.Enum) > 0 {
			parts = append(parts, "one of "+strings.Join(s.Enum, "|"))
		}
		if s.Pattern != "" {
			parts = append(parts, "pattern "+s.Pattern)
		}
		if s.MaxLength > 0 {
			parts = append(parts, fmt.Sprintf("max %d", s.MaxLength))
		}
		out[k] = declared{desc: strings.Join(parts, ", "), needs: requiredNeedsSettings && s.Required}
	}
	return out
}

// roleDecls is the participant roles; a manifest that declares none has the
// implicit one, but only once it declares anything at all (the zero
// manifest of "no release before" declares nothing).
func roleDecls(m domain.Manifest) map[string]declared {
	out := map[string]declared{}
	if m.App == "" && len(m.Session.Roles) == 0 {
		return out
	}
	for name, r := range m.ParticipantRoles() {
		parts := []string{fmt.Sprintf("max %d", r.Max)}
		if r.Principal {
			parts = append(parts, "principal")
		}
		parts = append(parts, "join "+string(r.JoinMode()))
		if len(r.May) > 0 {
			may := append([]string(nil), r.May...)
			sort.Strings(may)
			parts = append(parts, "may "+strings.Join(may, ", "))
		}
		out[name] = declared{desc: strings.Join(parts, ", "), needs: true}
	}
	return out
}

func importDecls(m domain.Manifest) map[string]declared {
	out := map[string]declared{}
	for _, mod := range m.Imports {
		// the import is the grant: nothing for settings to give (an
		// environment may refuse it, which the requirements check names)
		out[mod] = declared{desc: "host module"}
	}
	return out
}

func promptDecls(m domain.Manifest) map[string]declared {
	out := map[string]declared{}
	for _, d := range m.PromptDecls() {
		desc := d.Source
		if d.Source == domain.PromptFromFile {
			desc = "shipped default"
		}
		if d.Ref != "" {
			desc += " @" + d.Ref
		}
		out[d.Key()] = declared{desc: desc, needs: d.Source == domain.PromptFromStore}
	}
	return out
}

func rootDecls(m domain.Manifest) map[string]declared {
	out := map[string]declared{}
	roots := append([]string(nil), m.Roots...)
	sort.Strings(roots)
	for _, r := range roots {
		desc := "root"
		// its route mode and the roles it admits, when not the default (the
		// principal role alone)
		def := m.Agents[r]
		if mode := def.InstanceMode(); mode.Instanced() {
			desc += ", instance " + string(mode)
		}
		if len(def.Participants) > 0 && !(len(def.Participants) == 1 && def.Participants[0] == m.PrincipalRole()) {
			admits := append([]string(nil), def.Participants...)
			sort.Strings(admits)
			desc += ", admits " + strings.Join(admits, ", ")
		}
		// its peer edges (model.md §2.1) are part of what it declares
		if peers := m.PeersOf(r); len(peers) > 0 {
			desc += ", may send to " + strings.Join(peers, ", ")
		}
		// and whether it may end its own session (model.md §7.5)
		if m.Agents[r].EndsSession {
			desc += ", ends its session"
		}
		out[r] = declared{desc: desc}
	}
	return out
}
