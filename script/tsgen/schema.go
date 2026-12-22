package tsgen

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// TypeString renders a JSON Schema document as a TypeScript type expression,
// covering the subset tool parameter schemas use: scalar types, enum,
// arrays, and objects with required lists. Combinators (allOf, anyOf,
// oneOf, $ref, not) render as unknown rather than guessing.
//
// Ported from schema.go of TLDR's tsgen package; it is
// what will type tool parameters for a bundle's `.tools(...)` selectors once
// the editor shows them.
func TypeString(raw json.RawMessage) (string, error) {
	var s map[string]any
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("tsgen: invalid schema JSON: %w", err)
	}
	return renderSchema(s), nil
}

func renderSchema(s map[string]any) string {
	if enum, ok := s["enum"].([]any); ok && len(enum) > 0 {
		return renderEnum(enum)
	}
	for _, k := range []string{"allOf", "anyOf", "oneOf", "$ref", "not"} {
		if _, has := s[k]; has {
			return "unknown"
		}
	}
	if list, ok := s["type"].([]any); ok && len(list) > 0 {
		// a list of types (the node's subset allows one): their union
		parts := make([]string, 0, len(list))
		for _, x := range list {
			one := make(map[string]any, len(s))
			for k, v := range s {
				one[k] = v
			}
			one["type"] = x
			parts = append(parts, renderSchema(one))
		}
		return strings.Join(parts, " | ")
	}
	t, _ := s["type"].(string)
	switch t {
	case "string":
		return "string"
	case "number", "integer":
		return "number"
	case "boolean":
		return "boolean"
	case "null":
		return "null"
	case "array":
		items, _ := s["items"].(map[string]any)
		if items == nil {
			return "unknown[]"
		}
		return renderSchema(items) + "[]"
	case "object", "":
		return renderObject(s)
	default:
		return "unknown"
	}
}

func renderObject(s map[string]any) string {
	props, _ := s["properties"].(map[string]any)
	required := map[string]bool{}
	if r, ok := s["required"].([]any); ok {
		for _, k := range r {
			if ks, ok := k.(string); ok {
				required[ks] = true
			}
		}
	}
	if len(props) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		prop, _ := props[k].(map[string]any)
		if prop == nil {
			prop = map[string]any{}
		}
		opt := "?"
		if required[k] {
			opt = ""
		}
		parts = append(parts, fmt.Sprintf("%s%s: %s", propertyKey(k), opt, renderSchema(prop)))
	}
	return "{ " + strings.Join(parts, "; ") + " }"
}

func renderEnum(values []any) string {
	parts := make([]string, 0, len(values))
	for _, v := range values {
		switch x := v.(type) {
		case string:
			parts = append(parts, tsString(x))
		case float64, bool:
			parts = append(parts, fmt.Sprintf("%v", x))
		case nil:
			parts = append(parts, "null")
		default:
			parts = append(parts, "unknown")
		}
	}
	return strings.Join(parts, " | ")
}

// propertyKey quotes a property name that is not a plain identifier.
func propertyKey(k string) string {
	if isIdentifier(k) {
		return k
	}
	return tsString(k)
}

func isIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		alpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || r == '$'
		if i == 0 && !alpha {
			return false
		}
		if !alpha && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}
