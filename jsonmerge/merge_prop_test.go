package jsonmerge_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/loaapp/arbor/jsonmerge"
)

// Properties of Apply, RFC 7386's merge patch, over random JSON values.
// ARBOR_PROPS_N scales the case count and ARBOR_PROPS_SEED replaces the
// fixed seed; case i draws from rand.NewPCG(seed, i), so a failure names
// the pair that replays it.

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

// keys are few, so a target and a patch share them often.
var keys = []string{"a", "b", "c", "hp", "stats", "é", ""}

var numbers = []string{
	"0", "-0", "1", "-7", "12", "3.5", "-0.25", "1e3", "2E-2", "9007199254740993", "-9223372036854775809",
	"123456789012345678901234567890", "0.1000000000000000055511151231257827",
}

var stringsPool = []string{"", "x", "Ana", "rope", "<b>", "a\"b", "line\nbreak", "İ", "日本", " ", "null"}

// genValue is a random JSON value; nulls says whether a null may appear as
// an object's member (a null in an array is always allowed: arrays are
// replaced whole, never merged).
func genValue(r *rand.Rand, depth int, nulls bool) any {
	n := 6
	if depth <= 0 {
		n = 4
	}
	switch r.IntN(n) {
	case 0:
		return json.Number(numbers[r.IntN(len(numbers))])
	case 1:
		return stringsPool[r.IntN(len(stringsPool))]
	case 2:
		return r.IntN(2) == 0
	case 3:
		if nulls {
			return nil
		}
		return json.Number("1")
	case 4:
		out := make([]any, r.IntN(4))
		for i := range out {
			out[i] = genValue(r, depth-1, true)
		}
		return out
	}
	return genObject(r, depth-1, nulls)
}

func genObject(r *rand.Rand, depth int, nulls bool) map[string]any {
	out := map[string]any{}
	for range r.IntN(5) {
		k := keys[r.IntN(len(keys))]
		v := genValue(r, depth, nulls)
		if v == nil && !nulls {
			continue
		}
		out[k] = v
	}
	return out
}

