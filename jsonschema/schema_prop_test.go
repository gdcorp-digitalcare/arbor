package jsonschema_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/jsonschema"
)

// Properties of the schema subset: random schemas, values generated FROM
// them, and the round trips through the validator and the tool arguments'
// coercion (domain.CoerceArguments, which reads the same keywords: a
// model's "7" for an integer, a double-encoded object). ARBOR_PROPS_N
// scales the case count and ARBOR_PROPS_SEED replaces the fixed seed; case
// i draws from rand.NewPCG(seed, i).

func propN(t *testing.T, def int) int {
	t.Helper()
	if v := os.Getenv("ARBOR_PROPS_N"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			t.Fatalf("ARBOR_PROPS_N=%q is not a positive count", v)
		}
		return n
	}
	return def
}

func propSeed(t *testing.T, def uint64) uint64 {
	t.Helper()
	if v := os.Getenv("ARBOR_PROPS_SEED"); v != "" {
		s, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			t.Fatalf("ARBOR_PROPS_SEED=%q is not a seed", v)
		}
		return s
	}
	return def
}

// gschema is a generated schema: what it says, so a value can be made from
// it. Exactly one of types, enum and constant decides a node's values.
type gschema struct {
	types      []string
	enum       []any
	constant   any
	hasConst   bool
	props      map[string]*gschema
	required   []string
	addl       int // 0 absent, 1 false, 2 a schema
	addlSchema *gschema
	items      *gschema
	min, max   *big.Int // integers only; for numbers, see numLo/numHi
	numLo      *string  // a decimal minimum of a number
	numHi      *string
	minLen     *int
	maxLen     *int
	pattern    bool // ^[a-z]*$
	minItems   *int
	maxItems   *int
}

func (s *gschema) json() any {
	m := map[string]any{}
	switch {
	case s.enum != nil:
		m["enum"] = s.enum
	case s.hasConst:
		m["const"] = s.constant
	default:
		if len(s.types) == 1 {
			m["type"] = s.types[0]
		} else {
			m["type"] = s.types
		}
	}
	if s.props != nil {
		ps := map[string]any{}
		for k, p := range s.props {
			ps[k] = p.json()
		}
		m["properties"] = ps
	}
	if len(s.required) > 0 {
		m["required"] = s.required
	}
	switch s.addl {
	case 1:
		m["additionalProperties"] = false
	case 2:
		m["additionalProperties"] = s.addlSchema.json()
	}
	if s.items != nil {
		m["items"] = s.items.json()
	}
	if s.min != nil {
		m["minimum"] = json.Number(s.min.String())
	}
	if s.max != nil {
		m["maximum"] = json.Number(s.max.String())
	}
	if s.numLo != nil {
		m["minimum"] = json.Number(*s.numLo)
	}
	if s.numHi != nil {
		m["maximum"] = json.Number(*s.numHi)
	}
	if s.minLen != nil {
		m["minLength"] = *s.minLen
	}
	if s.maxLen != nil {
		m["maxLength"] = *s.maxLen
	}
	if s.pattern {
		m["pattern"] = "^[a-z]*$"
	}
	if s.minItems != nil {
		m["minItems"] = *s.minItems
	}
	if s.maxItems != nil {
		m["maxItems"] = *s.maxItems
	}
	if len(m) == 1 {
		m["description"] = "annotations are ignored"
	}
	return m
}

var allTypes = []string{"object", "array", "string", "integer", "number", "boolean", "null"}

func ip(i int) *int { return &i }

