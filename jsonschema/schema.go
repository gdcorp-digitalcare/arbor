package jsonschema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A JSON Schema subset, enough for a structured named artifact's kind
// (model.md §9 "Artifacts"): type (one name or a list), properties,
// required, additionalProperties (a boolean or a schema), items, enum,
// const, minimum, maximum, minLength, maxLength, pattern, minItems,
// maxItems. Annotations (title, description, default, examples, format,
// $schema, $id, $comment) are accepted and ignored. Any other keyword is
// refused by CheckSchema, so an author never believes a constraint is
// enforced when it is not. The repository had no validator to reuse, and
// this package imports nothing outside the standard library.

// schemaNode is one parsed schema.
type schemaNode struct {
	types      []string
	properties map[string]*schemaNode
	required   []string
	addlFalse  bool
	addl       *schemaNode
	items      *schemaNode
	enum       []any
	hasConst   bool
	constant   any
	minimum    *big.Rat
	maximum    *big.Rat
	minLength  *int
	maxLength  *int
	minItems   *int
	maxItems   *int
	pattern    *regexp.Regexp
}

var schemaTypes = map[string]bool{"object": true, "array": true, "string": true, "integer": true, "number": true, "boolean": true, "null": true}

var schemaAnnotations = map[string]bool{"title": true, "description": true, "default": true, "examples": true, "format": true, "$schema": true, "$id": true, "$comment": true}

// CheckSchema reports whether raw is a schema of the supported subset; the
// error names the first problem by its path.
func Check(raw json.RawMessage) error {
	_, err := parseSchema(raw, "")
	return err
}

// ValidateJSON validates value against schema and returns one detail per
// violation, each with the field's path (dot-separated, [i] for an array
// index; "" for the value itself), ordered by path. A schema that does not
// parse is one detail on "schema".
func Validate(schema, value json.RawMessage) []Problem {
	node, err := parseSchema(schema, "")
	if err != nil {
		return []Problem{problem("schema", "format.schema", err.Error())}
	}
	var v any
	if err := decodeValue(value, &v); err != nil {
		return []Problem{problem("", "format.json", err.Error())}
	}
	var out []Problem
	node.validate(v, "", &out)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Field < out[j].Field })
	return out
}

func parseSchema(raw json.RawMessage, at string) (*schemaNode, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, fmt.Errorf("%s: a schema is a JSON object", schemaAt(at))
	}
	n := &schemaNode{}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := m[k]
		switch {
		case schemaAnnotations[k]:
		case k == "type":
			var one string
			var many []string
			switch {
			case json.Unmarshal(v, &one) == nil:
				many = []string{one}
			case json.Unmarshal(v, &many) == nil && len(many) > 0:
			default:
				return nil, fmt.Errorf("%s: type is a type name or a list of them", schemaAt(at))
			}
			for _, t := range many {
				if !schemaTypes[t] {
					return nil, fmt.Errorf("%s: unknown type %q (object, array, string, integer, number, boolean, null)", schemaAt(at), t)
				}
			}
			n.types = many
		case k == "properties":
			var props map[string]json.RawMessage
			if err := json.Unmarshal(v, &props); err != nil {
				return nil, fmt.Errorf("%s: properties is an object of schemas", schemaAt(at))
			}
			n.properties = map[string]*schemaNode{}
			for name, sub := range props {
				child, err := parseSchema(sub, joinPath(at, name))
				if err != nil {
					return nil, err
				}
				n.properties[name] = child
			}
		case k == "required":
			if err := json.Unmarshal(v, &n.required); err != nil {
				return nil, fmt.Errorf("%s: required is a list of property names", schemaAt(at))
			}
		case k == "additionalProperties":
			var b bool
			if json.Unmarshal(v, &b) == nil {
				n.addlFalse = !b
				continue
			}
			child, err := parseSchema(v, joinPath(at, "*"))
			if err != nil {
				return nil, err
			}
			n.addl = child
		case k == "items":
			child, err := parseSchema(v, at+"[]")
			if err != nil {
				return nil, err
			}
			n.items = child
		case k == "enum":
			var list []any
			if err := decodeValue(v, new(any)); err != nil || json.Unmarshal(v, &list) != nil || len(list) == 0 {
				return nil, fmt.Errorf("%s: enum is a non-empty list", schemaAt(at))
			}
			var exact []any
			_ = decodeJSONValueInto(v, &exact)
			n.enum = exact
		case k == "const":
			var c any
			if err := decodeValue(v, &c); err != nil {
				return nil, fmt.Errorf("%s: const is a JSON value", schemaAt(at))
			}
			n.hasConst, n.constant = true, c
		case k == "minimum" || k == "maximum":
			f, ok := ratOf(strings.TrimSpace(string(v)))
			if !ok {
				return nil, fmt.Errorf("%s: %s is a number", schemaAt(at), k)
			}
			if k == "minimum" {
				n.minimum = f
			} else {
				n.maximum = f
			}
		case k == "minLength" || k == "maxLength" || k == "minItems" || k == "maxItems":
			var i int
			if err := json.Unmarshal(v, &i); err != nil || i < 0 {
				return nil, fmt.Errorf("%s: %s is a non-negative integer", schemaAt(at), k)
			}
			switch k {
			case "minLength":
				n.minLength = &i
			case "maxLength":
				n.maxLength = &i
			case "minItems":
				n.minItems = &i
			default:
				n.maxItems = &i
			}
		case k == "pattern":
			var p string
			if err := json.Unmarshal(v, &p); err != nil {
				return nil, fmt.Errorf("%s: pattern is a string", schemaAt(at))
			}
			re, err := regexp.Compile(p)
			if err != nil {
				return nil, fmt.Errorf("%s: pattern does not compile: %v", schemaAt(at), err)
			}
			n.pattern = re
		default:
			return nil, fmt.Errorf("%s: keyword %q is not supported (supported: type, properties, required, additionalProperties, items, enum, const, minimum, maximum, minLength, maxLength, pattern, minItems, maxItems)", schemaAt(at), k)
		}
	}
	for _, r := range n.required {
		// no properties keyword declares none: required then names a
		// property additionalProperties false forbids all the same
		if _, ok := n.properties[r]; !ok && n.addlFalse {
			return nil, fmt.Errorf("%s: required property %q is not in properties and additionalProperties is false", schemaAt(at), r)
		}
	}
	return n, nil
}

