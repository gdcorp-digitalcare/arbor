package jsonschema_test

import (
	"encoding/json"
	"math/rand/v2"
	"testing"
	"unicode/utf8"

	"github.com/loaapp/arbor/jsonschema"
)

// fuzzRand is the tests' seeded source of draws.
type fuzzRand struct{ r *rand.Rand }

func newFuzzRand(seed uint64) fuzzRand { return fuzzRand{rand.New(rand.NewPCG(seed, 7))} }

func (f fuzzRand) Intn(n int) int { return f.r.IntN(n) }

var fuzzValidSchemas = map[string]string{
	"string":            `{"type":"string"}`,
	"string bounded":    `{"type":"string","minLength":3,"maxLength":5}`,
	"string long min":   `{"type":"string","minLength":40}`,
	"pattern":           `{"type":"string","pattern":"^[a-z]{3}$"}`,
	"pattern digits":    `{"type":"string","pattern":"^[0-9]+$","minLength":2}`,
	"integer":           `{"type":"integer"}`,
	"integer bounded":   `{"type":"integer","minimum":-3,"maximum":3}`,
	"integer min":       `{"type":"integer","minimum":100000}`,
	"integer max":       `{"type":"integer","maximum":-100000}`,
	"integer huge":      `{"type":"integer","minimum":1e30,"maximum":1e30}`,
	"integer decimal":   `{"type":"integer","minimum":0.5,"maximum":1.5}`,
	"number":            `{"type":"number"}`,
	"number bounded":    `{"type":"number","minimum":0.25,"maximum":0.75}`,
	"number min":        `{"type":"number","minimum":2.5}`,
	"number max":        `{"type":"number","maximum":-2.5}`,
	"boolean":           `{"type":"boolean"}`,
	"null":              `{"type":"null"}`,
	"type array":        `{"type":["string","null","integer"]}`,
	"enum":              `{"enum":["a",2,null,{"k":[1]}]}`,
	"enum typed":        `{"type":"string","enum":["a",2,"b"]}`,
	"const":             `{"const":{"a":[1,2.5,"x"]}}`,
	"array":             `{"type":"array","items":{"type":"integer"}}`,
	"array min":         `{"type":"array","items":{"type":"string"},"minItems":7}`,
	"array bounded":     `{"type":"array","items":{"type":"boolean"},"minItems":1,"maxItems":2}`,
	"array empty only":  `{"type":"array","maxItems":0}`,
	"object":            `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"integer","minimum":1}},"required":["a"]}`,
	"object addl false": `{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}`,
	"object addl":       `{"type":"object","additionalProperties":{"type":"integer"}}`,
	"required unknown":  `{"type":"object","required":["x"],"additionalProperties":{"type":"boolean"}}`,
	"nested":            `{"type":"object","properties":{"xs":{"type":"array","items":{"type":"object","properties":{"n":{"type":"number"}},"required":["n"]},"minItems":2}},"required":["xs"]}`,
	"no type":           `{"description":"anything"}`,
	"no type, props":    `{"properties":{"a":{"type":"string"}},"required":["a"]}`,
	"annotations":       `{"type":"string","format":"email","title":"t","default":"x"}`,
}

func TestFuzzOutputValidates(t *testing.T) {
	for name, s := range fuzzValidSchemas {
		t.Run(name, func(t *testing.T) {
			for seed := range uint64(60) {
				v, err := jsonschema.Fuzz(json.RawMessage(s), newFuzzRand(seed))
				if err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
				if ps := jsonschema.Validate(json.RawMessage(s), v); len(ps) > 0 {
					t.Fatalf("seed %d: %s is refused: %s", seed, v, problemsAt(ps))
				}
			}
		})
	}
}