func enc(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

func dec(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

// same compares decoded values exactly: a number by its literal, so a
// rounded number is a difference.
func same(a, b any) bool { return reflect.DeepEqual(a, b) }

// hasNullMember reports a null as an object's member anywhere outside an
// array.
func hasNullMember(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	for _, x := range m {
		if x == nil || hasNullMember(x) {
			return true
		}
	}
	return false
}

// diff is a patch that takes a to b (b has no null member): a key of a that
// b lacks is null, an object in both is diffed, anything else that differs
// is b's.
func diff(a, b any) any {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if !bok {
		return b
	}
	if !aok {
		am = map[string]any{}
	}
	out := map[string]any{}
	for k := range am {
		if _, ok := bm[k]; !ok {
			out[k] = nil
		}
	}
	for k, bv := range bm {
		av, ok := am[k]
		switch {
		case !ok:
			out[k] = bv
		case isObject(av) && isObject(bv):
			if d := diff(av, bv).(map[string]any); len(d) > 0 {
				out[k] = d
			}
		case !reflect.DeepEqual(av, bv):
			out[k] = bv
		}
	}
	return out
}

func isObject(v any) bool { _, ok := v.(map[string]any); return ok }

func TestPropMergePatch(t *testing.T) {
	seed, n := propSeed(t, 0x6d65726765), propN(t, 5000)
	apply := func(target, patch json.RawMessage) any {
		t.Helper()
		got, err := jsonmerge.Apply(target, patch)
		if err != nil {
			t.Fatalf("Apply(%s, %s): %v", target, patch, err)
		}
		return dec(t, got)
	}
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		x := genValue(r, 3, true)
		obj := genObject(r, 3, true)
		clean := genObject(r, 3, false) // no null member anywhere
		patch := genValue(r, 3, true)
		b := genValue(r, 3, false)
		if r.IntN(2) == 0 {
			b = genObject(r, 3, false)
		}
		fail := func(format string, args ...any) {
			t.Helper()
			t.Fatalf("seed %d case %d: %s\n  x=%s\n  obj=%s\n  clean=%s\n  patch=%s\n  b=%s", seed, i, fmt.Sprintf(format, args...),
				enc(t, x), enc(t, obj), enc(t, clean), enc(t, patch), enc(t, b))
		}
		X, O, C, P, B := enc(t, x), enc(t, obj), enc(t, clean), enc(t, patch), enc(t, b)

		// the empty patch leaves an object as it is, and makes anything else {}
		if got := apply(O, json.RawMessage(`{}`)); !same(got, dec(t, O)) {
			fail("Apply(obj, {}) = %s", enc(t, got))
		}
		if !isObject(x) {
			if got := apply(X, json.RawMessage(`{}`)); !same(got, map[string]any{}) {
				fail("Apply(non-object, {}) = %s, want {}", enc(t, got))
			}
		}

		// an object without null members patched with itself is itself
		if got := apply(C, C); !same(got, dec(t, C)) {
			fail("Apply(clean, clean) = %s", enc(t, got))
		}

		// a patch applied twice is a patch applied once
		once := enc(t, apply(X, P))
		if twice := apply(once, P); !same(twice, dec(t, once)) {
			fail("not idempotent: once %s, twice %s", once, enc(t, twice))
		}
		onceO := enc(t, apply(O, P))
		if twice := apply(onceO, P); !same(twice, dec(t, onceO)) {
			fail("not idempotent on an object: once %s, twice %s", onceO, enc(t, twice))
		}

		// a null in the patch removes its key; the patch's nulls never land
		if pm, ok := patch.(map[string]any); ok {
			res := apply(O, P).(map[string]any)
			checkRemoved(t, fail, res, pm)
			if !hasNullMember(obj) && hasNullMember(res) {
				fail("a null from the patch landed in the result %s", enc(t, res))
			}
		}
		if !hasNullMember(clean) {
			if res := apply(C, P); hasNullMember(res) && !hasNullMember(patch) {
				fail("a null appeared from nowhere: %s", enc(t, res))
			}
			if res := apply(C, P); isObject(patch) && hasNullMember(res) {
				fail("a null from the patch landed in the result %s", enc(t, res))
			}
		}

		// round trip: the diff of a to b, applied to a, is b
		for _, a := range []any{x, obj, clean} {
			d := diff(a, b)
			if got := apply(enc(t, a), enc(t, d)); !same(got, dec(t, B)) {
				fail("Apply(a, diff(a, b)) = %s, want b; a=%s diff=%s", enc(t, got), enc(t, a), enc(t, d))
			}
		}

		// what the patch does not name is untouched, numbers to the digit
		if pm, ok := patch.(map[string]any); ok {
			res := apply(O, P).(map[string]any)
			for k, v := range obj {
				if _, named := pm[k]; !named && !same(res[k], dec(t, enc(t, v))) {
					fail("key %q not in the patch changed: %s", k, enc(t, res[k]))
				}
			}
		}
	}
	t.Logf("seed %d: %d cases", seed, n)
}

func checkRemoved(t *testing.T, fail func(string, ...any), res, patch map[string]any) {
	t.Helper()
	for k, v := range patch {
		if v == nil {
			if _, ok := res[k]; ok {
				fail("key %q nulled by the patch is still there", k)
			}
			continue
		}
		if sub, ok := v.(map[string]any); ok {
			got, ok := res[k].(map[string]any)
			if !ok {
				fail("key %q patched with an object is %v", k, res[k])
			}
			checkRemoved(t, fail, got, sub)
		}
	}
}

// Any JSON text Apply accepts is also what it returns: valid JSON, one
// value; whitespace and key order in the inputs make no difference.
func TestPropMergePatchIgnoresFormatting(t *testing.T) {
	seed, n := propSeed(t, 0x666d74), propN(t, 2000)
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		x, p := genValue(r, 3, true), genValue(r, 3, true)
		X, P := enc(t, x), enc(t, p)
		var ix, ip bytes.Buffer
		_ = json.Indent(&ix, X, "", strings.Repeat(" ", r.IntN(3)))
		_ = json.Indent(&ip, P, "\t", "  ")
		a, err := jsonmerge.Apply(X, P)
		if err != nil {
			t.Fatalf("seed %d case %d: %v", seed, i, err)
		}
		b, err := jsonmerge.Apply(ix.Bytes(), ip.Bytes())
		if err != nil {
			t.Fatalf("seed %d case %d: indented: %v", seed, i, err)
		}
		if !json.Valid(a) || !same(dec(t, a), dec(t, b)) {
			t.Fatalf("seed %d case %d: %s vs indented %s", seed, i, a, b)
		}
	}
}