func decodeJSONValueInto(raw json.RawMessage, v *[]any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(v)
}

func schemaAt(at string) string {
	if at == "" {
		return "schema"
	}
	return "schema at " + at
}

func joinPath(at, name string) string {
	if at == "" {
		return name
	}
	return at + "." + name
}

func jsonTypeOf(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case json.Number:
		if _, err := strconv.ParseInt(x.String(), 10, 64); err == nil {
			return "integer"
		}
		if f, ok := ratOf(x.String()); ok && f.IsInt() {
			return "integer"
		}
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "unknown"
}

func typeAdmits(want, got string) bool {
	return want == got || want == "number" && got == "integer"
}

func (n *schemaNode) validate(v any, at string, out *[]Problem) {
	add := func(code, msg string) {
		field := at
		*out = append(*out, problem(field, code, strings.TrimPrefix(fieldLabel(at)+msg, " ")))
	}
	got := jsonTypeOf(v)
	if len(n.types) > 0 {
		ok := false
		for _, t := range n.types {
			if typeAdmits(t, got) {
				ok = true
			}
		}
		if !ok {
			add("type", fmt.Sprintf("must be %s; got %s", strings.Join(n.types, " or "), got))
			return
		}
	}
	if n.enum != nil {
		ok := false
		for _, e := range n.enum {
			if jsonEqual(e, v) {
				ok = true
			}
		}
		if !ok {
			vals := make([]string, 0, len(n.enum))
			for _, e := range n.enum {
				raw, _ := json.Marshal(e)
				vals = append(vals, string(raw))
			}
			add("enum", "must be one of: "+strings.Join(vals, ", "))
		}
	}
	if n.hasConst && !jsonEqual(n.constant, v) {
		raw, _ := json.Marshal(n.constant)
		add("const", "must be "+string(raw))
	}
	switch x := v.(type) {
	case json.Number:
		f, _ := ratOf(x.String())
		if n.minimum != nil && f != nil && f.Cmp(n.minimum) < 0 {
			add("minimum", "must be at least "+ratText(n.minimum))
		}
		if n.maximum != nil && f != nil && f.Cmp(n.maximum) > 0 {
			add("maximum", "must be at most "+ratText(n.maximum))
		}
	case string:
		l := utf8.RuneCountInString(x)
		if n.minLength != nil && l < *n.minLength {
			add("min_length", fmt.Sprintf("must be at least %d characters", *n.minLength))
		}
		if n.maxLength != nil && l > *n.maxLength {
			add("max_length", fmt.Sprintf("must be at most %d characters", *n.maxLength))
		}
		if n.pattern != nil && !n.pattern.MatchString(x) {
			add("pattern", "must match "+n.pattern.String())
		}
	case []any:
		if n.minItems != nil && len(x) < *n.minItems {
			add("min_items", fmt.Sprintf("must have at least %d items", *n.minItems))
		}
		if n.maxItems != nil && len(x) > *n.maxItems {
			add("max_items", fmt.Sprintf("must have at most %d items", *n.maxItems))
		}
		if n.items != nil {
			for i, it := range x {
				n.items.validate(it, fmt.Sprintf("%s[%d]", at, i), out)
			}
		}
	case map[string]any:
		for _, r := range n.required {
			if _, ok := x[r]; !ok {
				*out = append(*out, problem(joinPath(at, r), "required", fmt.Sprintf("%s is required", joinPath(at, r))))
			}
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if p, ok := n.properties[k]; ok {
				p.validate(x[k], joinPath(at, k), out)
				continue
			}
			switch {
			case n.addl != nil:
				n.addl.validate(x[k], joinPath(at, k), out)
			case n.addlFalse:
				*out = append(*out, problem(joinPath(at, k), "unknown_property", fmt.Sprintf("%s is not a property the schema allows", joinPath(at, k))))
			}
		}
	}
}

