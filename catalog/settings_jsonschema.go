package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// SettingsJSONSchemaID names the schema SettingsJSONSchema returns.
const SettingsJSONSchemaID = "https://loa.run/arbor/settings.schema.json"

// HomeMarker is the schema keyword that marks a field which may live only
// in the environment (SchemaField.Home): "x-arbor-home": "environment". A
// deploy's defaults carrying it are refused.
const HomeMarker = "x-arbor-home"

// ScopeMarker is the schema keyword that names the levels a field may be set
// at (SchemaField.Scopes: env, app, actor, session), written where they change
// from the field above's: "x-arbor-scope": ["env", "actor"].
const ScopeMarker = "x-arbor-scope"

// LiveMarker is the schema keyword that marks a field a session does not pin
// (SchemaField.Live), written where it starts: "x-arbor-live": true.
const LiveMarker = "x-arbor-live"

// SecretMarker is the schema keyword that marks a credential field: a value
// written there must be a reference (${NAME} or secret:<ref>) or the
// "[redacted]" the node shows, never a literal. On a map it marks the map's
// values (a model's headers).
const SecretMarker = "x-arbor-secret"

// audiencePattern is the id shape of an audience (domain.Audience).
const audiencePattern = `^[a-z][a-z0-9_-]{0,31}$`

// sharedDefs are the types the tree repeats: an object field of this name is
// described once, under $defs (from the app object's field of that name),
// and referenced where it occurs (a model config is the app's, a role's, an
// actor's and a fallback's).
var sharedDefs = map[string]string{
	"model":      "ModelConfig",
	"guardrails": "GuardrailsConfig",
	"lifetime":   "LifetimeConfig",
}

// promptValueSchema is one prompt.<id> value: a pointer, or the text
// inline (domain.PromptValue).
func promptValueSchema() map[string]any {
	return map[string]any{"oneOf": []any{
		map[string]any{"type": "string", "pattern": `^(store:[a-z][a-z0-9_-]{0,63}(@[a-z0-9_-]+)?|file:prompts/[a-z][a-z0-9_-]{0,63}\.md)$`},
		map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"text"},
			"properties": map[string]any{"text": map[string]any{"type": "string", "minLength": 1}},
		},
	}}
}

// admitSchema is one admit of the role map: an audience, or {audience?,
// attrs?} (domain.Admit), at least one of the two.
func admitSchema() map[string]any {
	return map[string]any{"oneOf": []any{
		map[string]any{"type": "string", "pattern": audiencePattern},
		map[string]any{
			"type": "object", "additionalProperties": false, "minProperties": 1,
			"properties": map[string]any{
				"audience": map[string]any{"type": "string", "pattern": audiencePattern},
				"attrs":    map[string]any{"type": "object", "minProperties": 1, "additionalProperties": map[string]any{"type": "string"}},
			},
		},
	}}
}

// scalarOf says what the items of a list, or the values of a map, are when
// the tree gives them no Fields, by the field's own name. A list or map with
// neither Fields nor an entry here is a gap: SettingsJSONSchema panics, and
// the schema's test names it.
func scalarOf(name string) (map[string]any, bool) {
	switch name {
	case "capability":
		return map[string]any{"oneOf": []any{
			map[string]any{"type": "boolean"},
			map[string]any{
				"type": "object", "additionalProperties": false, "required": []string{"hosts"},
				"properties": map[string]any{"hosts": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}},
			},
			// a model API's: the provider's own tools (capability.anthropic.server_tools)
			map[string]any{
				"type": "object", "additionalProperties": false, "required": []string{"server_tools"},
				"properties": map[string]any{"server_tools": map[string]any{"oneOf": []any{
					map[string]any{"type": "boolean"},
					map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				}}},
			},
			// arbor:node's policy (docs/2026-10-11-design-node.md §1)
			map[string]any{
				"type": "object", "additionalProperties": false, "required": []string{"scopes"},
				"properties": map[string]any{
					"scopes": map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": domain.CoarseScopes()}},
					"apps":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
			},
		}}, true
	case "var", "headers", "actions", "types":
		return map[string]any{"type": "string"}, true
	case "allow", "deny_read", "approve", "env", "check":
		// coding.*'s lists and maps of strings
		return map[string]any{"type": "string"}, true
	case "prompt":
		return promptValueSchema(), true
	case "tools":
		// an actor's tools: whether the agent may load each
		return map[string]any{"type": "boolean"}, true
	case "options":
		// keyed by API: each entry an object of request fields, whose values are the API's to judge
		return map[string]any{"type": "object"}, true
	case "server_tools":
		// keyed by API: each entry a list of the provider's own tool objects, each with a type
		return map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"type"}, "properties": map[string]any{"type": map[string]any{"type": "string", "minLength": 1}}}}, true
	case "per_turn_cap":
		return map[string]any{"type": "integer", "minimum": 0}, true
	case "fallbacks":
		return map[string]any{"$ref": "#/$defs/ModelConfig"}, true
	case "role":
		return map[string]any{"type": "array", "items": admitSchema()}, true
	}
	return nil, false
}

