package usecase

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/loaapp/arbor/domain"
)

// maxLabels bounds the labels a session may carry; labels become telemetry
// facets, so the set must stay small.
const maxLabels = 16

// jsonObject validates that raw is empty or a JSON object and returns it
// normalized (empty becomes "{}"). field names the offending input in the
// returned validation detail.
func jsonObject(raw json.RawMessage, field string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if trimmed[0] != '{' || !json.Valid(trimmed) {
		return nil, domain.Invalid(field+" must be a JSON object", domain.FieldDetail(field, "format.object", field+" must be a JSON object"))
	}
	return append(json.RawMessage(nil), trimmed...), nil
}

// validateLabels checks labels against the app's label schema: every key must
// be declared (unknown_label), every required key present (required), every
// value non-empty and within its spec (format.<type>, enum, pattern,
// max_length). The global cap (too_many) and the empty-key rule stay as
// defense in depth. Every violation is reported in one error, details
// ordered by key with missing required keys last, so errors are deterministic
// and a UI can show them all at once. On a replay (replay), the harness's
// marks (domain.HarnessLabel) are admitted undeclared.
func validateLabels(specs map[string]domain.LabelSpec, labels map[string]string, replay bool) error {
	var details []domain.Detail
	if len(labels) > maxLabels {
		details = append(details, domain.FieldDetail("labels", "too_many", fmt.Sprintf("at most %d labels; got %d", maxLabels, len(labels))))
	}
	values := make(map[string]string, len(labels))
	for k, v := range labels {
		if k == "" {
			details = append(details, domain.FieldDetail("labels", "empty_key", "label keys must not be empty"))
			continue
		}
		values[k] = v
	}
	details = append(details, checkDeclared("labels", "unknown_label", specs, undeclaredHarness(specs, values, replay))...)
	details = append(details, checkRequired("labels", specs, labels)...)
	if len(details) > 0 {
		return domain.Invalid("invalid labels", details...)
	}
	return nil
}

// validateInputs checks the caller's inputs (a JSON object) against the
// bundle's input declarations with the label rules: keys must be declared
// (unknown_input), required keys present, values scalar (format.scalar; a
// JSON null is empty_value) and within their spec. JSON strings are checked
// as given; booleans and numbers are checked by their JSON text, so `true`
// and "true" both satisfy a boolean spec, as `12` and "12" do an integer.
func validateInputs(specs map[string]domain.LabelSpec, inputs json.RawMessage) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(inputs, &raw); err != nil {
		return domain.Invalid("inputs must be a JSON object", domain.FieldDetail("inputs", "format.object", err.Error()))
	}
	var details []domain.Detail
	values := make(map[string]string, len(raw))
	present := make(map[string]string, len(raw))
	for _, k := range sortedKeys(raw) {
		present[k] = ""
		v := bytes.TrimSpace(raw[k])
		switch {
		case len(v) == 0 || bytes.Equal(v, []byte("null")):
			details = append(details, domain.FieldDetail("inputs."+k, "empty_value", "input values must not be null"))
		case v[0] == '"':
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				details = append(details, domain.FieldDetail("inputs."+k, "format.json", err.Error()))
				continue
			}
			values[k] = s
		case v[0] == '{' || v[0] == '[':
			details = append(details, domain.FieldDetail("inputs."+k, "format.scalar", "input values must be strings, booleans, or numbers"))
		default:
			values[k] = string(v)
		}
	}
	details = append(details, checkDeclared("inputs", "unknown_input", specs, values)...)
	details = append(details, checkRequired("inputs", specs, present)...)
	if len(details) > 0 {
		sort.SliceStable(details, func(i, j int) bool { return byFieldThenRequiredLast(details[i], details[j]) })
		return domain.Invalid("invalid inputs", details...)
	}
	return nil
}

// checkDeclared reports, per key in order, an undeclared key (unknownCode),
// an empty value (empty_value), or a spec violation.
func checkDeclared(section, unknownCode string, specs map[string]domain.LabelSpec, values map[string]string) []domain.Detail {
	var details []domain.Detail
	for _, k := range sortedKeys(values) {
		field := section + "." + k
		spec, declared := specs[k]
		if !declared {
			details = append(details, domain.FieldDetail(field, unknownCode, fmt.Sprintf("%q is not declared by the app", k)))
			continue
		}
		if values[k] == "" {
			details = append(details, domain.FieldDetail(field, "empty_value", "values must not be empty"))
			continue
		}
		if ok, code, msg := spec.Check(values[k]); !ok {
			details = append(details, domain.FieldDetail(field, code, msg))
		}
	}
	return details
}

// undeclaredHarness is labels without the harness's marks a replay carries
// undeclared (domain.HarnessLabel), for checkDeclared; all of them on any
// other session.
func undeclaredHarness(specs map[string]domain.LabelSpec, labels map[string]string, replay bool) map[string]string {
	if !replay {
		return labels
	}
	out := make(map[string]string, len(labels))
	for k, v := range labels {
		if _, declared := specs[k]; declared || !domain.HarnessLabel(k) {
			out[k] = v
		}
	}
	return out
}

// checkRequired reports every required key absent from present, in order.
func checkRequired(section string, specs map[string]domain.LabelSpec, present map[string]string) []domain.Detail {
	var details []domain.Detail
	for _, k := range sortedKeys(specs) {
		if _, ok := present[k]; specs[k].Required && !ok {
			details = append(details, domain.FieldDetail(section+"."+k, "required", fmt.Sprintf("%q is required", k)))
		}
	}
	return details
}

// byFieldThenRequiredLast orders details by field with missing-required
// details after everything else, the order validateLabels produces by
// construction.
func byFieldThenRequiredLast(a, b domain.Detail) bool {
	if (a.Code == "required") != (b.Code == "required") {
		return b.Code == "required"
	}
	return a.Field < b.Field
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
