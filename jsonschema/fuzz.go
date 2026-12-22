package jsonschema

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// Random is a source of uniform draws: Intn is a draw from [0, n), n > 0.
// (domain.Random satisfies it.) The generators below take every choice from
// it and from nothing else, so the same draws give the same bytes.
type Random interface{ Intn(n int) int }

// Bounds on what the generators emit. A string is at most fuzzStringMax
// characters and an array at most fuzzArrayMax items unless minLength or
// minItems demands more; past fuzzMaxDepth nested levels a value is the
// smallest the schema admits and takes no draws.
const (
	fuzzStringMax = 16
	fuzzArrayMax  = 4
	fuzzMaxDepth  = 6
	fuzzBreakCap  = 1000 // the longest array FuzzInvalid builds to break minItems or maxItems
)

// Fuzz draws a value valid against schema (Validate reports no problem for
// it): valid in shape, arbitrary in content, deterministic given the same
// draws. It covers every keyword Validate enforces: type (a name or a list),
// enum, const, properties, required, additionalProperties (a schema adds an
// extra property now and then; false adds none), items, minimum, maximum,
// minLength, maxLength, pattern, minItems and maxItems. The annotations
// (format among them) are ignored, since Validate ignores them.
//
// A pattern is the one keyword a value cannot be built from: a string
// matching an arbitrary regular expression is not generally drawable.
// With an enum or a const the member that matches is used. Otherwise Fuzz
// tries 32 random strings (over lowercase letters, letters and digits,
// digits, and printable ASCII, in turn, of a length the length bounds
// allow) and then a short fixed list ("", "a", "abc", an email address, a
// URL, a date, a date-time, a UUID, ...), and takes the first that matches
// the pattern and the length bounds; when none does it returns an error,
// never a value that does not match. A schema with no value (an empty
// numeric range, an enum none of whose members fit, minLength above
// maxLength) is an error too, as is a schema that does not parse.
//
// Fuzz re-validates what it draws and returns an error if it does not pass.
func Fuzz(schema json.RawMessage, r Random) (json.RawMessage, error) {
	node, err := fuzzParse(schema, r)
	if err != nil {
		return nil, err
	}
	g := &gen{r: r}
	v, err := g.value(node, 0)
	if err != nil {
		return nil, fmt.Errorf("jsonschema: fuzz: %w", err)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("jsonschema: fuzz: %w", err)
	}
	if ps := Validate(schema, raw); len(ps) > 0 {
		return nil, fmt.Errorf("jsonschema: fuzz: the drawn value %s is refused: %s", raw, ps[0].Message)
	}
	return raw, nil
}

// FuzzInvalid draws a value that breaks schema (Validate reports at least
// one problem). For an object schema it picks among a wrong value on a
// property (a wrong type, or whatever breaks that property's own schema,
// recursively; a required property first), a missing required property, an
// extra property where additionalProperties is false (or one that breaks
// the additionalProperties schema). For any schema it also picks among the
// root breakages that apply: a value of a type the schema does not admit,
// a value outside the enum or unequal to the const, a number past minimum
// or maximum, a string shorter than minLength, longer than maxLength or
// not matching the pattern (from a short fixed list), an array shorter
// than minItems, longer than maxItems or holding an element that breaks
// items. It returns an error when no breakage applies (the schema admits
// every value, as {} does) or none of those breaks it, and when the
// schema does not parse. It re-validates what it draws and returns an
// error if Validate finds no problem.
func FuzzInvalid(schema json.RawMessage, r Random) (json.RawMessage, error) {
	node, err := fuzzParse(schema, r)
	if err != nil {
		return nil, err
	}
	g := &gen{r: r}
	v, ok := g.breakValue(node, 0)
	if !ok {
		return nil, errors.New("jsonschema: fuzz invalid: nothing breaks the schema (it admits every value)")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("jsonschema: fuzz invalid: %w", err)
	}
	if ps := Validate(schema, raw); len(ps) == 0 {
		return nil, fmt.Errorf("jsonschema: fuzz invalid: the drawn value %s is valid", raw)
	}
	return raw, nil
}