func TestFuzzBoundsOfStringsAndArrays(t *testing.T) {
	for seed := range uint64(100) {
		v, err := jsonschema.Fuzz(json.RawMessage(`{"type":"string"}`), newFuzzRand(seed))
		if err != nil {
			t.Fatal(err)
		}
		var s string
		_ = json.Unmarshal(v, &s)
		if utf8.RuneCountInString(s) > 16 {
			t.Fatalf("a string of %d characters: %q", len(s), s)
		}
		v, err = jsonschema.Fuzz(json.RawMessage(`{"type":"array","items":{"type":"null"}}`), newFuzzRand(seed))
		if err != nil {
			t.Fatal(err)
		}
		var a []any
		_ = json.Unmarshal(v, &a)
		if len(a) > 4 {
			t.Fatalf("an array of %d items", len(a))
		}
	}
}

func TestFuzzDrawsEveryEnumMember(t *testing.T) {
	seen := map[string]bool{}
	for seed := range uint64(200) {
		v, err := jsonschema.Fuzz(json.RawMessage(`{"enum":["a","b","c"]}`), newFuzzRand(seed))
		if err != nil {
			t.Fatal(err)
		}
		seen[string(v)] = true
	}
	if len(seen) != 3 {
		t.Fatalf("saw %v", seen)
	}
}

func TestFuzzIsDeterministic(t *testing.T) {
	for name, s := range fuzzValidSchemas {
		for seed := range uint64(10) {
			a, errA := jsonschema.Fuzz(json.RawMessage(s), newFuzzRand(seed))
			b, errB := jsonschema.Fuzz(json.RawMessage(s), newFuzzRand(seed))
			if errA != nil || errB != nil || string(a) != string(b) {
				t.Fatalf("%s seed %d: %s / %s (%v, %v)", name, seed, a, b, errA, errB)
			}
		}
	}
	for name, s := range fuzzInvalidSchemas {
		for seed := range uint64(10) {
			a, errA := jsonschema.FuzzInvalid(json.RawMessage(s), newFuzzRand(seed))
			b, errB := jsonschema.FuzzInvalid(json.RawMessage(s), newFuzzRand(seed))
			if errA != nil || errB != nil || string(a) != string(b) {
				t.Fatalf("invalid %s seed %d: %s / %s (%v, %v)", name, seed, a, b, errA, errB)
			}
		}
	}
}

func TestFuzzVariesWithTheDraws(t *testing.T) {
	seen := map[string]bool{}
	for seed := range uint64(30) {
		v, err := jsonschema.Fuzz(json.RawMessage(`{"type":"integer"}`), newFuzzRand(seed))
		if err != nil {
			t.Fatal(err)
		}
		seen[string(v)] = true
	}
	if len(seen) < 5 {
		t.Fatalf("only %d distinct values", len(seen))
	}
}

