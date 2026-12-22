package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Capabilities are code (docs/2026-10-10-design-application.md §5): the host modules
// a bundle imports (Manifest.Imports) and the resource modules it uses
// (Manifest.Uses) are its declaration, and the declaration is the grant. A
// node offers everything it was compiled with; an environment may narrow
// that with the settings' capabilities, by module name: false refuses the
// module outright, and {"hosts": [...]} allows it only to the URLs whose
// host is listed, for any component with a URL to narrow (a field tagged
// host: arbor:http's endpoints, checked against the pinned endpoint URLs;
// arbor:coding's repositories; SettingsWalk.Narrowable), checked when a
// revision is checked, not at call time. capability.<component> is the one
// enablement (docs/configuration-model.md §6): nothing else gates one. arbor:node
// is the one module whose import alone is not the grant
// (docs/2026-10-11-design-node.md §1): acting on the node with no bound would make any
// app an administrator, so the environment states its policy, {"scopes":
// [...], "apps": [...]}, or the module is refused. A capability the node
// lacks is absent; one the setting forbids is refused. Either blocks a
// revision publish and session creation (catalog.RequirementsOf,
// CapabilityRequirement).

// CapabilityPolicy is one entry of AppSettings.Capabilities. Allow is set
// when the entry is a boolean (false: refused; true: the default, allowed);
// Hosts when it is {"hosts": [...]}: an allowlist of host names (or
// host:port) for a component with a URL to narrow, an empty list allowing
// no host. Scopes and Apps when it is
// arbor:node's {"scopes": [...], "apps": [...]}: the coarse scopes the
// module acts with and the apps it may act on (NodeSelf, NodeAnyApp or an
// app's name), an empty list allowing none.
//
// A model API's entry (capability.anthropic) is the one object form
// {"server_tools": false | ["web_search", ...]}: the environment's say over
// the provider's own tools an app declares (ModelConfig.ServerTools).
// NoServerTools is false, ServerTools the versionless names a list allows (nil:
// no list, every tool allowed). Unset is on: the default needs no operator.
type CapabilityPolicy struct {
	Allow         *bool
	Hosts         []string
	Scopes        []string
	Apps          []string
	NoServerTools bool
	ServerTools   []string
}

// serverTools reports whether the policy is a model API's object form.
func (p CapabilityPolicy) serverTools() bool { return p.NoServerTools || p.ServerTools != nil }

// AllowsServerTool reports whether the policy allows a server tool of this
// type (ServerToolName compares it versionless): everything unless it is
// false or lists the names it allows.
func (p CapabilityPolicy) AllowsServerTool(typ string) bool {
	switch {
	case p.NoServerTools:
		return false
	case p.ServerTools == nil:
		return true
	}
	return slices.Contains(p.ServerTools, ServerToolName(typ))
}

// Refused reports whether the policy refuses its module outright.
func (p CapabilityPolicy) Refused() bool { return p.Allow != nil && !*p.Allow }

// node reports whether the policy is arbor:node's object form.
func (p CapabilityPolicy) node() bool { return p.Scopes != nil || p.Apps != nil }

// AllowsHost reports whether rawURL's host is allowed: always when the
// policy lists no hosts (Hosts nil), else when a listed entry is the URL's
// host name, or its host:port, case aside. A URL that does not parse to a
// host is not allowed by a list.
func (p CapabilityPolicy) AllowsHost(rawURL string) bool {
	if p.Hosts == nil {
		return true
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return false
	}
	name, hostport := strings.ToLower(u.Hostname()), strings.ToLower(u.Host)
	for _, h := range p.Hosts {
		if h = strings.ToLower(h); h == name || h == hostport {
			return true
		}
	}
	return false
}

// MarshalJSON writes the policy as it is set: a boolean, {"hosts": [...]}
// or {"scopes": [...], "apps": [...]}; the zero policy is true.
func (p CapabilityPolicy) MarshalJSON() ([]byte, error) {
	switch {
	case p.Allow != nil:
		return json.Marshal(*p.Allow)
	case p.Hosts != nil:
		return json.Marshal(struct {
			Hosts []string `json:"hosts"`
		}{p.Hosts})
	case p.NoServerTools:
		return []byte(`{"server_tools":false}`), nil
	case p.ServerTools != nil:
		return json.Marshal(struct {
			ServerTools []string `json:"server_tools"`
		}{p.ServerTools})
	case p.node():
		out := map[string][]string{}
		if p.Scopes != nil {
			out["scopes"] = p.Scopes
		}
		if p.Apps != nil {
			out["apps"] = p.Apps
		}
		return json.Marshal(out)
	}
	return []byte("true"), nil
}

// capabilityForms is what a capability may be, for the errors that say so.
const capabilityForms = `a capability is false, true, {"hosts": ["<host>", ...]} or {"scopes": ["<scope>", ...], "apps": ["self" | "*" | "<app>", ...]}`