func fuzzParse(schema json.RawMessage, r Random) (*schemaNode, error) {
	if r == nil {
		return nil, errors.New("jsonschema: fuzz: no source of draws")
	}
	node, err := parseSchema(schema, "")
	if err != nil {
		return nil, fmt.Errorf("jsonschema: fuzz: %w", err)
	}
	return node, nil
}

type gen struct{ r Random }

// draw is a draw from [0, n), or 0 past the depth bound, where a value is
// the smallest the schema admits.
func (g *gen) draw(depth, n int) int {
	if depth > fuzzMaxDepth || n <= 1 {
		return 0
	}
	return g.r.Intn(n)
}

func problemsOf(n *schemaNode, v any) []Problem {
	var out []Problem
	n.validate(v, "", &out)
	return out
}

var (
	fuzzScalars   = []string{"string", "integer", "boolean", "null", "number"}
	fuzzAnyTypes  = []string{"string", "integer", "boolean", "null", "number", "object", "array"}
	fuzzAlphabets = []string{
		"abcdefghijklmnopqrstuvwxyz",
		"abcdefghijklmnopqrstuvwxyz0123456789",
		"0123456789",
		"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789 -_.",
	}
	fuzzFixedStrings = []string{
		"", "a", "A", "0", "abc", "foo", "test", "example", "a@example.com", "https://example.com",
		"2024-01-01", "2024-01-01T00:00:00Z", "00000000-0000-4000-8000-000000000000",
	}
)

// value draws a value that satisfies n.
func (g *gen) value(n *schemaNode, depth int) (any, error) {
	if n.enum != nil {
		var ok []any
		for _, e := range n.enum {
			if len(problemsOf(n, e)) == 0 {
				ok = append(ok, e)
			}
		}
		if len(ok) == 0 {
			return nil, errors.New("no enum member satisfies the rest of the schema")
		}
		return ok[g.draw(depth, len(ok))], nil
	}
	if n.hasConst {
		if len(problemsOf(n, n.constant)) > 0 {
			return nil, errors.New("the const does not satisfy the rest of the schema")
		}
		return n.constant, nil
	}
	types := n.types
	if len(types) == 0 {
		types = fuzzScalars
		if depth <= 2 {
			types = fuzzAnyTypes
		}
	}
	start := g.draw(depth, len(types))
	var last error
	for i := range types {
		v, err := g.ofType(n, types[(start+i)%len(types)], depth)
		if err == nil {
			if len(problemsOf(n, v)) == 0 {
				return v, nil
			}
			err = errors.New("no value of the schema's types satisfies it")
		}
		last = err
	}
	return nil, last
}

func (g *gen) ofType(n *schemaNode, t string, depth int) (any, error) {
	switch t {
	case "string":
		return g.str(n, depth)
	case "integer":
		return g.integer(n, depth)
	case "number":
		return g.number(n, depth)
	case "boolean":
		return g.draw(depth, 2) == 1, nil
	case "null":
		return nil, nil
	case "array":
		return g.array(n, depth)
	}
	return g.object(n, depth)
}

func (g *gen) text(depth, length int, alphabet string) string {
	var b strings.Builder
	for range length {
		b.WriteByte(alphabet[g.draw(depth, len(alphabet))])
	}
	return b.String()
}

func (g *gen) str(n *schemaNode, depth int) (any, error) {
	lo, hi := 0, fuzzStringMax
	if n.minLength != nil {
		lo = *n.minLength
	}
	hi = max(hi, lo)
	if n.maxLength != nil && *n.maxLength < hi {
		hi = *n.maxLength
	}
	if hi < lo {
		return nil, errors.New("minLength is above maxLength")
	}
	if n.pattern == nil {
		return g.text(depth, lo+g.draw(depth, hi-lo+1), fuzzAlphabets[1]), nil
	}
	fits := func(s string) bool {
		l := utf8.RuneCountInString(s)
		return l >= lo && l <= hi && n.pattern.MatchString(s)
	}
	for i := range 32 {
		if s := g.text(depth, lo+g.draw(depth, hi-lo+1), fuzzAlphabets[i%len(fuzzAlphabets)]); fits(s) {
			return s, nil
		}
	}
	for _, s := range fuzzFixedStrings {
		if fits(s) {
			return s, nil
		}
	}
	return nil, fmt.Errorf("no candidate string matches the pattern %q", n.pattern.String())
}

