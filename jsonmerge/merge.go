package jsonmerge

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// MergePatch applies a JSON Merge Patch (RFC 7386) to target and returns
// the result. A patch that is an object merges into the target key by key
// (a target that is not an object is treated as {}): a null value deletes
// the key, an object value merges recursively, anything else (arrays
// included) replaces. A patch that is not an object replaces the target
// whole. An empty target is null. Structured named artifacts are updated
// this way (model.md §9 "Artifacts"): the result is validated against the
// kind's schema after application.
func Apply(target, patch json.RawMessage) (json.RawMessage, error) {
	var p any
	if err := decodeValue(patch, &p); err != nil {
		return nil, fmt.Errorf("patch: %w", err)
	}
	var t any
	if len(bytes.TrimSpace(target)) > 0 {
		if err := decodeValue(target, &t); err != nil {
			return nil, fmt.Errorf("target: %w", err)
		}
	}
	return json.Marshal(mergeValue(t, p))
}

func mergeValue(target, patch any) any {
	pobj, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	tobj, ok := target.(map[string]any)
	if !ok {
		tobj = map[string]any{}
	}
	out := make(map[string]any, len(tobj)+len(pobj))
	for k, v := range tobj {
		out[k] = v
	}
	for k, v := range pobj {
		if v == nil {
			delete(out, k)
			continue
		}
		out[k] = mergeValue(out[k], v)
	}
	return out
}

// decodeValue decodes one JSON value, keeping numbers exact
// (json.Number) so a patch never rounds an integer it does not touch.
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

// Diff is the merge patch (RFC 7386) that takes before to after: Apply of
// it over before is after. A key before has and after lacks is null, an
// object on both sides is diffed key by key, anything else that differs
// (arrays included) is after's value whole. Exact is false when no merge
// patch can say after: an object member after sets to null where the patch
// carries it (a merge patch's null deletes), so Apply would drop the
// member. Two equal documents diff to {}.
func Diff(before, after json.RawMessage) (patch json.RawMessage, exact bool, err error) {
	var a, b any
	if len(bytes.TrimSpace(before)) > 0 {
		if err := decodeValue(before, &a); err != nil {
			return nil, false, fmt.Errorf("before: %w", err)
		}
	}
	if err := decodeValue(after, &b); err != nil {
		return nil, false, fmt.Errorf("after: %w", err)
	}
	exact = true
	out, err := json.Marshal(diffValue(a, b, &exact))
	return out, exact, err
}

func diffValue(a, b any, exact *bool) any {
	bm, bok := b.(map[string]any)
	if !bok {
		return b
	}
	am, aok := a.(map[string]any)
	if !aok {
		// a patch object over a non-object merges into {}: every key of
		// after is said whole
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
			out[k] = carried(bv, exact)
		case isObject(av) && isObject(bv):
			if d := diffValue(av, bv, exact).(map[string]any); len(d) > 0 {
				out[k] = d
			}
		case !sameValue(av, bv):
			out[k] = carried(bv, exact)
		}
	}
	return out
}

// carried is a value the patch carries whole; a null in it (or as it) is
// one the patch cannot set.
func carried(v any, exact *bool) any {
	if hasNull(v) {
		*exact = false
	}
	return v
}

func hasNull(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case map[string]any:
		for _, e := range x {
			if hasNull(e) {
				return true
			}
		}
	}
	return false
}

func isObject(v any) bool { _, ok := v.(map[string]any); return ok }

func sameValue(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}
