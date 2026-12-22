package catalog

import (
	"fmt"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// CapabilityRequirement is one module the bundle imports (a host module,
// Manifest.Imports) or uses (a resource module, Manifest.Uses), against
// the node and the environment (docs/2026-10-10-design-application.md §5): Status ok,
// absent (the node does not have it) or refused (the settings'
// capabilities forbid it, or allow arbor:http only to hosts an endpoint is
// not on), with Detail saying why when it is not ok. Absent and refused
// block a revision publish and session creation.
type CapabilityRequirement struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`   // CapabilityHost | CapabilityResource
	Status string `json:"status"` // CapabilityOK | CapabilityAbsent | CapabilityRefused
	Detail string `json:"detail,omitempty"`
}

// The kinds and statuses of a CapabilityRequirement.
const (
	CapabilityHost     = "host"
	CapabilityResource = "resource"

	CapabilityOK      = "ok"
	CapabilityAbsent  = "absent"
	CapabilityRefused = "refused"
)

// The codes session creation refuses a capability with.
const (
	CodeCapabilityAbsent  = "unavailable.capability"
	CodeCapabilityRefused = "auth.forbidden.capability"
)

// capabilityRequirements is every module m imports or uses, sorted by
// name, against the node's capabilities (nil: unknown, none absent) and
// s.Capabilities.
func capabilityRequirements(w *domain.SettingsWalk, m domain.Manifest, s domain.AppSettings, caps []string) []CapabilityRequirement {
	kinds := map[string]string{}
	for _, name := range m.Imports {
		kinds[name] = CapabilityHost
	}
	for _, name := range m.UsedModules() {
		kinds[domain.CapabilityName(name)] = CapabilityResource
	}
	names := sortedKeys(kinds)
	out := make([]CapabilityRequirement, 0, len(names))
	for _, name := range names {
		r := CapabilityRequirement{Name: name, Kind: kinds[name], Status: CapabilityOK}
		policy := s.Capabilities[name]
		switch {
		case caps != nil && !contains(caps, name):
			r.Status, r.Detail = CapabilityAbsent, fmt.Sprintf("this node has no module %s (it offers: %s)", name, offeredList(caps))
		case policy.Refused():
			r.Status, r.Detail = CapabilityRefused, fmt.Sprintf("the environment refuses %s (capability.%s is false)", name, name)
		case name == domain.NodeModule:
			// the one module whose import is not its grant
			// (docs/2026-10-11-design-node.md §1): no stated policy refuses it
			if _, ok := domain.NodePolicyOf(policy); !ok {
				r.Status, r.Detail = CapabilityRefused, fmt.Sprintf("%s needs an environment policy: capability.%s with scopes and apps (the coarse scopes it acts with, the apps it acts on)", name, name)
			}
		case name == domain.HTTPModule && policy.Hosts != nil:
			if off := offHostEndpoints(m, s, policy); len(off) > 0 {
				r.Status, r.Detail = CapabilityRefused, fmt.Sprintf("the environment allows %s only to %s; %s", name, hostList(policy.Hosts), strings.Join(off, "; "))
			}
		case policy.Hosts != nil:
			// any other component the walk says hosts narrow: every URL
			// its configuration gives a field tagged host
			if off := offHostKeys(w, s, name, policy); len(off) > 0 {
				r.Status, r.Detail = CapabilityRefused, fmt.Sprintf("the environment allows %s only to %s; %s", name, hostList(policy.Hosts), strings.Join(off, "; "))
			}
		}
		out = append(out, r)
	}
	return out
}

// offHostEndpoints describes each endpoint m declares whose effective URL
// (the settings', else the bundle's) the policy's hosts do not allow; a URL
// that is a reference cannot be checked, so it is not allowed either.
func offHostEndpoints(m domain.Manifest, s domain.AppSettings, policy domain.CapabilityPolicy) []string {
	pins := domain.PinHTTP(m.HTTP, s.HTTP)
	var out []string
	for _, name := range sortedKeys(pins) {
		raw := pins[name].URL
		switch {
		case raw == "":
			// no URL is its own requirement (http.<name>.url)
		case strings.Contains(raw, "${") || domain.IsSecretRef(raw):
			out = append(out, fmt.Sprintf("endpoint %s's URL %s is a reference, whose host cannot be checked", name, raw))
		case !policy.AllowsHost(raw):
			out = append(out, fmt.Sprintf("endpoint %s is %s", name, raw))
		}
	}
	return out
}

// offHostKeys describes each URL s gives a host-tagged key of capability's
// component (SettingsWalk.HostValues) that the policy's hosts do not allow;
// a reference, or a URL with no host to read (a path on the node, an scp-like
// git address), is not allowed by a list either.
func offHostKeys(w *domain.SettingsWalk, s domain.AppSettings, capability string, policy domain.CapabilityPolicy) []string {
	var out []string
	vals := w.HostValues(s, capability)
	for _, k := range sortedKeys(vals) {
		raw := vals[k]
		switch {
		case strings.Contains(raw, "${") || domain.IsSecretRef(raw):
			out = append(out, fmt.Sprintf("%s is a reference, whose host cannot be checked", k))
		case !policy.AllowsHost(raw):
			out = append(out, fmt.Sprintf("%s is %s", k, raw))
		}
	}
	return out
}

func hostList(hosts []string) string {
	if len(hosts) == 0 {
		return "no host"
	}
	return strings.Join(hosts, ", ")
}

func offeredList(caps []string) string {
	if len(caps) == 0 {
		return "none"
	}
	c := append([]string(nil), caps...)
	sort.Strings(c)
	return strings.Join(c, ", ")
}

// CapabilityDetails is one detail per capability that is not ok: field
// capability.<name>, code absent or refused, the requirement's detail.
func CapabilityDetails(reqs []CapabilityRequirement) []domain.Detail {
	var out []domain.Detail
	for _, r := range reqs {
		if r.Status != CapabilityOK {
			out = append(out, domain.FieldDetail("capability."+r.Name, r.Status, r.Detail))
		}
	}
	return out
}

// CheckCapabilities is session creation's refusal of a bundle whose
// capabilities the node lacks (CodeCapabilityAbsent, unavailable, not
// retryable: this node will not grow the module) or the environment
// refuses (CodeCapabilityRefused, forbidden), one detail per module; an
// absent module is named before a refused one. caps nil checks only the
// refusals.
func CheckCapabilities(w *domain.SettingsWalk, m domain.Manifest, s domain.AppSettings, caps []string) error {
	reqs := capabilityRequirements(w, m, s, caps)
	var absent, refused []CapabilityRequirement
	for _, r := range reqs {
		switch r.Status {
		case CapabilityAbsent:
			absent = append(absent, r)
		case CapabilityRefused:
			refused = append(refused, r)
		}
	}
	switch {
	case len(absent) > 0:
		return domain.New(CodeCapabilityAbsent, fmt.Sprintf("this node lacks what the release uses: %s", names(absent))).
			WithDetails(CapabilityDetails(absent)...).WithRetryable(false)
	case len(refused) > 0:
		return domain.New(CodeCapabilityRefused, fmt.Sprintf("the environment refuses what the release uses: %s", names(refused))).
			WithDetails(CapabilityDetails(refused)...).WithRetryable(false)
	}
	return nil
}

func names(reqs []CapabilityRequirement) string {
	out := make([]string, len(reqs))
	for i, r := range reqs {
		out[i] = r.Name
	}
	return strings.Join(out, ", ")
}
