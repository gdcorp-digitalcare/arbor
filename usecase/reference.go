package usecase

import (
	"strings"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The configuration reference: every field of an app's configuration with
// its description, type, example and default, grouped as the console's
// Configuration page grouped it (docs/2026-10-07-design-drafter.md §2). It is generated
// from catalog.SettingsSchema, the tree the JSON Schema is generated from too,
// so the hover text in the editor, the reference page and what an agent on the
// console module reads are the same words. No dependencies and no store: it describes the
// node's build, not an app.

// ReferenceField is one field of the configuration. Path is the tree's own
// ("schedule.*.overlap", "model.*.api_key"); Type is the tree's vocabulary
// (string, integer, boolean, duration, enum, list, map, object), a credential
// reading "string" with Secret set. Scopes is the levels the field may be set
// at (SettingsWalk.KeyPolicy: env, app, actor, session) and Live whether a session
// reads it live instead of pinning it, both from the arbor tags. Home is
// where the field may live (catalog.SettingsHome: any, or environment for
// what a deploy's defaults may not carry, the scopes without app), a field
// under an environment-only one included.
type ReferenceField struct {
	Path        string   `json:"path"`
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	Description string   `json:"description"`
	Example     string   `json:"example"`
	Default     string   `json:"default"`
	Secret      bool     `json:"secret"`
	Scopes      []string `json:"scopes"`
	Live        bool     `json:"live"`
	Home        string   `json:"home"`
	Enum        []string `json:"enum,omitempty"`
}

// ReferenceSection is one top-level key of the configuration and everything
// under it.
type ReferenceSection struct {
	Key      string           `json:"key"`
	Title    string           `json:"title"`
	Sentence string           `json:"sentence"`
	Fields   []ReferenceField `json:"fields"`
}

// ReferenceGroup is a heading over sections.
type ReferenceGroup struct {
	Title    string             `json:"title"`
	Sections []ReferenceSection `json:"sections"`
}

// ConfigurationReferenceDoc is the whole reference.
type ConfigurationReferenceDoc struct {
	Groups []ReferenceGroup `json:"groups"`
}

// ConfigurationReference builds the reference (a query that reads nothing).
type ConfigurationReference struct {
	// Settings is the configuration's walk, the components' sections
	// composed in (nil: the kernel's alone).
	Settings *domain.SettingsWalk
}

// referenceGroups are the headings and their sections, in order, each
// section a key of the configuration (docs/2026-10-23-design-overlay.md §3.1): a
// top-level container, or one of the app object's (app.budget). A key the
// schema adds that no group names is shown under "More", never dropped.
var referenceGroups = []struct {
	title string
	keys  []string
}{
	{"Access", []string{"role", "capability", "http", "coding"}},
	{"Behavior", []string{"var", "app.model", "model", "prompt", "tool", "actor", "app.guardrails", "app.supervisor", "app.loop", "app.tools", "schedule"}},
	{"Limits and ends", []string{"app.budget", "app.caps", "app.steps", "app.lifetime", "app.retention", "app.artifacts"}},
}

// referenceTitles are the sections whose title is not their key's last
// segment, capitalized.
var referenceTitles = map[string]string{
	"role": "Roles", "capability": "Capabilities", "http": "Outbound HTTP",
	"var": "Vars", "app.model": "Model", "model": "Model roles", "prompt": "Prompts", "tool": "Tool text",
	"actor": "Actors", "schedule": "Schedules",
}

// referenceSentences are each section's one line, in the console's words; the
// schema's own description stands where none is written.
var referenceSentences = map[string]string{
	"role":           "Who holds each participant role the code declares: audiences your authenticator produces, or attributes it exposes. A caller opens a session at a root when this puts them in a role the root admits.",
	"capability":     "What this environment refuses of the node's modules: the code's imports and uses are its grant; an environment may refuse one, or allow arbor:http only to some hosts; arbor:node (Arbor's own API from the code) needs a policy here, the scopes it acts with and the apps it acts on.",
	"http":           "Where each outbound endpoint the code declares points in this environment, and the credential it carries: a reference to a secret, resolved where it is used.",
	"coding":         "The repositories a workspace may clone and push, the local clone a dev node works beside, what the file operations may not read and the checks an edit must pass: read when a workspace opens.",
	"var":            "Values for the vars the code declares.",
	"app.model":      "The app-wide model, over the node's base and under the code's defaults: a provider and a model it serves, or an endpoint of its own.",
	"model":          "A concrete model for each model role the code's agents run on, usually a provider and one of its models; an unmapped role falls back.",
	"prompt":         "Which text each prompt the code declares runs: the shipped default, a version from the store, or a text given here.",
	"tool":           "What the model is shown of each of the code's own tools: its name, its description, its parameters' descriptions.",
	"actor":          "Overrides for one actor by name: its lifetime, guardrails and caps; an agent's model and the tools it may load.",
	"app.guardrails": "The app-wide tool policy; an agent's own replaces it for that agent.",
	"app.supervisor": "What the app's supervisor may do: observe, or heal.",
	"app.loop":       "How the agent loop treats a model's output.",
	"app.tools":      "How this environment treats the code's tools: whether a mock tool (an output schema and no handler) is answered by the model or refused.",
	"schedule":       "When each schedule the code declares fires in this environment, as a post to its partition: a cron expression or every so often, in UTC; whether a firing waits out a running session; paused or not.",
	"app.budget":     "The default pool for a new session and where it changes mode.",
	"app.caps":       "Caps on the meter's counters beyond the budget's, for a session, an actor or a subtree.",
	"app.steps":      "A cap on a session's committed steps: its entry root is told at the cap, and past a grace its actors are held.",
	"app.lifetime":   "How long an agent lives and what happens when a turn crashes, app-wide.",
	"app.retention":  "How long the app keeps what has ended before archiving and purging it.",
	"app.artifacts":  "Caps on each named-artifact kind: the bytes of one version and the live names in one scope.",
}

// referenceRecord are the record's own fields: not configuration anyone sets.
var referenceRecord = map[string]bool{"name": true, "version": true, "updated_at": true}

// referenceContainers are the top-level fields whose children are the
// sections (the app object's fields).
var referenceContainers = map[string]bool{"app": true}

// Do returns the reference.
func (u ConfigurationReference) Do() ConfigurationReferenceDoc {
	byKey := map[string]catalog.SchemaField{}
	var order []string
	for _, f := range catalog.SettingsSchema(u.Settings) {
		if referenceRecord[f.Path] {
			continue
		}
		if referenceContainers[f.Path] {
			for _, c := range f.Fields {
				byKey[c.Path] = c
				order = append(order, c.Path)
			}
			continue
		}
		byKey[f.Path] = f
		order = append(order, f.Path)
	}

	section := func(key string) ReferenceSection {
		f := byKey[key]
		title := referenceTitles[key]
		if title == "" {
			title = capitalize(key[strings.LastIndex(key, ".")+1:])
		}
		sentence := referenceSentences[key]
		if sentence == "" {
			sentence = f.Description
		}
		s := ReferenceSection{Key: key, Title: title, Sentence: sentence, Fields: []ReferenceField{}}
		var walk func(fs []catalog.SchemaField)
		walk = func(fs []catalog.SchemaField) {
			for _, c := range fs {
				s.Fields = append(s.Fields, referenceField(c))
				walk(c.Fields)
			}
		}
		walk([]catalog.SchemaField{f})
		return s
	}

	var doc ConfigurationReferenceDoc
	named := map[string]bool{}
	for _, g := range referenceGroups {
		out := ReferenceGroup{Title: g.title}
		for _, k := range g.keys {
			named[k] = true
			if _, ok := byKey[k]; ok {
				out.Sections = append(out.Sections, section(k))
			}
		}
		if len(out.Sections) > 0 {
			doc.Groups = append(doc.Groups, out)
		}
	}
	var more ReferenceGroup
	for _, k := range order {
		if !named[k] {
			more.Sections = append(more.Sections, section(k))
		}
	}
	if len(more.Sections) > 0 {
		more.Title = "More"
		doc.Groups = append(doc.Groups, more)
	}
	return doc
}

func referenceField(f catalog.SchemaField) ReferenceField {
	return ReferenceField{
		Path: f.Path, Type: referenceType(f.Type), Required: f.Required,
		Description: f.Description, Example: f.Example, Default: f.Default,
		Secret: f.Secret, Scopes: f.Scopes.Strings(), Live: f.Live,
		Home: string(catalog.HomeOfScopes(f.Scopes)), Enum: f.Enum,
	}
}

func referenceType(t catalog.SchemaType) string {
	switch t {
	case catalog.SchemaInt:
		return "integer"
	case catalog.SchemaBool:
		return "boolean"
	case catalog.SchemaSecretRef:
		return "string"
	}
	return string(t)
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
