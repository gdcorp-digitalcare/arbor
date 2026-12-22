package a2a

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// CardInput is what an exposed root's card is derived from: the manifest
// of the revision the ingress routes the root to (its describe, its
// exposed entry's annotations, its typed reply), the ingress, the root,
// that revision's release version and the node's base URL.
type CardInput struct {
	Manifest domain.Manifest
	Ingress  string
	Root     string
	Version  string
	BaseURL  string
}

// The annotations the card reads (docs/2026-11-07-design-a2a.md §3).
const (
	AnnotationSkills           = "a2a.skills"
	AnnotationProvider         = "a2a.provider"
	AnnotationDocumentationURL = "a2a.documentationUrl"
	AnnotationIconURL          = "a2a.iconUrl"
)

// BearerScheme names the card's one security scheme.
const BearerScheme = "bearer"

// RootPath is the path of a root under an ingress, the card's and the
// endpoint's parent.
func RootPath(app, ingress, root string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/ingress/" + url.PathEscape(ingress) + "/roots/" + url.PathEscape(root)
}

// Card is the AgentCard of an A2A agent's context root (docs/2026-11-07-design-a2a.md
// §3): named and described by the context root's describe (else its name),
// one JSON-RPC interface under the root's path, streaming and pushes, text
// in and out (JSON out too for a typed task, and the media types of the
// artifact kinds the task root writes), the skills (Skills), a bearer token
// required, and the provider, documentation and icon from the a2a
// annotations.
func Card(in CardInput) AgentCard {
	m, root := in.Manifest, in.Root
	d := describeOf(m, root)
	name, description := nameOf(m, root, d)
	ann := map[string]json.RawMessage{}
	if e, ok := m.Exposure(root); ok && e.Annotations != nil {
		ann = e.Annotations
	}
	task := ""
	if a, ok := AgentAt(m, root); ok {
		task = a.Task
	}
	skills := ann[AnnotationSkills]
	if len(skills) == 0 {
		skills, _ = json.Marshal(Skills(m, root, task))
	}
	return AgentCard{
		Name:        name,
		Description: description,
		SupportedInterfaces: []AgentInterface{{
			URL:             strings.TrimRight(in.BaseURL, "/") + RootPath(m.App, in.Ingress, root) + "/a2a",
			ProtocolBinding: BindingJSONRPC, ProtocolVersion: ProtocolVersion,
		}},
		Provider:             ann[AnnotationProvider],
		Version:              in.Version,
		DocumentationURL:     ann[AnnotationDocumentationURL],
		Capabilities:         AgentCapabilities{Streaming: true, PushNotifications: true},
		SecuritySchemes:      map[string]SecurityScheme{BearerScheme: {HTTPAuthSecurityScheme: &HTTPAuthSecurityScheme{Scheme: "Bearer", BearerFormat: "JWT"}}},
		SecurityRequirements: []SecurityRequirement{{Schemes: map[string]StringList{BearerScheme: {List: []string{}}}}},
		DefaultInputModes:    []string{"text/plain"},
		DefaultOutputModes:   OutputModes(m, task),
		Skills:               skills,
		IconURL:              ann[AnnotationIconURL],
	}
}

func describeOf(m domain.Manifest, name string) domain.Describe {
	if def, ok := m.Agents[name]; ok && def.Describe != nil {
		return *def.Describe
	}
	return domain.Describe{}
}

// nameOf is a definition's name and description on a card: its describe's
// summary and description, else its name.
func nameOf(m domain.Manifest, root string, d domain.Describe) (string, string) {
	name := root
	if d.Summary != "" {
		name = d.Summary
	}
	description := d.Description
	if description == "" {
		description = d.Summary
	}
	if description == "" {
		description = root + ", an agent of " + m.App
	}
	return name, description
}

// skillOf is a described definition as a skill: id its name, its outputs
// JSON beside text when it declares a typed reply.
func skillOf(m domain.Manifest, name string) AgentSkill {
	d := describeOf(m, name)
	n, desc := nameOf(m, name, d)
	tags := d.Tags
	if len(tags) == 0 {
		tags = []string{m.App}
	}
	sk := AgentSkill{ID: name, Name: n, Description: desc, Tags: tags, Examples: d.Examples}
	if def, ok := m.Agents[name]; ok && def.Reply != nil {
		sk.OutputModes = []string{"text/plain", "application/json"}
	}
	return sk
}

// Skills is the card's skills (owner, 2026-11-07), merged in order: the
// task root's own describe, when it has one; every definition the task
// root may spawn (its subagent templates, and theirs) that carries a
// describe; and, when neither yields one, the one skill of the context
// root. They advertise only: a message never names one, and the task
// routes to the right subagent itself.
func Skills(m domain.Manifest, context, task string) []AgentSkill {
	var out []AgentSkill
	if task != "" {
		if def, ok := m.Agents[task]; ok && def.Describe != nil {
			out = append(out, skillOf(m, task))
		}
		seen := map[string]bool{task: true, context: true}
		queue := []string{task}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			cfg, ok, _ := domain.ModuleConfig[domain.SubagentsConfig](m.Agents[cur].Modules, domain.ModuleSubagents)
			if !ok {
				continue
			}
			for _, t := range cfg.Templates {
				if seen[t.Template] {
					continue
				}
				seen[t.Template] = true
				queue = append(queue, t.Template)
				if def, ok := m.Agents[t.Template]; ok && def.Describe != nil {
					out = append(out, skillOf(m, t.Template))
				}
			}
		}
	}
	if len(out) == 0 {
		out = append(out, skillOf(m, context))
		out[0].OutputModes = nil
	}
	return out
}

// OutputModes is the card's defaultOutputModes: text, JSON when the task
// root declares a typed reply, and the media type of each artifact kind
// it writes (a structured kind's JSON, a text kind's mime, text/markdown
// by default).
func OutputModes(m domain.Manifest, task string) []string {
	out := []string{"text/plain"}
	add := func(mt string) {
		if mt != "" && !slices.Contains(out, mt) {
			out = append(out, mt)
		}
	}
	def, ok := m.Agents[task]
	if !ok {
		return out
	}
	if def.Reply != nil {
		add("application/json")
	}
	var mod struct {
		Write []string `json:"write"`
	}
	if raw, ok := def.Modules["artifacts"]; ok && json.Unmarshal(raw, &mod) == nil && len(mod.Write) > 0 {
		var decl struct {
			Kinds map[string]struct {
				Schema json.RawMessage `json:"schema"`
				Mime   string          `json:"mime"`
			} `json:"kinds"`
		}
		_ = json.Unmarshal(m.Uses["artifacts"], &decl)
		for _, k := range mod.Write {
			kd := decl.Kinds[k]
			switch {
			case len(kd.Schema) > 0:
				add("application/json")
			case kd.Mime != "":
				add(kd.Mime)
			default:
				add("text/markdown")
			}
		}
	}
	return out
}
