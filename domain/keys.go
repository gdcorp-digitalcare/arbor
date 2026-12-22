package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Flat keys (docs/2026-10-23-design-overlay.md §3.1): the configuration is one JSON
// document (AppSettings) whose leaves are addressed by dotted keys, the
// path from the document's root to the leaf, a map's entry name being a
// segment of its own: actor.support.model.model, role.customer,
// prompt.style, schedule.nightly.spec, app.budget.session_micros. A list
// (app.caps, role.<r>) is one leaf, as is a scalar, a
// null and an empty object; a prompt's value (prompt.<id>, a pointer or
// {"text": ...}) is a leaf whatever its form.
//
// Escaping: a segment holding a dot or a backslash writes it after a
// backslash ("\." and "\\"). The names a key is built from in practice
// never hold one (actor, role, prompt, tool, var and schedule
// names and model roles are drawn from alphabets without a dot); the rule
// is there for the opaque maps below them (a header's name, a model's
// options, a per-turn cap's tool pattern), so every document flattens and
// unflattens to itself.

// KeyPrefixPrompt is the prompts' container in the key space: a key
// directly below it (prompt.<id>) is a leaf.
const KeyPrefixPrompt = "prompt"

// Flatten is doc (a JSON object: a configuration document, or a part of
// one) as its flat keys, each the dotted path to a leaf with the leaf's
// JSON. The record's members (RecordKeys) are not keys. A doc that is
// empty or null has none; one that is not a JSON object is an error.
func Flatten(doc json.RawMessage) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	trimmed := bytes.TrimSpace(doc)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return out, nil
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return nil, fmt.Errorf("a configuration document is a JSON object: %w", err)
	}
	for _, k := range RecordKeys() {
		delete(root, k)
	}
	if err := flattenInto(out, nil, root); err != nil {
		return nil, err
	}
	return out, nil
}

func flattenInto(out map[string]json.RawMessage, path []string, obj map[string]json.RawMessage) error {
	for name, raw := range obj {
		p := append(append([]string(nil), path...), name)
		member, isObject, err := objectOf(raw)
		if err != nil {
			return err
		}
		if !isObject || len(member) == 0 || (len(p) == 2 && p[0] == KeyPrefixPrompt) {
			out[JoinKey(p...)] = compactJSON(raw)
			continue
		}
		if err := flattenInto(out, p, member); err != nil {
			return err
		}
	}
	return nil
}

// objectOf decodes raw as an object when it is one.
func objectOf(raw json.RawMessage) (map[string]json.RawMessage, bool, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || t[0] != '{' {
		return nil, false, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(t, &m); err != nil {
		return nil, false, fmt.Errorf("decode a configuration object: %w", err)
	}
	return m, true, nil
}

func compactJSON(raw json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return append(json.RawMessage(nil), raw...)
	}
	return json.RawMessage(b.Bytes())
}

// Unflatten is keys (flat keys to JSON values, as Flatten gives them or an
// overlay holds them) as the nested document they address: each key's
// value at its path, objects made along the way. A key may address an
// object another key goes inside (actor.a.model and actor.a.model.model):
// the shorter is put first and the longer merged into it. A key that is
// malformed (an empty segment, a dangling escape), a value that is not
// JSON, or a key whose path runs through a value that is not an object is
// an error. No keys is {}.
func Unflatten(keys map[string]json.RawMessage) (json.RawMessage, error) {
	root := map[string]any{}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Slice(names, func(i, j int) bool {
		if a, b := strings.Count(names[i], "."), strings.Count(names[j], "."); a != b {
			return a < b
		}
		return names[i] < names[j]
	})
	for _, k := range names {
		path, err := SplitKey(k)
		if err != nil {
			return nil, err
		}
		var v any
		if err := json.Unmarshal(keys[k], &v); err != nil {
			return nil, fmt.Errorf("key %s: the value is not JSON: %w", k, err)
		}
		node := root
		for i, seg := range path[:len(path)-1] {
			next, ok := node[seg]
			if !ok || next == nil {
				m := map[string]any{}
				node[seg] = m
				node = m
				continue
			}
			m, ok := next.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("key %s: %s is not an object", k, JoinKey(path[:i+1]...))
			}
			node = m
		}
		last := path[len(path)-1]
		if prev, ok := node[last].(map[string]any); ok {
			if m, ok := v.(map[string]any); ok {
				node[last] = mergeObjects(prev, m)
				continue
			}
		}
		node[last] = v
	}
	raw, err := json.Marshal(root)
	if err != nil {
		return nil, fmt.Errorf("encode the configuration document: %w", err)
	}
	return raw, nil
}

// mergeObjects is b merged over a (RFC 7386: an object merges member by
// member, anything else replaces; a null is kept, so the merge into a
// document removes the member).
func mergeObjects(a, b map[string]any) map[string]any {
	for k, bv := range b {
		am, aObj := a[k].(map[string]any)
		bm, bObj := bv.(map[string]any)
		if aObj && bObj {
			a[k] = mergeObjects(am, bm)
			continue
		}
		a[k] = bv
	}
	return a
}

// mergePatch is RFC 7386's merge of patch over target: an object merges
// member by member, a null member removes it, anything else replaces.
func mergePatch(target, patch any) any {
	pm, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	tm, ok := target.(map[string]any)
	if !ok {
		tm = map[string]any{}
	}
	for k, v := range pm {
		if v == nil {
			delete(tm, k)
			continue
		}
		tm[k] = mergePatch(tm[k], v)
	}
	return tm
}

// JoinKey is the flat key of the path's segments, each escaped.
func JoinKey(segments ...string) string {
	parts := make([]string, len(segments))
	for i, s := range segments {
		parts[i] = escapeSegment(s)
	}
	return strings.Join(parts, ".")
}

// SplitKey is a flat key's segments, unescaped; an empty key, an empty
// segment or a backslash escaping anything but a dot or a backslash is an
// error.
func SplitKey(key string) ([]string, error) {
	if key == "" {
		return nil, fmt.Errorf("a key is not empty")
	}
	var out []string
	var cur strings.Builder
	for i := 0; i < len(key); i++ {
		switch c := key[i]; c {
		case '\\':
			if i+1 >= len(key) || (key[i+1] != '.' && key[i+1] != '\\') {
				return nil, fmt.Errorf("key %q: a backslash escapes a dot or a backslash", key)
			}
			cur.WriteByte(key[i+1])
			i++
		case '.':
			if cur.Len() == 0 {
				return nil, fmt.Errorf("key %q has an empty segment", key)
			}
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() == 0 {
		return nil, fmt.Errorf("key %q has an empty segment", key)
	}
	return append(out, cur.String()), nil
}

func escapeSegment(s string) string {
	if !strings.ContainsAny(s, `.\`) {
		return s
	}
	return strings.NewReplacer(`\`, `\\`, `.`, `\.`).Replace(s)
}