// floatFields are the tree's "string" fields that are numbers on the wire (the
// tree's type vocabulary has no float): a test holds this list to the struct.
var floatFields = map[string]map[string]any{
	"temperature":             {"minimum": 0, "maximum": 2},
	"top_p":                   {"exclusiveMinimum": 0, "maximum": 1},
	"conserve_child_fraction": {"minimum": 0, "maximum": 1},
	"input":                   {"minimum": 0},
	"output":                  {"minimum": 0},
	"cache_read":              {"minimum": 0},
	"cache_write":             {"minimum": 0},
	"cpus":                    {"exclusiveMinimum": 0},
}

// SettingsJSONSchema is a JSON Schema (draft 2020-12) of domain.AppSettings,
// generated from SettingsSchema()'s tree so the descriptions, examples and
// defaults are written once. Fields the tags mark secret are marked
// "x-arbor-secret": true, exactly what domain.RedactSettings redacts (a model
// config's api_key and the values of its headers, an endpoint's credential
// and headers, a repository's auth); the scopes are "x-arbor-scope" and a
// live key "x-arbor-live", each where it changes from the field above. Objects the struct closes
// are closed; maps stay open with their value's schema.
//
// providers are the fleet's provider names (docs/2026-10-08-design-providers.md §2):
// a model config's provider is one of them (an enum, so JSON mode
// completes them); with none given it is a name of the providers' form. w is
// the configuration's walk (SettingsSchema; nil: the kernel's alone).
func SettingsJSONSchema(w *domain.SettingsWalk, providers ...string) json.RawMessage {
	tree := SettingsSchema(w)
	top := SchemaField{Scopes: domain.Scopes{domain.LevelApp}}
	root := objectSchema(tree, top)
	root["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	root["$id"] = SettingsJSONSchemaID
	root["title"] = "Arbor app configuration"

	defs := map[string]any{}
	for _, f := range tree {
		if f.Path != "app" {
			continue
		}
		for _, c := range f.Fields {
			if name, ok := sharedDefs[lastSegment(c.Path)]; ok {
				defs[name] = objectSchema(c.Fields, c)
			}
		}
	}
	if mc, ok := defs["ModelConfig"].(map[string]any); ok {
		if p, ok := mc["properties"].(map[string]any)["provider"].(map[string]any); ok {
			if len(providers) > 0 {
				names := append([]string(nil), providers...)
				sort.Strings(names)
				p["enum"] = names
			} else {
				p["pattern"] = audiencePattern // the providers' name form (domain.ValidProviderName)
			}
		}
	}
	root["$defs"] = defs

	// map keys are sorted: the output is stable
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // "<ref>" stays readable
	enc.SetIndent("", "  ")
	if err := enc.Encode(root); err != nil {
		panic(fmt.Sprintf("catalog: settings json schema: %v", err)) // only maps and strings: cannot fail
	}
	return buf.Bytes()
}

func lastSegment(path string) string {
	if i := strings.LastIndex(path, "."); i >= 0 {
		return path[i+1:]
	}
	return path
}

// objectSchema is the closed object of an object field's (or the root's)
// children; parent is the field above them (where the markers start).
func objectSchema(fields []SchemaField, parent SchemaField) map[string]any {
	props := map[string]any{}
	var required []string
	for _, c := range fields {
		name := lastSegment(c.Path)
		props[name] = fieldSchema(c, name, parent)
		if c.Required {
			required = append(required, name)
		}
	}
	sort.Strings(required)
	out := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func fieldSchema(f SchemaField, name string, parent SchemaField) map[string]any {
	var s map[string]any
	switch f.Type {
	case SchemaString:
		if extra, ok := floatFields[name]; ok {
			s = map[string]any{"type": "number"}
			for k, v := range extra {
				s[k] = v
			}
		} else {
			s = map[string]any{"type": "string"}
		}
	case SchemaSecretRef:
		s = map[string]any{"type": "string"}
	case SchemaInt:
		s = map[string]any{"type": "integer"}
	case SchemaBool:
		s = map[string]any{"type": "boolean"}
	case SchemaDuration:
		// a Go duration string ("30m"), or a number of milliseconds
		s = map[string]any{"type": []string{"string", "integer"}}
	case SchemaEnum:
		s = map[string]any{"type": "string", "enum": f.Enum}
	case SchemaObject:
		switch def, shared := sharedDefs[name]; {
		case shared && len(f.Fields) > 0:
			s = map[string]any{"$ref": "#/$defs/" + def}
		case len(f.Fields) > 0:
			s = objectSchema(f.Fields, f)
		default:
			s = map[string]any{"type": "object"}
		}
	case SchemaList:
		s = map[string]any{"type": "array", "items": elementSchema(f, name)}
		if len(f.Enum) > 0 {
			s["items"] = map[string]any{"type": "string", "enum": f.Enum}
		}
	case SchemaMap:
		s = map[string]any{"type": "object", "additionalProperties": elementSchema(f, name)}
	default:
		panic(fmt.Sprintf("catalog: settings json schema: field %s has type %q", f.Path, f.Type))
	}
	if f.Secret {
		s[SecretMarker] = true
	}
	if !f.Scopes.Equal(parent.Scopes) {
		s[ScopeMarker] = f.Scopes.Strings()
	}
	if f.Live && !parent.Live {
		s[LiveMarker] = true
	}
	if f.HomeOf() != HomeAny {
		s[HomeMarker] = string(f.HomeOf())
	}
	if f.Description != "" {
		s["description"] = f.Description
	}
	if f.Example != "" {
		s["examples"] = []any{exampleValue(f.Example)}
	}
	if f.Default != "" {
		s["default"] = defaultValue(f)
	}
	if f.Path == "name" || f.Path == "version" || f.Path == "updated_at" {
		s["readOnly"] = true // the record's: the node's
	}
	return s
}

// elementSchema is a list's items or a map's values: the object of the
// field's Fields, a model config for the model roles, or a scalar by name.
func elementSchema(f SchemaField, name string) any {
	switch {
	case f.Path == "model":
		return map[string]any{"$ref": "#/$defs/ModelConfig"}
	case strings.HasSuffix(f.Path, ".price.tools"):
		// a model's price of the provider's own tools: dollars per 1,000 uses by tool name
		return map[string]any{"type": "number", "minimum": 0}
	case len(f.Fields) > 0:
		return objectSchema(f.Fields, f)
	}
	if sc, ok := scalarOf(name); ok {
		return sc
	}
	panic(fmt.Sprintf("catalog: settings json schema: %s has no Fields and no scalar entry", f.Path))
}

// exampleValue parses an example as JSON when it is a JSON object, array,
// number or boolean, else keeps the text.
func exampleValue(ex string) any {
	var v any
	if err := json.Unmarshal([]byte(ex), &v); err == nil {
		switch v.(type) {
		case map[string]any, []any, bool, float64:
			return v
		}
	}
	return ex
}

// defaultValue is the tree's default text typed as its field: a number for an
// int or float field, a boolean for a bool, when it parses; else the text (a
// note such as "262144 structured, 2097152 text" stays prose).
func defaultValue(f SchemaField) any {
	_, isFloat := floatFields[lastSegment(f.Path)]
	if f.Type == SchemaInt || f.Type == SchemaBool || (f.Type == SchemaString && isFloat) {
		var v any
		if err := json.Unmarshal([]byte(f.Default), &v); err == nil {
			return v
		}
	}
	return f.Default
}