func TestFuzzErrors(t *testing.T) {
	for name, s := range map[string]string{
		"not json":            `{`,
		"not an object":       `true`,
		"unknown keyword":     `{"anyOf":[{"type":"string"}]}`,
		"unknown type":        `{"type":"text"}`,
		"empty range":         `{"type":"integer","minimum":5,"maximum":1}`,
		"no integer in range": `{"type":"integer","minimum":1.2,"maximum":1.8}`,
		"length range":        `{"type":"string","minLength":5,"maxLength":2}`,
		"enum outside type":   `{"type":"integer","enum":["a"]}`,
		"pattern not found":   `{"type":"string","pattern":"^never-found-[0-9]{9}-x$"}`,
		"required not valid":  `{"type":"object","properties":{"a":{"type":"integer","minimum":3,"maximum":1}},"required":["a"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if v, err := jsonschema.Fuzz(json.RawMessage(s), newFuzzRand(1)); err == nil {
				t.Fatalf("got %s, want an error", v)
			}
		})
	}
}

func TestFuzzPatternWithEnumUsesTheEnum(t *testing.T) {
	s := `{"type":"string","pattern":"^never-found-[0-9]{9}$","enum":["never-found-123456789"]}`
	v, err := jsonschema.Fuzz(json.RawMessage(s), newFuzzRand(1))
	if err != nil || string(v) != `"never-found-123456789"` {
		t.Fatalf("%s, %v", v, err)
	}
}

var fuzzInvalidSchemas = map[string]string{
	"string":          `{"type":"string"}`,
	"integer":         `{"type":"integer"}`,
	"number":          `{"type":"number"}`,
	"boolean":         `{"type":"boolean"}`,
	"null":            `{"type":"null"}`,
	"type array":      `{"type":["string","null"]}`,
	"enum":            `{"enum":["a","b",3]}`,
	"const":           `{"const":"x"}`,
	"minimum":         `{"type":"number","minimum":10}`,
	"minimum int":     `{"type":"integer","minimum":2.5}`,
	"maximum":         `{"type":"integer","maximum":-4}`,
	"minLength":       `{"type":"string","minLength":4}`,
	"maxLength":       `{"type":"string","maxLength":3}`,
	"pattern":         `{"type":"string","pattern":"^[a-z]+$"}`,
	"minItems":        `{"type":"array","minItems":2,"items":{"type":"integer"}}`,
	"maxItems":        `{"type":"array","maxItems":1,"items":{"type":"integer"}}`,
	"items":           `{"type":"array","items":{"type":"integer"}}`,
	"numeric no type": `{"minimum":3}`,
	"object":          `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"integer"}},"required":["a","b"],"additionalProperties":false}`,
	"object no type":  `{"properties":{"a":{"type":"string"}},"required":["a"]}`,
	"addl schema":     `{"type":"object","additionalProperties":{"type":"integer"}}`,
	"nested":          `{"type":"object","properties":{"o":{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}},"required":["o"]}`,
}

func TestFuzzInvalidBreaksTheSchema(t *testing.T) {
	for name, s := range fuzzInvalidSchemas {
		t.Run(name, func(t *testing.T) {
			for seed := range uint64(60) {
				v, err := jsonschema.FuzzInvalid(json.RawMessage(s), newFuzzRand(seed))
				if err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
				if ps := jsonschema.Validate(json.RawMessage(s), v); len(ps) == 0 {
					t.Fatalf("seed %d: %s is valid", seed, v)
				}
			}
		})
	}
}

func TestFuzzInvalidBreaksAnObjectEveryWay(t *testing.T) {
	s := json.RawMessage(`{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}`)
	codes := map[string]bool{}
	for seed := range uint64(200) {
		v, err := jsonschema.FuzzInvalid(s, newFuzzRand(seed))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range jsonschema.Validate(s, v) {
			codes[p.Code] = true
		}
	}
	for _, want := range []string{"type", "required", "unknown_property"} {
		if !codes[want] {
			t.Errorf("never broke by %s; saw %v", want, codes)
		}
	}
}

func TestFuzzInvalidAdmittingEverythingIsAnError(t *testing.T) {
	for _, s := range []string{`{}`, `{"description":"any"}`, `true`, `{"type":["string","number","integer","boolean","null","array","object"]}`, `{`} {
		if v, err := jsonschema.FuzzInvalid(json.RawMessage(s), newFuzzRand(1)); err == nil {
			t.Errorf("%s: got %s, want an error", s, v)
		}
	}
}

func TestPropFuzzAgainstGeneratedSchemas(t *testing.T) {
	seed, n := propSeed(t, 0x66757a7a), propN(t, 2000)
	broke := 0
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		schema := encode(t, genSchema(r, 3).json())
		f := newFuzzRand(seed + uint64(i))
		v, err := jsonschema.Fuzz(schema, f)
		if err != nil {
			t.Fatalf("seed %d case %d: Fuzz: %v\n  schema %s", seed, i, err, schema)
		}
		if ps := jsonschema.Validate(schema, v); len(ps) > 0 {
			t.Fatalf("seed %d case %d: Fuzz made %s, refused: %s\n  schema %s", seed, i, v, problemsAt(ps), schema)
		}
		bad, err := jsonschema.FuzzInvalid(schema, f)
		if err != nil {
			continue
		}
		broke++
		if ps := jsonschema.Validate(schema, bad); len(ps) == 0 {
			t.Fatalf("seed %d case %d: FuzzInvalid made %s, which is valid\n  schema %s", seed, i, bad, schema)
		}
	}
	t.Logf("seed %d: %d schemas, %d broken", seed, n, broke)
	if broke < n/2 {
		t.Fatalf("FuzzInvalid broke only %d of %d", broke, n)
	}
}
