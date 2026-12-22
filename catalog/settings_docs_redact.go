package catalog

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/loaapp/arbor/domain"
)

// RedactSettingsDoc is a settings document as a reader may see it: every
// credential the schema marks secret (SchemaField.Secret, the tags' secret:
// a model config's api_key and its headers' values, an endpoint's credential
// and headers' values, a repository's auth), at any depth of fallbacks, shown as domain.Redacted when it is a
// literal and verbatim when it is a reference ("${NAME}", "secret:<ref>").
// The document's shape is kept: what it does not set stays unset.
func RedactSettingsDoc(doc json.RawMessage) json.RawMessage {
	tree, err := decodeObject(doc)
	if err != nil {
		return doc
	}
	redactTree(SettingsSchema(nil), tree)
	return mustMarshal(tree)
}

func redactTree(fields []SchemaField, obj map[string]any) {
	byName := map[string]SchemaField{}
	for _, f := range fields {
		byName[lastSegment(f.Path)] = f
	}
	for k, v := range obj {
		f, ok := byName[k]
		if !ok || v == nil {
			continue
		}
		switch x := v.(type) {
		case string:
			if f.Secret && x != "" && !domain.IsSecretRef(x) {
				obj[k] = domain.Redacted
			}
		case map[string]any:
			switch {
			case f.Secret: // headers: every value
				for hk, hv := range x {
					if s, ok := hv.(string); ok && s != "" && !domain.IsSecretRef(s) {
						x[hk] = domain.Redacted
					}
				}
			case f.Type == SchemaObject:
				redactTree(f.Fields, x)
			case f.Type == SchemaMap && len(f.Fields) > 0:
				for _, e := range x {
					if m, ok := e.(map[string]any); ok {
						redactTree(f.Fields, m)
					}
				}
			}
		case []any:
			items := f.Fields
			if lastSegment(f.Path) == "fallbacks" {
				items = fields // a fallback is a model config like its parent
			}
			for _, e := range x {
				if m, ok := e.(map[string]any); ok {
					redactTree(items, m)
				}
			}
		}
	}
}

// ResolveRedactedDoc is a document put's round trip with a reader that saw
// RedactSettingsDoc's output: a string holding exactly domain.Redacted is
// replaced by the value stored at the same path of old (the stored
// document of the same kind; nil when there is none). A Redacted value
// with nothing stored there is req.invalid.params, field the path, code
// redacted.nothing_stored.
func ResolveRedactedDoc(doc, old json.RawMessage) (json.RawMessage, error) {
	tree, err := decodeObject(doc)
	if err != nil {
		return nil, domain.Invalid("a settings document is a JSON object", domain.FieldDetail("doc", "format.json", err.Error()))
	}
	var oldTree any
	if len(old) > 0 {
		if oldTree, err = decodeAny(old); err != nil {
			return nil, domain.Internal("decode the stored settings document", err)
		}
	}
	var details []domain.Detail
	out := resolveRedacted(tree, oldTree, "", &details)
	if len(details) > 0 {
		return nil, domain.Invalid("settings keep a redacted value only where one is already stored", details...)
	}
	return mustMarshal(out), nil
}

func resolveRedacted(v, old any, path string, details *[]domain.Detail) any {
	switch x := v.(type) {
	case string:
		if x != domain.Redacted {
			return x
		}
		if s, ok := old.(string); ok && s != "" {
			return s
		}
		*details = append(*details, domain.FieldDetail(path, "redacted.nothing_stored", fmt.Sprintf("no stored value at %s to keep", path)))
		return x
	case map[string]any:
		om, _ := old.(map[string]any)
		for k, e := range x {
			p := k
			if path != "" {
				p = path + "." + k
			}
			x[k] = resolveRedacted(e, om[k], p, details)
		}
		return x
	case []any:
		ol, _ := old.([]any)
		for i, e := range x {
			var oe any
			if i < len(ol) {
				oe = ol[i]
			}
			x[i] = resolveRedacted(e, oe, path+"["+strconv.Itoa(i)+"]", details)
		}
		return x
	}
	return v
}
