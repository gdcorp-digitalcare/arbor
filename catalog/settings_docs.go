package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/jsonmerge"
)

// Settings as three documents (docs/2026-10-10-design-application.md §5): an app's
// settings are the RFC 7386 merge of its defaults (the builder's, carried
// by every deploy from arbor.yaml), its environment values (the node's
// own, never in the repository) and its overrides (the operator's, from
// the console), in that order. Each document is a partial
// domain.AppSettings in its JSON form, with its own version; the effective
// settings are what a revision snapshots and a session runs on.

// SettingsKind names one of an app's settings documents.
type SettingsKind string

// The settings documents, in merge order (SettingsKinds).
const (
	SettingsDefaults    SettingsKind = "defaults"
	SettingsEnvironment SettingsKind = "environment"
	SettingsOverrides   SettingsKind = "overrides"
)

// SettingsKinds is every kind in merge order: defaults, environment,
// overrides.
func SettingsKinds() []SettingsKind {
	return []SettingsKind{SettingsDefaults, SettingsEnvironment, SettingsOverrides}
}

// Valid reports whether k is one of SettingsKinds.
func (k SettingsKind) Valid() bool {
	switch k {
	case SettingsDefaults, SettingsEnvironment, SettingsOverrides:
		return true
	}
	return false
}

// ParseSettingsKind reads a kind as written ("defaults", "environment",
// "overrides"); anything else is req.invalid.params on field kind.
func ParseSettingsKind(s string) (SettingsKind, error) {
	k := SettingsKind(s)
	if !k.Valid() {
		return "", domain.Invalid("unknown settings kind",
			domain.FieldDetail("kind", "enum", fmt.Sprintf("%q is not a settings kind; want defaults, environment or overrides", s)))
	}
	return k, nil
}

// SettingsDoc is one of an app's settings documents as stored: Doc is a
// JSON object, a partial domain.AppSettings without the record's
// bookkeeping (domain.RecordKeys: name, version, updated_at). Version is the document's own,
// one on its first put and bumped on every put; UpdatedAt and UpdatedBy are
// stored as given.
type SettingsDoc struct {
	App       string          `json:"app"`
	Kind      SettingsKind    `json:"kind"`
	Doc       json.RawMessage `json:"doc"`
	Version   int             `json:"version"`
	UpdatedAt time.Time       `json:"updated_at,omitzero"`
	UpdatedBy string          `json:"updated_by,omitempty"`
}

// NormalizeSettingsDoc is doc as a store keeps it: a JSON object (empty or
// null is {}), compact, without the record's bookkeeping keys
// (domain.RecordKeys: name, version, updated_at), which no document
// carries. Anything but an object
// is req.invalid.params.
func NormalizeSettingsDoc(doc json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(doc)) == 0 || string(bytes.TrimSpace(doc)) == "null" {
		return json.RawMessage(`{}`), nil
	}
	tree, err := decodeObject(doc)
	if err != nil {
		return nil, domain.Invalid("a settings document is a JSON object", domain.FieldDetail("doc", "format.json", err.Error()))
	}
	for _, k := range domain.RecordKeys() {
		delete(tree, k)
	}
	return mustMarshal(tree), nil
}

// SettingsDocOf is s as a settings document: its JSON form without the
// bookkeeping and without the null values an absent Go field encodes as, so
// the document sets exactly what s sets. What callers that hold a whole
// AppSettings (a settings file, a test) write as one document.
func SettingsDocOf(s domain.AppSettings) json.RawMessage {
	raw, err := json.Marshal(s)
	if err != nil {
		panic(fmt.Sprintf("catalog: encode app settings: %v", err)) // plain data
	}
	tree, err := decodeObject(raw)
	if err != nil {
		panic(fmt.Sprintf("catalog: decode app settings: %v", err))
	}
	for _, k := range domain.RecordKeys() {
		delete(tree, k)
	}
	return mustMarshal(dropNulls(tree))
}

// SameSettingsDoc reports whether two documents say the same thing: equal
// as JSON once nulls, empty lists and empty objects are dropped.
func SameSettingsDoc(a, b json.RawMessage) bool {
	ta, err := decodeAny(a)
	if err != nil {
		return false
	}
	tb, err := decodeAny(b)
	if err != nil {
		return false
	}
	return reflect.DeepEqual(prune(ta), prune(tb))
}