func floorRat(r *big.Rat) *big.Int { return new(big.Int).Div(r.Num(), r.Denom()) }

func ceilRat(r *big.Rat) *big.Int {
	return new(big.Int).Neg(floorRat(new(big.Rat).Neg(r)))
}

func (g *gen) integer(n *schemaNode, depth int) (any, error) {
	var lo, hi *big.Int
	if n.minimum != nil {
		lo = ceilRat(n.minimum)
	}
	if n.maximum != nil {
		hi = floorRat(n.maximum)
	}
	var v *big.Int
	switch {
	case lo != nil && hi != nil:
		if lo.Cmp(hi) > 0 {
			return nil, errors.New("no integer in the range")
		}
		span := new(big.Int).Add(new(big.Int).Sub(hi, lo), big.NewInt(1))
		d := 1 << 30
		if span.IsInt64() && span.Int64() < int64(d) {
			d = int(span.Int64())
		}
		v = new(big.Int).Add(lo, big.NewInt(int64(g.draw(depth, d))))
	case lo != nil:
		v = new(big.Int).Add(lo, big.NewInt(int64(g.draw(depth, 1001))))
	case hi != nil:
		v = new(big.Int).Sub(hi, big.NewInt(int64(g.draw(depth, 1001))))
	default:
		m := int64(g.draw(depth, 1001))
		if g.draw(depth, 2) == 1 {
			m = -m
		}
		v = big.NewInt(m)
	}
	return json.Number(v.String()), nil
}

func ratNumber(r *big.Rat) json.Number {
	s := r.FloatString(40)
	if strings.Contains(s, ".") {
		s = strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
	}
	return json.Number(s)
}

func (g *gen) number(n *schemaNode, depth int) (any, error) {
	quarter := func() *big.Rat { return big.NewRat(int64(g.draw(depth, 401)), 4) }
	var v *big.Rat
	switch {
	case n.minimum != nil && n.maximum != nil:
		if n.minimum.Cmp(n.maximum) > 0 {
			return nil, errors.New("no number in the range")
		}
		step := new(big.Rat).Sub(n.maximum, n.minimum)
		step.Mul(step, big.NewRat(int64(g.draw(depth, 9)), 8))
		v = step.Add(step, n.minimum)
	case n.minimum != nil:
		v = new(big.Rat).Add(n.minimum, quarter())
	case n.maximum != nil:
		v = new(big.Rat).Sub(n.maximum, quarter())
	default:
		m := int64(g.draw(depth, 20001))
		if g.draw(depth, 2) == 1 {
			m = -m
		}
		v = big.NewRat(m, 100)
	}
	return ratNumber(v), nil
}

func (g *gen) array(n *schemaNode, depth int) (any, error) {
	lo, hi := 0, fuzzArrayMax
	if n.minItems != nil {
		lo = *n.minItems
	}
	hi = max(hi, lo)
	if n.maxItems != nil && *n.maxItems < hi {
		hi = *n.maxItems
	}
	if hi < lo {
		return nil, errors.New("minItems is above maxItems")
	}
	items := n.items
	if items == nil {
		items = &schemaNode{}
	}
	count := lo + g.draw(depth, hi-lo+1)
	out := make([]any, 0, count)
	for range count {
		v, err := g.value(items, depth+1)
		if err != nil {
			if lo == 0 {
				return []any{}, nil
			}
			return nil, fmt.Errorf("items: %w", err)
		}
		out = append(out, v)
	}
	return out, nil
}

func sortedKeys(m map[string]*schemaNode) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedRequired(n *schemaNode) []string {
	req := slices.Clone(n.required)
	sort.Strings(req)
	return slices.Compact(req)
}

