package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
)

// A behavior's shown keys (docs/model.md §2.2 "What an actor shows"): a
// behavior the library ships over an actor (the SDK's task behavior, for
// one) may project a value of its own beside the actor's status, as the
// inbox control is projected: kept under the platform's key of the actor's
// state (AgentState.Shown) and written at the top level of its projection
// under its key, so a reader of the actor's projection reads it under the
// caller's membership without its state. The kernel stores both opaque and
// reads neither; a key is namespaced, `<consumer>.<key>`, so it never meets
// the projection's own fields (status, summary, phase, held, inbox).

// shownKeyPattern is a shown key: dotted lower-case segments, at least two.
var shownKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)+$`)

// MaxShownBytes bounds one shown value.
const MaxShownBytes = 256 << 10

// CheckShownKey refuses a key that is not namespaced (req.invalid, field
// key) and a value larger than MaxShownBytes.
func CheckShownKey(key string, value json.RawMessage) error {
	if !shownKeyPattern.MatchString(key) {
		return Invalid(fmt.Sprintf("a shown key is namespaced, <consumer>.<key> (got %q)", key), FieldDetail("key", "format", key))
	}
	if len(value) > MaxShownBytes {
		return Invalid(fmt.Sprintf("the value shown under %s is %d bytes; at most %d", key, len(value), MaxShownBytes), FieldDetail("value", "max_bytes", fmt.Sprint(MaxShownBytes)))
	}
	return nil
}

// WithShown is a projection with the shown keys written at its top level
// (a nil value removes its key): an object projection (or nothing, read as
// {}) takes them; any other value is returned as it is.
func WithShown(projection json.RawMessage, shown map[string]json.RawMessage) json.RawMessage {
	keys := make([]string, 0, len(shown))
	for k := range shown {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		projection = withStateField(projection, k, shown[k])
	}
	return projection
}

// ShownOf is the shown keys a projection carries (its namespaced top-level
// keys), nil for none.
func ShownOf(projection json.RawMessage) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	if len(projection) == 0 || json.Unmarshal(projection, &obj) != nil {
		return nil
	}
	var out map[string]json.RawMessage
	for k, v := range obj {
		if shownKeyPattern.MatchString(k) {
			if out == nil {
				out = map[string]json.RawMessage{}
			}
			out[k] = v
		}
	}
	return out
}

// ShownValue is the value a projection shows under key, and whether it
// shows one.
func ShownValue(projection json.RawMessage, key string) (json.RawMessage, bool) {
	raw, ok := stateField(projection, key)
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	return raw, true
}