// genSchema is a random schema of the subset.
func genSchema(r *rand.Rand, depth int) *gschema {
	s := &gschema{}
	switch k := r.IntN(12); {
	case k == 0:
		for range 1 + r.IntN(3) {
			s.enum = append(s.enum, genLiteral(r))
		}
		return s
	case k == 1:
		s.hasConst, s.constant = true, genLiteral(r)
		return s
	}
	pool := allTypes
	if depth <= 0 {
		pool = allTypes[2:]
	}
	s.types = []string{pool[r.IntN(len(pool))]}
	if r.IntN(4) == 0 {
		extra := allTypes[r.IntN(len(allTypes))]
		if !slices.Contains(s.types, extra) && (depth > 0 || (extra != "object" && extra != "array")) {
			s.types = append(s.types, extra)
		}
	}
	for _, t := range s.types {
		switch t {
		case "object":
			s.props = map[string]*gschema{}
			for range r.IntN(4) {
				name := []string{"name", "hp", "stats", "tags", "notes", "x"}[r.IntN(6)]
				s.props[name] = genSchema(r, depth-1)
			}
			for name := range s.props {
				if r.IntN(2) == 0 {
					s.required = append(s.required, name)
				}
			}
			slices.Sort(s.required)
			s.addl = r.IntN(3)
			if s.addl == 2 {
				s.addlSchema = genSchema(r, depth-1)
			}
		case "array":
			s.items = genSchema(r, depth-1)
			if r.IntN(2) == 0 {
				s.minItems = ip(r.IntN(3))
			}
			if r.IntN(2) == 0 {
				lo := 0
				if s.minItems != nil {
					lo = *s.minItems
				}
				s.maxItems = ip(lo + r.IntN(3))
			}
		case "string":
			if r.IntN(2) == 0 {
				s.minLen = ip(r.IntN(4))
			}
			if r.IntN(2) == 0 {
				lo := 0
				if s.minLen != nil {
					lo = *s.minLen
				}
				s.maxLen = ip(lo + r.IntN(5))
			}
			s.pattern = r.IntN(3) == 0
		case "integer":
			lo := big.NewInt(r.Int64N(2000) - 1000)
			if r.IntN(2) == 0 {
				s.min = lo
			}
			if r.IntN(2) == 0 {
				s.max = new(big.Int).Add(lo, big.NewInt(r.Int64N(50)))
			}
		case "number":
			if !slices.Contains(s.types, "integer") && r.IntN(2) == 0 {
				lo := fmt.Sprintf("%d.%02d", r.IntN(200)-100, r.IntN(100))
				hi := fmt.Sprintf("%d.%02d", r.IntN(200)+100, r.IntN(100))
				s.numLo, s.numHi = &lo, &hi
			}
		}
	}
	return s
}

func genLiteral(r *rand.Rand) any {
	switch r.IntN(6) {
	case 0:
		return json.Number([]string{"0", "1", "-3", "2.5", "1e2", "100"}[r.IntN(6)])
	case 1:
		return []string{"fighter", "scout", "", "日本"}[r.IntN(4)]
	case 2:
		return r.IntN(2) == 0
	case 3:
		return nil
	case 4:
		return []any{json.Number("1"), "a"}
	}
	return map[string]any{"k": json.Number("1")}
}

// literal spellings of an integer the subset counts as one (12.0 and 1.2e1
// are integers by value).
func intSpelling(r *rand.Rand, v *big.Int) string {
	s := v.String()
	switch r.IntN(4) {
	case 0:
		return s + ".0"
	case 1:
		if v.Sign() != 0 && v.CmpAbs(big.NewInt(1e12)) < 0 {
			// v·10^-1 e1
			neg := v.Sign() < 0
			digits := new(big.Int).Abs(v).String()
			lit := digits[:1] + "." + digits[1:]
			if len(digits) == 1 {
				lit = digits
			}
			lit += "e" + strconv.Itoa(len(digits)-1)
			if neg {
				lit = "-" + lit
			}
			return lit
		}
	}
	return s
}