// propertySchema is the schema a property of the object is held to.
func propertySchema(n *schemaNode, name string) *schemaNode {
	if p, ok := n.properties[name]; ok {
		return p
	}
	if n.addl != nil {
		return n.addl
	}
	return &schemaNode{}
}

func (g *gen) object(n *schemaNode, depth int) (map[string]any, error) {
	obj := map[string]any{}
	req := sortedRequired(n)
	for _, name := range req {
		v, err := g.value(propertySchema(n, name), depth+1)
		if err != nil {
			return nil, fmt.Errorf("property %q: %w", name, err)
		}
		obj[name] = v
	}
	if depth > fuzzMaxDepth {
		return obj, nil
	}
	for _, name := range sortedKeys(n.properties) {
		if _, ok := obj[name]; ok || g.draw(depth, 2) != 1 {
			continue
		}
		if v, err := g.value(n.properties[name], depth+1); err == nil {
			obj[name] = v
		}
	}
	if n.addl != nil && g.draw(depth, 3) == 1 {
		key := fmt.Sprintf("extra%d", g.draw(depth, 100))
		if _, ok := obj[key]; !ok && n.properties[key] == nil {
			if v, err := g.value(n.addl, depth+1); err == nil {
				obj[key] = v
			}
		}
	}
	return obj, nil
}

type breaker func() (any, bool)

type sample struct {
	typ string
	val any
}

var (
	fuzzTypeSamples = []sample{
		{"string", "x"}, {"number", json.Number("1.5")}, {"integer", json.Number("1")},
		{"boolean", true}, {"null", nil}, {"array", []any{}}, {"object", map[string]any{}},
	}
	fuzzJunk = []any{"\x00not-in-enum", json.Number("-7777771"), true, nil, []any{}, map[string]any{}}
)

// admits reports whether a value of JSON type t can pass n's type check.
func admits(n *schemaNode, t string) bool {
	if len(n.types) == 0 {
		return true
	}
	for _, w := range n.types {
		if typeAdmits(w, t) {
			return true
		}
	}
	return false
}

// breakValue draws a value that violates n: one of its breakers, rotated
// from a random start, whose result n really refuses.
func (g *gen) breakValue(n *schemaNode, depth int) (any, bool) {
	bs := g.breakers(n, depth)
	if len(bs) == 0 {
		return nil, false
	}
	start := g.r.Intn(len(bs))
	for i := range bs {
		if v, ok := bs[(start+i)%len(bs)](); ok && len(problemsOf(n, v)) > 0 {
			return v, true
		}
	}
	return nil, false
}

func (g *gen) pickSample(ok func(any) bool, from []any) (any, bool) {
	var c []any
	for _, v := range from {
		if ok(v) {
			c = append(c, v)
		}
	}
	if len(c) == 0 {
		return nil, false
	}
	return c[g.r.Intn(len(c))], true
}

