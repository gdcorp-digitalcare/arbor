package catalog

import (
	"encoding/json"

	"github.com/loaapp/arbor/domain"
)

// CapabilityReading is one capability read against an environment's
// policy (the console's capabilities view): every module a release
// declares (imports or uses) and every module the settings' capability.*
// name. Declared says the bundle declares it (Kind host or resource; ""
// for a module only the settings name). State is the policy's word on it:
// granted (capability.<name> allows it: true, or a hosts or arbor:node
// policy), refused (false) or unset (no capability.<name>; a declared
// module is then allowed, but arbor:node). Policy is the setting as
// written (null when unset). For a declared module, Check is how a
// revision of it would stand (CapabilityRequirement: ok, absent or
// refused, with Detail when it is not ok: a node without the module, a
// refusal, arbor:node without a policy, an endpoint off the allowed
// hosts).
type CapabilityReading struct {
	Name     string          `json:"name"`
	Kind     string          `json:"kind,omitempty"`
	Declared bool            `json:"declared"`
	State    string          `json:"state"`
	Policy   json.RawMessage `json:"policy"`
	Check    string          `json:"check,omitempty"`
	Detail   string          `json:"detail,omitempty"`
}

// The states of a CapabilityReading.
const (
	CapabilityGranted = "granted"
	CapabilityUnset   = "unset"
	// a refused one is CapabilityRefused
)

// ReadCapabilities is every module m declares and s's capabilities name,
// by name, against s (caps: the node's modules by name; nil: unknown,
// none absent; w the configuration's walk, nil the kernel's).
func ReadCapabilities(w *domain.SettingsWalk, m domain.Manifest, s domain.AppSettings, caps []string) []CapabilityReading {
	reqs := map[string]CapabilityRequirement{}
	for _, r := range capabilityRequirements(w, m, s, caps) {
		reqs[r.Name] = r
	}
	names := map[string]bool{}
	for n := range reqs {
		names[n] = true
	}
	for n := range s.Capabilities {
		names[n] = true
	}
	out := make([]CapabilityReading, 0, len(names))
	for _, name := range sortedKeys(names) {
		row := CapabilityReading{Name: name, State: CapabilityUnset, Policy: jsonNull()}
		if p, ok := s.Capabilities[name]; ok {
			row.Policy = mustMarshal(p)
			row.State = CapabilityGranted
			if p.Refused() {
				row.State = CapabilityRefused
			}
		}
		if r, ok := reqs[name]; ok {
			row.Declared, row.Kind, row.Check, row.Detail = true, r.Kind, r.Status, r.Detail
		}
		out = append(out, row)
	}
	return out
}