// UnmarshalJSON reads false, true, {"hosts": [...]} or {"scopes": [...],
// "apps": [...]} (either of the two may be left out, not both); anything
// else is an error. null is the zero policy (allowed).
func (p *CapabilityPolicy) UnmarshalJSON(b []byte) error {
	*p = CapabilityPolicy{}
	switch t := bytes.TrimSpace(b); {
	case string(t) == "null":
		return nil
	case string(t) == "true" || string(t) == "false":
		v := string(t) == "true"
		p.Allow = &v
		return nil
	case len(t) > 0 && t[0] == '{':
		var o struct {
			Hosts  *[]string        `json:"hosts"`
			Scopes *[]string        `json:"scopes"`
			Apps   *[]string        `json:"apps"`
			Tools  *json.RawMessage `json:"server_tools"`
		}
		dec := json.NewDecoder(bytes.NewReader(t))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&o); err != nil {
			return fmt.Errorf("%s: %w", capabilityForms, err)
		}
		switch {
		case o.Tools != nil && (o.Hosts != nil || o.Scopes != nil || o.Apps != nil):
			return errors.New("a capability object names server_tools (a model API's), hosts (arbor:http) or scopes and apps (arbor:node), not more than one")
		case o.Tools != nil:
			var list []string
			switch raw := bytes.TrimSpace(*o.Tools); {
			case string(raw) == "false":
				p.NoServerTools = true
			case string(raw) == "true":
			case json.Unmarshal(raw, &list) == nil && raw[0] == '[':
				p.ServerTools = orEmptyList(list)
			default:
				return errors.New(`server_tools is false, true or a list of tool names such as ["web_search"]`)
			}
		case o.Hosts != nil && (o.Scopes != nil || o.Apps != nil):
			return errors.New("a capability object names hosts (arbor:http) or scopes and apps (arbor:node), not both")
		case o.Hosts != nil:
			p.Hosts = orEmptyList(*o.Hosts)
		case o.Scopes != nil || o.Apps != nil:
			if o.Scopes != nil {
				p.Scopes = orEmptyList(*o.Scopes)
			}
			if o.Apps != nil {
				p.Apps = orEmptyList(*o.Apps)
			}
		default:
			return errors.New("a capability object names its hosts (arbor:http) or its scopes and apps (arbor:node): " + capabilityForms)
		}
		return nil
	}
	return errors.New(capabilityForms)
}

func orEmptyList(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// capabilityDetails validates the capabilities setting as a shape: each key
// a module's import specifier (arbor:<name>, CapabilityName), each host a
// host name or host:port; scopes and apps only for arbor:node, each scope a
// coarse scope, each app self, * or a name. Which components hosts may
// narrow (one with a field tagged host) is the walk's
// (SettingsWalk.CapabilityDetails).
func capabilityDetails(caps map[string]CapabilityPolicy, apis []string) []Detail {
	var details []Detail
	if apis == nil {
		apis = BuiltinModelAPIs()
	}
	for _, name := range sortedKeys(caps) {
		field := "capability." + name
		if slices.Contains(apis, name) {
			p := caps[name]
			if !p.serverTools() && !(p.Allow == nil && p.Hosts == nil && p.Scopes == nil && p.Apps == nil) {
				details = append(details, FieldDetail(field, "server_tools_only", fmt.Sprintf(`%s is a model API: its one capability is {"server_tools": false | ["web_search", ...]}`, name)))
			}
			for i, t := range p.ServerTools {
				if t == "" || ServerToolName(t) != t {
					details = append(details, FieldDetail(fmt.Sprintf("%s.server_tools[%d]", field, i), "format", fmt.Sprintf("%q is not a tool name: a type without its version, such as web_search", t)))
				}
			}
			continue
		}
		if !validHostModuleName(name) {
			details = append(details, FieldDetail(field, "format.module", fmt.Sprintf("%q is not a capability: a module is named by its import specifier, arbor:<name>", name)))
			continue
		}
		p := caps[name]
		if p.serverTools() {
			details = append(details, FieldDetail(field+".server_tools", "server_tools_api_only", "server_tools is a model API's capability (capability.anthropic), not a module's"))
		}
		details = append(details, nodePolicyDetails(name, field, p)...)
		// whether the component has a URL to narrow is the walk's
		// (SettingsWalk.CapabilityDetails): a component's section may
		for i, h := range p.Hosts {
			if !validHost(h) {
				details = append(details, FieldDetail(fmt.Sprintf("%s.hosts[%d]", field, i), "format.host", fmt.Sprintf("%q is not a host: a host name, or host:port, with no scheme or path", h)))
			}
		}
	}
	return details
}

// nodePolicyDetails checks a policy's scopes and apps: arbor:node's only.
func nodePolicyDetails(name, field string, p CapabilityPolicy) []Detail {
	var details []Detail
	if name != NodeModule {
		if p.Scopes != nil {
			details = append(details, FieldDetail(field+".scopes", "scopes_node_only", "scopes are "+NodeModule+"'s policy only"))
		}
		if p.Apps != nil {
			details = append(details, FieldDetail(field+".apps", "apps_node_only", "apps are "+NodeModule+"'s policy only"))
		}
		return details
	}
	coarse := CoarseScopes()
	for i, sc := range p.Scopes {
		if !slices.Contains(coarse, sc) {
			details = append(details, FieldDetail(fmt.Sprintf("%s.scopes[%d]", field, i), "format.scope", fmt.Sprintf("%q is not a coarse scope (%s)", sc, strings.Join(coarse, ", "))))
		}
	}
	for i, app := range p.Apps {
		if app == "" || strings.ContainsAny(app, " \t\r\n/") {
			details = append(details, FieldDetail(fmt.Sprintf("%s.apps[%d]", field, i), "format.app", fmt.Sprintf("%q is not an app: %s (the importing app), %s (every app) or an app's name", app, NodeSelf, NodeAnyApp)))
		}
	}
	return details
}

// validHost reports whether h is a host name or host:port.
func validHost(h string) bool {
	if h == "" || strings.ContainsAny(h, "/ \t\r\n@?#") {
		return false
	}
	u, err := url.Parse("https://" + h)
	return err == nil && u.Host == h && u.Hostname() != ""
}