// MergeSettingsDocs is the documents merged in the order given (RFC 7386,
// jsonmerge.Apply: an object merges key by key, null removes a key,
// anything else replaces), a JSON object; none is {}.
func MergeSettingsDocs(docs ...json.RawMessage) (json.RawMessage, error) {
	out := json.RawMessage(`{}`)
	for _, d := range docs {
		if len(bytes.TrimSpace(d)) == 0 {
			continue
		}
		merged, err := jsonmerge.Apply(out, d)
		if err != nil {
			return nil, domain.Internal("decode a settings document", err)
		}
		out = merged
	}
	if !bytes.HasPrefix(bytes.TrimSpace(out), []byte("{")) {
		out = json.RawMessage(`{}`)
	}
	return out, nil
}

// EffectiveSettings is an app's settings from its stored documents: the
// documents merged in kind order (defaults, environment, overrides,
// whatever order docs are in), decoded into domain.AppSettings with App
// set, Version the sum of the documents' versions (it grows with every put
// of any of them) and UpdatedAt the latest of theirs. No documents is
// not_found.app_settings.
func EffectiveSettings(app string, docs []SettingsDoc) (domain.AppSettings, error) {
	if len(docs) == 0 {
		return domain.AppSettings{}, domain.NotFound("app_settings", app)
	}
	byKind := map[SettingsKind]SettingsDoc{}
	for _, d := range docs {
		byKind[d.Kind] = d
	}
	var ordered []json.RawMessage
	var out domain.AppSettings
	version, updated := 0, time.Time{}
	for _, k := range SettingsKinds() {
		d, ok := byKind[k]
		if !ok {
			continue
		}
		ordered = append(ordered, d.Doc)
		version += d.Version
		if d.UpdatedAt.After(updated) {
			updated = d.UpdatedAt
		}
	}
	merged, err := MergeSettingsDocs(ordered...)
	if err != nil {
		return domain.AppSettings{}, err
	}
	if err := json.Unmarshal(merged, &out); err != nil {
		return domain.AppSettings{}, domain.Invalid("the app's settings documents do not merge into settings", domain.FieldDetail("settings", "format.json", err.Error()))
	}
	out.App, out.Version, out.UpdatedAt = app, version, updated
	return out, nil
}

// SettingsPatch is the document that, merged over base (the documents below
// it, merged), gives settings that say what target says (SameConfiguration):
// the RFC 7386 diff of base to target, with null for what base sets and
// target does not. A draft publishes its whole proposed configuration as
// the overrides this computes, so the overrides hold only what the operator
// changed and a later deploy's defaults still show through elsewhere.
func SettingsPatch(base json.RawMessage, target domain.AppSettings) (json.RawMessage, error) {
	// both sides as the struct encodes them, so a value written another way
	// below ("30m" for "30m0s", a zero field left out) is no difference
	var below domain.AppSettings
	if len(bytes.TrimSpace(base)) > 0 {
		if err := json.Unmarshal(base, &below); err != nil {
			return nil, domain.Internal("decode the settings below the overrides", err)
		}
	}
	b, err := decodeAny(SettingsDocOf(below))
	if err != nil {
		return nil, domain.Internal("decode the settings below the overrides", err)
	}
	bm, _ := prune(b).(map[string]any)
	t, err := decodeAny(SettingsDocOf(target))
	if err != nil {
		return nil, domain.Internal("decode the proposed settings", err)
	}
	tm, _ := prune(t).(map[string]any)
	return mustMarshal(diffPatch(bm, tm)), nil
}

// diffPatch is the merge patch that turns base into target (both pruned).
func diffPatch(base, target map[string]any) map[string]any {
	out := map[string]any{}
	for k, tv := range target {
		bv, ok := base[k]
		if ok && reflect.DeepEqual(bv, tv) {
			continue
		}
		bm, bObj := bv.(map[string]any)
		tm, tObj := tv.(map[string]any)
		if ok && bObj && tObj {
			out[k] = diffPatch(bm, tm)
			continue
		}
		out[k] = tv
	}
	for k := range base {
		if _, ok := target[k]; !ok {
			out[k] = nil
		}
	}
	return out
}

// dropNulls removes null members from objects, at any depth.
func dropNulls(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if e == nil {
				delete(x, k)
				continue
			}
			x[k] = dropNulls(e)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = dropNulls(e)
		}
		return x
	}
	return v
}

// decodeAny decodes one JSON value, numbers kept exact (json.Number).
func decodeAny(raw json.RawMessage) (any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("trailing data after the JSON value")
	}
	return v, nil
}

// decodeObject decodes a JSON object.
func decodeObject(raw json.RawMessage) (map[string]any, error) {
	v, err := decodeAny(raw)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("want a JSON object")
	}
	return m, nil
}

func mustMarshal(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("catalog: encode JSON: %v", err)) // decoded JSON: cannot fail
	}
	return raw
}
