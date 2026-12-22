package catalog

import (
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// SettingsSchema describes domain.AppSettings (and the nested types it
// references) as a tree the operator UI reads to build form controls
// instead of a raw JSON editor. It is generated (docs/configuration-model.md
// §5): the paths, the types, the scopes, live, secret and required are the
// walk of the arbor tags (the configuration's walk), the descriptions, examples,
// enums and defaults the side table keyed by the same paths (schemaText), so a
// key cannot exist without its policy, nor a field without its words.
//
// SchemaField.Fields is populated for an "object" (the type's own fields),
// for a "list" whose items are themselves objects (the item's fields, path
// "<list>[].<field>"), and for a "map" whose values are objects (the value's
// fields, path "<map>.*.<field>"); a list or map of a scalar (string, enum,
// int, ...) leaves Fields nil. ModelConfig.Fallbacks is the one
// self-referencing type (a fallback is itself a ModelConfig); its own
// "fallbacks" entry is left with no Fields rather than unrolled forever —
// the settings form renders a fallback's controls by reusing the Model
// section's fields directly, not by reading schema.Fields at that depth.
type SchemaField struct {
	Path     string     `json:"path"`
	Type     SchemaType `json:"type"`
	Required bool       `json:"required,omitempty"`
	// Scopes is the levels the field may be set at (SettingsWalk.KeyPolicy):
	// env, app, actor, session. Live says a session does not pin it, Secret
	// that it is a credential (redacted on read, a reference only in a
	// document). Each holds for everything under the field unless a field
	// below says otherwise.
	Scopes domain.Scopes `json:"scopes"`
	Live   bool          `json:"live,omitempty"`
	Secret bool          `json:"secret,omitempty"`
	// Home is a view of Scopes until the component face (C2) removes it:
	// HomeEnvironment on the field whose scopes leave out app (the
	// environment document's alone; a deploy's defaults may not carry it,
	// CheckDefaultsDoc) where the field above's allow app; "" otherwise. It
	// holds for everything under the field.
	Home        SettingsHome  `json:"home,omitempty"`
	Default     string        `json:"default,omitempty"`
	Enum        []string      `json:"enum,omitempty"`
	Description string        `json:"description,omitempty"`
	Example     string        `json:"example,omitempty"`
	Fields      []SchemaField `json:"fields,omitempty"`
}

// SettingsHome is where a settings field may live.
type SettingsHome string

const (
	// HomeAny: any of the three documents.
	HomeAny SettingsHome = "any"
	// HomeEnvironment: the environment document or the overrides, never
	// the defaults a deploy carries.
	HomeEnvironment SettingsHome = "environment"
)

// HomeOf is the field's home: HomeAny unless marked.
func (f SchemaField) HomeOf() SettingsHome {
	if f.Home == "" {
		return HomeAny
	}
	return f.Home
}

// HomeOfScopes is the home scopes give a key: HomeEnvironment when they leave
// out the app level, else HomeAny.
func HomeOfScopes(s domain.Scopes) SettingsHome {
	if s.Allows(domain.LevelApp) {
		return HomeAny
	}
	return HomeEnvironment
}

// SchemaType is the shape a settings UI control needs for one field.
type SchemaType string

const (
	SchemaString    SchemaType = "string"
	SchemaInt       SchemaType = "int"
	SchemaBool      SchemaType = "bool"
	SchemaDuration  SchemaType = "duration"
	SchemaEnum      SchemaType = "enum"
	SchemaMap       SchemaType = "map"
	SchemaList      SchemaType = "list"
	SchemaObject    SchemaType = "object"
	SchemaSecretRef SchemaType = "secret-ref"
)

// SettingsSchema returns the schema tree for domain.AppSettings. Every
// field's Path is its flat key (docs/2026-10-23-design-overlay.md §3.1, domain.Flatten)
// with "*" for a map's entry name and "[]" for a list's item:
// app.budget.session_micros, actor.*.model.model, prompt.*,
// tool.*.params.*.description. A list is one key (app.caps, role.*); its
// items' fields describe the value's shape.
//
// w is the configuration's walk: the kernel's sections and the components'
// (ComposeSettings), each section's words from its Docs; nil is the
// kernel's alone.
func SettingsSchema(w *domain.SettingsWalk) []SchemaField {
	return schemaFields(w.Fields(), textOf(w), domain.Scopes{domain.LevelApp})
}

// Section is a component's section of the configuration as the root hands it
// to the catalog (a module's Settings face): its name, its tag, the zero value
// of its struct and its words by path.
type Section = domain.SettingsSection

// ComposeSettings is the configuration's walk with the components' sections
// composed beside the kernel's (domain.ComposeSettings), refused
// (req.invalid) when a section's struct has a field with no arbor tag, when a
// path the walk finds in it has no description in its Docs, or when its Docs
// name a path the walk does not find: a component's key cannot exist without
// its policy nor its words. What the root builds once from the node's
// modules and hands every reader of the schema.
func ComposeSettings(sections ...Section) (*domain.SettingsWalk, error) {
	w, err := domain.ComposeSettings(sections...)
	if err != nil {
		return nil, domain.Invalid("a component's configuration section is malformed", domain.FieldDetail("settings", "section", err.Error()))
	}
	return w, nil
}

// sectionPath is a schema path as its section's words name it: an actor's
// override of a component's key (actor.*.coding.check) is described by the
// key's own words (coding.check).
func sectionPath(path string) string {
	if rest, ok := strings.CutPrefix(path, "actor.*."); ok {
		if name, _, _ := strings.Cut(rest, "."); !kernelActorMember(name) {
			return rest
		}
	}
	return path
}

// kernelActorMember says name is a member of the kernel's actor section
// (domain.ActorTuning), not a component's section under it.
func kernelActorMember(name string) bool {
	for _, f := range domain.KernelSettings().Fields() {
		if f.Name != "actor" {
			continue
		}
		for _, c := range f.Fields {
			if c.Name == name {
				return true
			}
		}
	}
	return false
}

// textOf is the side table with every section's words added under its paths,
// an actor's override of a component's key taking the key's words.
func textOf(w *domain.SettingsWalk) map[string]fieldText {
	out := schemaText()
	secs := w.Sections()
	if len(secs) == 0 {
		return out
	}
	docs := map[string]domain.SettingsDoc{}
	for _, s := range secs {
		for p, d := range s.Docs {
			docs[p] = d
		}
	}
	var visit func([]domain.SettingsField)
	visit = func(fs []domain.SettingsField) {
		for _, f := range fs {
			if _, ok := out[f.Path]; !ok {
				if d, ok := docs[sectionPath(f.Path)]; ok {
					out[f.Path] = fieldText{Path: f.Path, Default: d.Default, Enum: d.Enum, Description: d.Description, Example: d.Example}
				}
			}
			visit(f.Fields)
		}
	}
	visit(w.Fields())
	return out
}

// schemaFields is the walk's fields as schema fields, their words from text;
// parent is the scopes of the field above (Home marks where they leave out app).
func schemaFields(fs []domain.SettingsField, text map[string]fieldText, parent domain.Scopes) []SchemaField {
	if len(fs) == 0 {
		return nil
	}
	out := make([]SchemaField, 0, len(fs))
	for _, f := range fs {
		t := text[f.Path]
		sf := SchemaField{Path: f.Path, Type: schemaTypeOf(f, t), Required: f.Required,
			Scopes: f.Policy.Scopes, Live: f.Policy.Live, Secret: f.Policy.Secret,
			Default: t.Default, Enum: t.Enum, Description: t.Description, Example: t.Example}
		if f.Doc != "" && sf.Description == "" {
			sf.Description = f.Doc
		}
		if HomeOfScopes(f.Policy.Scopes) == HomeEnvironment && HomeOfScopes(parent) == HomeAny {
			sf.Home = HomeEnvironment
		}
		sf.Fields = schemaFields(f.Fields, text, f.Policy.Scopes)
		out = append(out, sf)
	}
	return out
}

// schemaTypeOf is the control a field needs: its kind, a string with an enum an
// enum, a credential string a secret reference, a number validated text.
func schemaTypeOf(f domain.SettingsField, t fieldText) SchemaType {
	switch f.Kind {
	case domain.KindString:
		switch {
		case len(t.Enum) > 0:
			return SchemaEnum
		case f.Policy.Secret:
			return SchemaSecretRef
		}
		return SchemaString
	case domain.KindNumber:
		// the tree's vocabulary has no float: validated text, a number in
		// the JSON Schema (floatFields)
		return SchemaString
	case domain.KindInt:
		return SchemaInt
	case domain.KindBool:
		return SchemaBool
	case domain.KindDuration:
		return SchemaDuration
	case domain.KindObject:
		return SchemaObject
	case domain.KindMap:
		return SchemaMap
	case domain.KindList:
		return SchemaList
	}
	panic(fmt.Sprintf("catalog: settings schema: field %s has kind %q", f.Path, f.Kind))
}