// genFrom is a value the schema admits.
func genFrom(r *rand.Rand, s *gschema) any {
	switch {
	case s.enum != nil:
		return s.enum[r.IntN(len(s.enum))]
	case s.hasConst:
		return s.constant
	}
	switch t := s.types[r.IntN(len(s.types))]; t {
	case "null":
		return nil
	case "boolean":
		return r.IntN(2) == 0
	case "string":
		lo, hi := 0, 6
		if s.minLen != nil {
			lo = *s.minLen
		}
		if s.maxLen != nil {
			hi = *s.maxLen
		}
		if hi < lo {
			hi = lo
		}
		alphabet := []string{"a", "b", "z", "é", "日", "😀", " ", "\""}
		if s.pattern {
			alphabet = []string{"a", "q", "z"}
		}
		var b strings.Builder
		for range lo + r.IntN(hi-lo+1) {
			b.WriteString(alphabet[r.IntN(len(alphabet))])
		}
		return b.String()
	case "integer":
		lo, hi := big.NewInt(-1000), big.NewInt(1000)
		if s.min != nil {
			lo = s.min
			if s.max == nil {
				hi = new(big.Int).Add(lo, big.NewInt(100))
			}
		}
		if s.max != nil {
			hi = s.max
			if s.min == nil {
				lo = new(big.Int).Sub(hi, big.NewInt(100))
			}
		}
		span := new(big.Int).Sub(hi, lo)
		v := new(big.Int).Add(lo, big.NewInt(r.Int64N(span.Int64()+1))) // spans are small
		return json.Number(intSpelling(r, v))
	case "number":
		if s.min != nil || s.max != nil {
			return genFrom(r, &gschema{types: []string{"integer"}, min: s.min, max: s.max})
		}
		if s.numLo != nil {
			// between the bounds: their integer parts' midpoint
			lo, _ := strconv.ParseFloat(*s.numLo, 64)
			hi, _ := strconv.ParseFloat(*s.numHi, 64)
			return json.Number(strconv.FormatFloat(lo+(hi-lo)*r.Float64(), 'f', -1, 64))
		}
		return json.Number([]string{"0.5", "-3.25", "7", "1e-3", "2.5E2", "-0"}[r.IntN(6)])
	case "array":
		lo, hi := 0, 3
		if s.minItems != nil {
			lo = *s.minItems
		}
		if s.maxItems != nil {
			hi = *s.maxItems
		}
		if hi < lo {
			hi = lo
		}
		out := make([]any, lo+r.IntN(hi-lo+1))
		for i := range out {
			out[i] = genFrom(r, s.items)
		}
		return out
	}
	out := map[string]any{}
	for name, p := range s.props {
		if slices.Contains(s.required, name) || r.IntN(2) == 0 {
			out[name] = genFrom(r, p)
		}
	}
	switch s.addl {
	case 0:
		if r.IntN(3) == 0 {
			out["extra"] = "free"
		}
	case 2:
		if r.IntN(2) == 0 {
			if _, declared := s.props["more"]; !declared {
				out["more"] = genFrom(r, s.addlSchema)
			}
		}
	}
	return out
}

func encode(t *testing.T, v any) json.RawMessage {
	t.Helper()
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		t.Fatalf("encode: %v", err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func decode(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

// equalValue compares JSON values, numbers by exact value.
func equalValue(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		rx, okx := new(big.Rat).SetString(string(x))
		ry, oky := new(big.Rat).SetString(string(y))
		return okx && oky && rx.Cmp(ry) == 0
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !equalValue(x[i], y[i]) {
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
			if !ok || !equalValue(v, w) {
				return false
			}
		}
		return true
	}
	return a == b
}

// mangle is v as a model sends it when the schema lets coercion recover
// it: a number or a boolean as its text, an object or an array as its JSON
// text, wherever the node's type admits that and not a string.
func mangle(t *testing.T, r *rand.Rand, s *gschema, v any) any {
	if s.types == nil || slices.Contains(s.types, "string") {
		return v
	}
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			out[k] = val
			if p, ok := s.props[k]; ok {
				out[k] = mangle(t, r, p, val)
			} else if s.addl == 2 {
				out[k] = mangle(t, r, s.addlSchema, val)
			}
		}
		if r.IntN(3) == 0 {
			return string(encode(t, out))
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = mangle(t, r, s.items, val)
		}
		if r.IntN(3) == 0 {
			return string(encode(t, out))
		}
		return out
	case json.Number:
		if r.IntN(2) == 0 {
			return string(x)
		}
	case bool:
		if r.IntN(2) == 0 {
			return strconv.FormatBool(x)
		}
	}
	return v
}

func problemsAt(ps []jsonschema.Problem) string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Field+":"+p.Code+" ("+p.Message+")")
	}
	return strings.Join(out, "; ")
}