func fieldLabel(at string) string {
	if at == "" {
		return "the value "
	}
	return at + " "
}

// jsonEqual compares two decoded JSON values (numbers by value).
func jsonEqual(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		fx, okx := ratOf(x.String())
		fy, oky := ratOf(y.String())
		return okx && oky && fx.Cmp(fy) == 0
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !jsonEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			w, ok := y[k]
			if !ok || !jsonEqual(v, w) {
				return false
			}
		}
		return true
	}
	return a == b
}

// Problem is one violation Validate found: the field's path, a code
// (required, unknown_property, type, enum, range, format.json, …) and a
// message naming the field.
type Problem struct {
	Field   string
	Code    string
	Message string
}

func problem(field, code, msg string) Problem { return Problem{Field: field, Code: code, Message: msg} }

// decodeValue decodes one JSON value (numbers as json.Number) and refuses
// trailing data.
func decodeValue(raw json.RawMessage, v *any) error {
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

// maxExponent bounds the exponent ratOf expands: a number is compared
// exactly (big.Rat), and "1e999999999" would not fit in memory. Past the
// bound the value stands in as the sign times 10^maxExponent, which orders
// correctly against any bound a schema writes.
const maxExponent = 100000

// ratOf is the exact value of a JSON number's spelling: no rounding at any
// number of digits (a float64 or a 64-bit big.Float would misjudge a value
// past 2^64 or with more than 19 significant digits).
func ratOf(s string) (*big.Rat, bool) {
	mant, exp, hasExp := strings.Cut(strings.ToLower(s), "e")
	if !hasExp {
		return new(big.Rat).SetString(s)
	}
	m, ok := new(big.Rat).SetString(mant)
	if !ok {
		return nil, false
	}
	e, err := strconv.Atoi(strings.TrimPrefix(exp, "+"))
	if err != nil {
		digits := strings.TrimLeft(exp, "+-")
		if digits == "" || strings.Trim(digits, "0123456789") != "" {
			return nil, false
		}
		e = maxExponent + 1 // an exponent too long for an int
		if strings.HasPrefix(exp, "-") {
			e = -e
		}
	}
	if m.Sign() == 0 {
		return m, true
	}
	if e > maxExponent || e < -maxExponent {
		e = max(min(e, maxExponent), -maxExponent)
		m = new(big.Rat).SetInt64(int64(m.Sign()))
	}
	scale := new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(abs(e))), nil))
	if e < 0 {
		return m.Quo(m, scale), true
	}
	return m.Mul(m, scale), true
}

func abs(i int) int {
	if i < 0 {
		return -i
	}
	return i
}

// ratText spells a bound for a message: an integer plainly, otherwise
// decimal digits without trailing zeros.
func ratText(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	t := strings.TrimRight(r.FloatString(20), "0")
	return strings.TrimSuffix(t, ".")
}