func (g *gen) breakers(n *schemaNode, depth int) []breaker {
	var bs []breaker
	deeper := depth < fuzzMaxDepth
	if len(n.types) > 0 {
		var wrong []any
		for _, s := range fuzzTypeSamples {
			if !admits(n, s.typ) {
				wrong = append(wrong, s.val)
			}
		}
		if len(wrong) > 0 {
			bs = append(bs, func() (any, bool) { return wrong[g.r.Intn(len(wrong))], true })
		}
	}
	if n.enum != nil {
		bs = append(bs, func() (any, bool) {
			return g.pickSample(func(v any) bool {
				return !slices.ContainsFunc(n.enum, func(e any) bool { return jsonEqual(e, v) })
			}, fuzzJunk)
		})
	}
	if n.hasConst {
		bs = append(bs, func() (any, bool) {
			return g.pickSample(func(v any) bool { return !jsonEqual(n.constant, v) }, fuzzJunk)
		})
	}
	if len(n.types) == 0 || slices.Contains(n.types, "number") || slices.Contains(n.types, "integer") {
		integerOnly := len(n.types) > 0 && !slices.Contains(n.types, "number")
		if n.minimum != nil {
			bs = append(bs, func() (any, bool) {
				v := new(big.Rat).Sub(n.minimum, big.NewRat(1, 1))
				if integerOnly {
					v = new(big.Rat).SetInt(floorRat(v))
				}
				return ratNumber(v), true
			})
		}
		if n.maximum != nil {
			bs = append(bs, func() (any, bool) {
				v := new(big.Rat).Add(n.maximum, big.NewRat(1, 1))
				if integerOnly {
					v = new(big.Rat).SetInt(ceilRat(v))
				}
				return ratNumber(v), true
			})
		}
	}
	if admits(n, "string") {
		if n.minLength != nil && *n.minLength > 0 && *n.minLength <= fuzzBreakCap {
			bs = append(bs, func() (any, bool) { return strings.Repeat("a", *n.minLength-1), true })
		}
		if n.maxLength != nil && *n.maxLength < fuzzBreakCap {
			bs = append(bs, func() (any, bool) { return strings.Repeat("a", *n.maxLength+1), true })
		}
		if n.pattern != nil {
			bs = append(bs, func() (any, bool) {
				return g.pickSample(func(v any) bool { return !n.pattern.MatchString(v.(string)) },
					[]any{"", "\x00", "!!", "~", "A B"})
			})
		}
	}
	if admits(n, "array") {
		items := n.items
		if items == nil {
			items = &schemaNode{}
		}
		fill := func(count int) (any, bool) {
			out := make([]any, 0, count)
			for range count {
				v, err := g.value(items, depth+1)
				if err != nil {
					return nil, false
				}
				out = append(out, v)
			}
			return out, true
		}
		if n.minItems != nil && *n.minItems > 0 && *n.minItems <= fuzzBreakCap {
			bs = append(bs, func() (any, bool) { return fill(*n.minItems - 1) })
		}
		if n.maxItems != nil && *n.maxItems < fuzzBreakCap {
			bs = append(bs, func() (any, bool) { return fill(*n.maxItems + 1) })
		}
		if n.items != nil && deeper {
			bs = append(bs, func() (any, bool) {
				bad, ok := g.breakValue(n.items, depth+1)
				return []any{bad}, ok
			})
		}
	}
	if admits(n, "object") {
		bs = append(bs, g.objectBreakers(n, depth)...)
	}
	return bs
}

func (g *gen) objectBreakers(n *schemaNode, depth int) []breaker {
	var bs []breaker
	// base is a valid object to break one way.
	base := func() (map[string]any, bool) {
		obj, err := g.object(n, depth)
		return obj, err == nil
	}
	if req := sortedRequired(n); len(req) > 0 {
		bs = append(bs, func() (any, bool) {
			obj, ok := base()
			if !ok {
				return nil, false
			}
			delete(obj, req[g.r.Intn(len(req))])
			return obj, true
		})
	}
	if names := sortedKeys(n.properties); len(names) > 0 && depth < fuzzMaxDepth {
		// the required properties first, so a wrong type on one of them is
		// the likelier breakage
		names = append(sortedRequired(n), names...)
		bs = append(bs, func() (any, bool) {
			obj, ok := base()
			if !ok {
				return nil, false
			}
			name := names[g.r.Intn(len(names))]
			if n.properties[name] == nil {
				return nil, false
			}
			bad, ok := g.breakValue(n.properties[name], depth+1)
			if !ok {
				return nil, false
			}
			obj[name] = bad
			return obj, true
		})
	}
	extra := func(obj map[string]any) string {
		key := "unexpected"
		for {
			_, used := obj[key]
			if !used && n.properties[key] == nil {
				return key
			}
			key += "_"
		}
	}
	if n.addlFalse {
		bs = append(bs, func() (any, bool) {
			obj, ok := base()
			if !ok {
				return nil, false
			}
			obj[extra(obj)] = "x"
			return obj, true
		})
	}
	if n.addl != nil && depth < fuzzMaxDepth {
		bs = append(bs, func() (any, bool) {
			obj, ok := base()
			if !ok {
				return nil, false
			}
			bad, ok := g.breakValue(n.addl, depth+1)
			if !ok {
				return nil, false
			}
			obj[extra(obj)] = bad
			return obj, true
		})
	}
	return bs
}