// Every schema the generator makes passes Check, and every value made from
// it validates; tool arguments a model mangled the recoverable ways are
// coerced back to a value equal to the original, which validates; and the
// coercion is idempotent and leaves a valid value equal to itself.
func TestPropValuesFromASchemaValidate(t *testing.T) {
	seed, n := propSeed(t, 0x736368656d61), propN(t, 3000)
	coerced := 0
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		s := genSchema(r, 3)
		schema := encode(t, s.json())
		v := genFrom(r, s)
		value := encode(t, v)
		fail := func(format string, args ...any) {
			t.Helper()
			t.Fatalf("seed %d case %d: %s\n  schema %s\n  value  %s", seed, i, fmt.Sprintf(format, args...), schema, value)
		}
		if err := jsonschema.Check(schema); err != nil {
			fail("Check: %v", err)
		}
		if ps := jsonschema.Validate(schema, value); len(ps) > 0 {
			fail("a value made from the schema is refused: %s", problemsAt(ps))
		}

		// a valid value: coercion keeps it valid and equal
		out, _ := domain.CoerceArguments(schema, value)
		if ps := jsonschema.Validate(schema, out); len(ps) > 0 {
			fail("coerced valid value %s is refused: %s", out, problemsAt(ps))
		}
		if !equalValue(decode(t, out), v) {
			fail("coercion changed a valid value to %s", out)
		}

		// a mangled one: recovered, valid, and coercing again changes nothing
		m := encode(t, mangle(t, r, s, decode(t, value)))
		back, changed := domain.CoerceArguments(schema, m)
		if changed {
			coerced++
		}
		if !equalValue(decode(t, back), v) {
			fail("mangled %s coerced to %s", m, back)
		}
		if ps := jsonschema.Validate(schema, back); len(ps) > 0 {
			fail("mangled %s coerced to %s, refused: %s", m, back, problemsAt(ps))
		}
		again, changedAgain := domain.CoerceArguments(schema, back)
		if changedAgain || !bytes.Equal(again, back) {
			fail("coercion is not idempotent: %s then %s", back, again)
		}
	}
	t.Logf("seed %d: %d schemas, %d mangled values coerced back", seed, n, coerced)
	if coerced == 0 {
		t.Fatalf("the mangler never mangled")
	}
}

// valueOfAnotherType is a value whose JSON type none of types admits ("number"
// admits an integer), ok false when every type is admitted.
func valueOfAnotherType(r *rand.Rand, types []string) (any, string, bool) {
	cands := []struct {
		t string
		v any
	}{{"object", map[string]any{}}, {"array", []any{}}, {"string", "s"}, {"integer", json.Number("3")},
		{"number", json.Number("2.5")}, {"boolean", true}, {"null", nil}}
	r.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })
	for _, c := range cands {
		admitted := slices.Contains(types, c.t) || (c.t == "integer" && slices.Contains(types, "number"))
		if !admitted {
			return c.v, c.t, true
		}
	}
	return nil, "", false
}

// A value whose required field has a type the field's schema does not
// admit is refused with a type problem naming that field (its full path),
// whatever else the value holds; and a value missing a required field is
// refused with a required problem naming it.
func TestPropAWrongTypedRequiredFieldIsNamed(t *testing.T) {
	seed, n := propSeed(t, 0x7265717569726564), propN(t, 3000)
	tried := 0
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		inner := genSchema(r, 2)
		inner.types, inner.enum, inner.hasConst = []string{"object"}, nil, false
		if inner.props == nil {
			inner.props = map[string]*gschema{}
		}
		field := []string{"name", "hp", "stats", "tags", "notes", "x"}[r.IntN(6)]
		if inner.props[field] == nil || inner.props[field].types == nil {
			inner.props[field] = genSchema(r, 1)
			for inner.props[field].types == nil {
				inner.props[field] = genSchema(r, 1)
			}
		}
		if !slices.Contains(inner.required, field) {
			inner.required = append(inner.required, field)
			slices.Sort(inner.required)
		}
		// nest it once, half the time, under a required "outer"
		s, path := inner, field
		if r.IntN(2) == 0 {
			s = &gschema{types: []string{"object"}, props: map[string]*gschema{"outer": inner}, required: []string{"outer"}, addl: r.IntN(3)}
			if s.addl == 2 {
				s.addlSchema = genSchema(r, 1)
			}
			path = "outer." + field
		}
		schema := encode(t, s.json())
		v := genFrom(r, s).(map[string]any)
		target := v
		if path != field {
			target = v["outer"].(map[string]any)
		}
		bad, badType, ok := valueOfAnotherType(r, inner.props[field].types)
		if !ok {
			continue
		}
		tried++
		target[field] = bad
		value := encode(t, v)
		ps := jsonschema.Validate(schema, value)
		found := false
		for _, p := range ps {
			if p.Field == path && p.Code == "type" && strings.Contains(p.Message, path) {
				found = true
			}
		}
		if !found {
			t.Fatalf("seed %d case %d: %s set to a %s: problems %q\n  schema %s\n  value  %s", seed, i, path, badType, problemsAt(ps), schema, value)
		}
		delete(target, field)
		value = encode(t, v)
		ps = jsonschema.Validate(schema, value)
		found = false
		for _, p := range ps {
			if p.Field == path && p.Code == "required" {
				found = true
			}
		}
		if !found {
			t.Fatalf("seed %d case %d: %s missing: problems %q\n  schema %s\n  value  %s", seed, i, path, problemsAt(ps), schema, value)
		}
	}
	t.Logf("seed %d: %d wrong-typed required fields", seed, tried)
}

