package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"slices"
)

// CoerceArguments coerces a tool call's argument values to the primitive
// types its parameter schema declares, where the conversion is exact
// (found by the first live artifact run on an open-weights model,
// 2026-10-04: a model passing if_version "1" failed every call). A string
// becomes an integer, a number or a boolean when the schema's type admits
// that and not string, and the string is exactly one ("7", "-3", "2.0",
// "0.25", "true", "false"); a number becomes an integer when the type is
// integer (not number) and its value is integral (1.0, 1e2). A string
// also becomes an object or an array when the schema's type admits that
// and not string, and the string is exactly one JSON value of that type
// (the same run: a model double-encoding a whole object argument, or one
// field of it, as a JSON string); the parsed value is then coerced
// recursively against the same schema, which is also how the whole
// arguments string is unwrapped (its schema is always type object).
// Objects are followed through properties and additionalProperties,
// arrays through items and prefixItems; any other keyword (anyOf, $ref)
// is not. Anything else is left as it is, for the tool's own validation.
// The result is args unchanged (changed false) when nothing was coerced;
// otherwise the coerced arguments, re-encoded (key order is not kept).
func CoerceArguments(schema, args json.RawMessage) (json.RawMessage, bool) {
	var s map[string]any
	if len(bytes.TrimSpace(schema)) == 0 || json.Unmarshal(schema, &s) != nil {
		return args, false
	}
	var v any
	if decodeJSONValue(args, &v) != nil {
		return args, false
	}
	out, changed := coerceValue(s, v)
	if !changed {
		return args, false
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(out) != nil {
		return args, false
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), true
}

// jsonNumberRE is a JSON number, exactly.
var jsonNumberRE = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]{1,3})?$`)

func coerceTypes(s map[string]any) []string {
	switch t := s["type"].(type) {
	case string:
		return []string{t}
	case []any:
		var out []string
		for _, x := range t {
			if n, ok := x.(string); ok {
				out = append(out, n)
			}
		}
		return out
	}
	return nil
}

// integral is s (a JSON number) as an integer literal, when its value is
// one.
func integral(s string) (string, bool) {
	if !jsonNumberRE.MatchString(s) {
		return "", false
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || !r.IsInt() {
		return "", false
	}
	return r.Num().String(), true
}

func coerceValue(s map[string]any, v any) (any, bool) {
	types := coerceTypes(s)
	has := func(t string) bool { return slices.Contains(types, t) }
	switch x := v.(type) {
	case string:
		if has("string") {
			return v, false
		}
		if has("object") || has("array") {
			var parsed any
			if decodeJSONValue(json.RawMessage(x), &parsed) == nil {
				switch p := parsed.(type) {
				case map[string]any:
					if has("object") {
						nv, _ := coerceValue(s, p)
						return nv, true
					}
				case []any:
					if has("array") {
						nv, _ := coerceValue(s, p)
						return nv, true
					}
				}
			}
		}
		if has("integer") {
			if n, ok := integral(x); ok {
				return json.Number(n), true
			}
		}
		if has("number") && jsonNumberRE.MatchString(x) {
			return json.Number(x), true
		}
		if has("boolean") && (x == "true" || x == "false") {
			return x == "true", true
		}
	case json.Number:
		if has("integer") && !has("number") {
			if n, ok := integral(string(x)); ok && n != string(x) {
				return json.Number(n), true
			}
		}
	case map[string]any:
		props, _ := s["properties"].(map[string]any)
		addl, _ := s["additionalProperties"].(map[string]any)
		changed := false
		for k, val := range x {
			ps, ok := props[k].(map[string]any)
			if !ok {
				if _, declared := props[k]; declared || addl == nil {
					continue
				}
				ps = addl
			}
			if nv, c := coerceValue(ps, val); c {
				x[k], changed = nv, true
			}
		}
		return x, changed
	case []any:
		items, _ := s["items"].(map[string]any)
		tuple, _ := s["prefixItems"].([]any)
		if t, ok := s["items"].([]any); ok && tuple == nil {
			tuple = t // the draft-07 tuple form
		}
		changed := false
		for i, val := range x {
			is := items
			if i < len(tuple) {
				is, _ = tuple[i].(map[string]any)
			}
			if is == nil {
				continue
			}
			if nv, c := coerceValue(is, val); c {
				x[i], changed = nv, true
			}
		}
		return x, changed
	}
	return v, false
}

// decodeJSONValue decodes one JSON value (numbers as json.Number) and
// refuses trailing data.
func decodeJSONValue(raw json.RawMessage, v *any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("trailing data after the JSON value")
	}
	return nil
}
