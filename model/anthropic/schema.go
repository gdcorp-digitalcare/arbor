package anthropic

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
)

// nativeSchema says why the Messages API's structured output
// (output_config.format) cannot take a typed reply's schema, or "" when it
// can: the call then goes out prompted (model.Structured). The rules are
// the ones the SDK's own schema transform (schemautil.go) enforces by
// rewriting a schema; Arbor never rewrites the author's, so a schema
// outside them is asked for in text instead:
//
//   - only the keywords the API takes: type (one name), properties,
//     required, additionalProperties, items, enum, const, description,
//     title, pattern, format (date-time, time, date, duration, email,
//     hostname, uri, ipv4, ipv6, uuid) and minItems (0 or 1);
//   - every object closed (additionalProperties false), unless it is a map
//     (no properties, additionalProperties a schema).
func nativeSchema(schema json.RawMessage) string {
	var root map[string]any
	if err := json.Unmarshal(schema, &root); err != nil {
		return "the schema is not a JSON object"
	}
	return nativeNode(root, "the schema")
}

var nativeKeys = []string{"type", "properties", "required", "additionalProperties", "items", "enum", "const", "description", "title", "pattern", "format", "minItems"}

var nativeFormats = []string{"date-time", "time", "date", "duration", "email", "hostname", "uri", "ipv4", "ipv6", "uuid"}

func nativeNode(n map[string]any, at string) string {
	keys := make([]string, 0, len(n))
	for k := range n {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !slices.Contains(nativeKeys, k) {
			return fmt.Sprintf("%s uses %s, which the API's structured output does not take", at, k)
		}
	}
	if t, ok := n["type"]; ok {
		if _, one := t.(string); !one {
			return fmt.Sprintf("%s names more than one type", at)
		}
	}
	if f, ok := n["format"].(string); ok && !slices.Contains(nativeFormats, f) {
		return fmt.Sprintf("%s has format %q, which the API's structured output does not take", at, f)
	}
	if m, ok := n["minItems"].(float64); ok && m != 0 && m != 1 {
		return fmt.Sprintf("%s has minItems %v; the API's structured output takes 0 or 1", at, m)
	}
	props, hasProps := n["properties"].(map[string]any)
	addl, hasAddl := n["additionalProperties"]
	if n["type"] == "object" {
		mapLike := !hasProps && hasAddl && addl != false && addl != true
		if !mapLike && addl != false {
			return fmt.Sprintf("%s is an object without additionalProperties: false, which the API's structured output needs", at)
		}
	}
	names := make([]string, 0, len(props))
	for k := range props {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		child, ok := props[k].(map[string]any)
		if !ok {
			return fmt.Sprintf("%s.%s is not a schema object", at, k)
		}
		if why := nativeNode(child, at+"."+k); why != "" {
			return why
		}
	}
	if child, ok := addl.(map[string]any); ok {
		if why := nativeNode(child, at+".additionalProperties"); why != "" {
			return why
		}
	}
	if items, ok := n["items"]; ok {
		child, ok := items.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s.items is not a schema object", at)
		}
		if why := nativeNode(child, at+".items"); why != "" {
			return why
		}
	}
	return ""
}
