package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// CodeEnvironmentOnly is the detail code of a field a defaults document may
// not carry: its scopes leave out the app level (SettingsWalk.KeyPolicy).
const CodeEnvironmentOnly = "environment_only"

// CodeScope is the detail code of a key a document may not carry at all: its
// scopes allow neither the environment nor the app level (an actor's or a
// session's alone).
const CodeScope = "scope"

// CheckDefaultsDoc refuses a defaults document (what a deploy carries from
// arbor.yaml) that sets a key whose scopes leave out the app level
// (SettingsWalk.KeyPolicy: scope=env, the environment's): one detail per field, on
// the field whose scopes leave app out ("app.model", "http.crm.url"; a
// top-level map's entry, "model.smart", "schedule.morning"), code
// environment_only, under req.invalid.params. A null is a removal, never a
// value, and passes, as does an empty object.
func CheckDefaultsDoc(w *domain.SettingsWalk, doc json.RawMessage) error {
	return checkDocScopes(SettingsDefaults, doc, w.KeyPolicy, w)
}

// CheckSettingsDocScopes refuses a settings document of kind that sets a key
// the kind may not carry, asking SettingsWalk.KeyPolicy: the defaults, a key whose
// scopes leave out app (CheckDefaultsDoc); the environment document and the
// overrides, a key whose scopes allow neither env nor app (code scope). The
// overrides carry environment keys too: the operator's layer is over both
// documents (the draft's publish writes it), so what the environment may say
// the overrides may say. A key the configuration has no field for is the
// shape check's, not this one's.
func CheckSettingsDocScopes(w *domain.SettingsWalk, kind SettingsKind, doc json.RawMessage) error {
	return checkDocScopes(kind, doc, w.KeyPolicy, w)
}

func checkDocScopes(kind SettingsKind, doc json.RawMessage, policy func(string) (domain.Policy, bool), w *domain.SettingsWalk) error {
	if _, err := decodeObject(doc); err != nil {
		return domain.Invalid("a settings document is a JSON object", domain.FieldDetail(string(kind), "format.json", err.Error()))
	}
	keys, err := domain.Flatten(doc)
	if err != nil {
		return domain.Invalid("a settings document is a JSON object", domain.FieldDetail(string(kind), "format.json", err.Error()))
	}
	allowed := func(s domain.Scopes) bool {
		if kind == SettingsDefaults {
			return s.Allows(domain.LevelApp)
		}
		return s.Allows(domain.LevelApp) || s.Allows(domain.LevelEnv)
	}
	var details []domain.Detail
	seen := map[string]bool{}
	for _, key := range sortedKeys(keys) {
		v := bytes.TrimSpace(keys[key])
		if string(v) == "null" || string(v) == "{}" {
			continue
		}
		segs, err := domain.SplitKey(key)
		if err != nil {
			continue
		}
		for i := 1; i <= len(segs); i++ {
			pol, ok := policy(domain.JoinKey(segs[:i]...))
			if !ok {
				break
			}
			if allowed(pol.Scopes) {
				continue
			}
			field := segs[:i]
			if i == 1 && len(segs) > 1 {
				if f, ok := w.FieldAt(segs[0]); ok && f.Kind == domain.KindMap {
					field = segs[:2] // a top-level map's entry: model.<role>, schedule.<name>
				}
			}
			path := domain.JoinKey(field...)
			if !seen[path] {
				seen[path] = true
				if kind == SettingsDefaults {
					details = append(details, domain.Detail{Field: path, Code: CodeEnvironmentOnly, Value: pol.Scopes.String(),
						Message: fmt.Sprintf("%s may live only in the environment, not in a deploy's defaults", path)})
				} else {
					details = append(details, domain.Detail{Field: path, Code: CodeScope, Value: pol.Scopes.String(),
						Message: fmt.Sprintf("%s may be set at %s, not in the %s document", path, pol.Scopes, kind)})
				}
			}
			break
		}
	}
	if len(details) == 0 {
		return nil
	}
	if kind == SettingsDefaults {
		return domain.Invalid("the defaults carry what may live only in the environment: set it once per environment, never in arbor.yaml", details...)
	}
	return domain.Invalid(fmt.Sprintf("the %s document carries keys it may not", kind), details...)
}
