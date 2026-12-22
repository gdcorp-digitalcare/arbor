package domain

import "slices"

// arbor:node (docs/2026-10-11-design-node.md): Arbor's own API from actor code, the
// use cases called in process. Its import is not its grant: the
// environment document states the policy (capabilities["arbor:node"],
// CapabilityPolicy's Scopes and Apps), a session of a bundle importing it
// pins that policy (SessionParams.Node), and the module acts as
// NodeIdentity: a service identity of the app holding the policy's scopes
// only, on the apps the policy names. Each call is a recorded host call
// (role "host", module arbor:node), as arbor:http's are.

// NodeModule is the specifier of the node API host module.
const NodeModule = HostModulePrefix + "node"

// The apps entries a node policy reads specially: NodeSelf is the app
// whose bundle imports the module, NodeAnyApp every app.
const (
	NodeSelf   = "self"
	NodeAnyApp = "*"
)

// Counters a node call adds: one call, and one under the method's name
// (node_calls.sessions.find), so a cap may bound either.
const CounterNodeCalls = "node_calls"

// NodeCounters is what a call of method declares: a refuse or stop
// threshold on either refuses the call before it runs.
func NodeCounters(method string) []string {
	return []string{CounterNodeCalls, CounterNodeCalls + "." + method}
}

// NodeMeter is what one call of method adds.
func NodeMeter(method string) Meter {
	return Meter{CounterNodeCalls: 1, CounterNodeCalls + "." + method: 1}
}

// NodePolicy is arbor:node's policy as a session pins it: the coarse scopes
// the module acts with and the apps it may act on.
type NodePolicy struct {
	Scopes []string `json:"scopes"`
	Apps   []string `json:"apps"`
}

// NodePolicyOf is the policy a capability entry states; ok is false when
// it states none (absent, a boolean, or no scopes), which refuses the
// module (catalog's requirements check).
func NodePolicyOf(p CapabilityPolicy) (NodePolicy, bool) {
	if p.Allow != nil || len(p.Scopes) == 0 {
		return NodePolicy{}, false
	}
	apps := p.Apps
	if apps == nil {
		apps = []string{}
	}
	return NodePolicy{Scopes: append([]string(nil), p.Scopes...), Apps: append([]string(nil), apps...)}, true
}

// Reaches reports whether the policy lets the module of app self act on
// app: listed by name, as NodeSelf when it is self, or NodeAnyApp.
func (p NodePolicy) Reaches(self, app string) bool {
	if app == "" {
		return false
	}
	return slices.Contains(p.Apps, NodeAnyApp) || slices.Contains(p.Apps, app) || (app == self && slices.Contains(p.Apps, NodeSelf))
}

// NodeIdentity is who the module of app acts as: the service audience
// (the platform's machinery, never a person) with the policy's scopes and
// no others, subject "app:<app>" so every write it makes says which app
// made it.
func NodeIdentity(app string, p NodePolicy) Identity {
	return Identity{Subject: "app:" + app, Audience: AudienceService, Scopes: append([]string(nil), p.Scopes...)}
}