// A value just past an integer bound is refused, naming the bound, and one
// on the bound is accepted. Bounds stay below 2^64 here: past it the
// validator compares in 64-bit floats and lets a value one past the bound
// through (TestPropIntegerBoundsPast64Bits, skipped; see the report).
func TestPropIntegerBoundsAreExact(t *testing.T) {
	seed, n := propSeed(t, 0x626f756e64), propN(t, 3000)
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		checkIntegerBounds(t, seed, i, r, false)
	}
}

// An integer bound past 2^64 is compared exactly: maximum
// 18446744073709551616 refuses 18446744073709551617.
func TestPropIntegerBoundsPast64Bits(t *testing.T) {
	seed, n := propSeed(t, 0x626f756e64), propN(t, 3000)
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		checkIntegerBounds(t, seed, i, r, true)
	}
}

func checkIntegerBounds(t *testing.T, seed uint64, i int, r *rand.Rand, past64 bool) {
	t.Helper()
	b := new(big.Int).Add(big.NewInt(r.Int64N(1<<40)-(1<<39)), big.NewInt(0))
	if past64 {
		b = new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 64+uint(r.IntN(60))), big.NewInt(r.Int64N(1000)-500))
	}
	one := big.NewInt(1)
	for _, c := range []struct {
		keyword, code string
		value         *big.Int
		ok            bool
	}{
		{"maximum", "maximum", b, true},
		{"maximum", "maximum", new(big.Int).Add(b, one), false},
		{"minimum", "minimum", b, true},
		{"minimum", "minimum", new(big.Int).Sub(b, one), false},
	} {
		schema := json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{"hp":{"type":"integer","%s":%s}}}`, c.keyword, b))
		value := json.RawMessage(fmt.Sprintf(`{"hp":%s}`, c.value))
		ps := jsonschema.Validate(schema, value)
		refused := len(ps) == 1 && ps[0].Field == "hp" && ps[0].Code == c.code
		if c.ok && len(ps) > 0 || !c.ok && !refused {
			t.Fatalf("seed %d case %d: %s %s, value %s: problems %q", seed, i, c.keyword, b, c.value, problemsAt(ps))
		}
	}
}

// Check refuses a schema whose required names a property that
// additionalProperties false forbids (no value could satisfy it), and only
// that: with or without a properties keyword, at any depth.
func TestPropCheckRefusesAnUnsatisfiableRequired(t *testing.T) {
	seed, n := propSeed(t, 0x756e736174), propN(t, 3000)
	names := []string{"a", "b", "c"}
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		obj := map[string]any{"type": "object"}
		var props []string
		if r.IntN(3) > 0 {
			ps := map[string]any{}
			for _, k := range names {
				if r.IntN(2) == 0 {
					ps[k] = map[string]any{"type": "integer"}
					props = append(props, k)
				}
			}
			obj["properties"] = ps
		}
		var required []string
		for _, k := range names {
			if r.IntN(2) == 0 {
				required = append(required, k)
			}
		}
		if required != nil {
			obj["required"] = required
		}
		closed := r.IntN(2) == 0
		if closed {
			obj["additionalProperties"] = false
		} else if r.IntN(2) == 0 {
			obj["additionalProperties"] = true
		}
		unsatisfiable := false
		for _, k := range required {
			if closed && !slices.Contains(props, k) {
				unsatisfiable = true
			}
		}
		schema := map[string]any(obj)
		if r.IntN(2) == 0 {
			schema = map[string]any{"type": "object", "properties": map[string]any{"inner": obj}}
		}
		raw := encode(t, schema)
		if err := jsonschema.Check(raw); (err != nil) != unsatisfiable {
			t.Fatalf("seed %d case %d: Check(%s) = %v, unsatisfiable %v", seed, i, raw, err, unsatisfiable)
		}
	}
}
