package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A capability policy is written false (refused), true (allowed: the
// node's default) or {"hosts": [...]} (arbor:http only to those hosts),
// and reads back as written.
func TestCapabilityPolicyJSON(t *testing.T) {
	var s domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{"capability":{"arbor:http":{"hosts":["api.example.com","Billing.example:8443"]},"arbor:memory":false,"arbor:artifacts":true,"arbor:crypto":{"hosts":[]}}}`), &s))

	http := s.Capabilities["arbor:http"]
	assert.Nil(t, http.Allow)
	assert.Equal(t, []string{"api.example.com", "Billing.example:8443"}, http.Hosts)
	assert.False(t, http.Refused())
	mem := s.Capabilities["arbor:memory"]
	require.NotNil(t, mem.Allow)
	assert.False(t, *mem.Allow)
	assert.True(t, mem.Refused())
	art := s.Capabilities["arbor:artifacts"]
	require.NotNil(t, art.Allow)
	assert.True(t, *art.Allow)
	assert.False(t, art.Refused())
	assert.NotNil(t, s.Capabilities["arbor:crypto"].Hosts, "an empty list is an empty allowlist, not none")

	raw, err := json.Marshal(s.Capabilities)
	require.NoError(t, err)
	assert.JSONEq(t, `{"arbor:http":{"hosts":["api.example.com","Billing.example:8443"]},"arbor:memory":false,"arbor:artifacts":true,"arbor:crypto":{"hosts":[]}}`, string(raw))

	for _, bad := range []string{`"no"`, `1`, `{"hosts":"x"}`, `{"allow":true}`, `[]`} {
		var p domain.CapabilityPolicy
		assert.Error(t, json.Unmarshal([]byte(bad), &p), bad)
	}
}

// Hosts: a host is allowed when the list names it, by host name or with
// its port, case aside; no list allows every host, an empty one none.
func TestCapabilityPolicyAllowsHost(t *testing.T) {
	p := domain.CapabilityPolicy{Hosts: []string{"api.example.com", "billing.example:8443"}}
	assert.True(t, p.AllowsHost("https://API.example.com/v2"))
	assert.True(t, p.AllowsHost("https://api.example.com:443/v2"), "the host name matches whatever the port")
	assert.True(t, p.AllowsHost("https://billing.example:8443/"))
	assert.False(t, p.AllowsHost("https://billing.example/"), "a port in the list is the port")
	assert.False(t, p.AllowsHost("https://evil.example/"))
	assert.False(t, p.AllowsHost("not a url"))
	assert.True(t, domain.CapabilityPolicy{}.AllowsHost("https://anything.example/"))
	assert.False(t, domain.CapabilityPolicy{Hosts: []string{}}.AllowsHost("https://api.example.com/"))
}

// The capabilities setting is checked as a shape: a module name, a host is a
// host (no scheme, no path); hosts on a component with no URL to narrow is
// the walk's refusal (TestHostsNarrowAComponentWithAURL).
func TestValidateSettingsShape_Capabilities(t *testing.T) {
	no := false
	s := domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}, Capabilities: map[string]domain.CapabilityPolicy{
		"arbor:http":   {Hosts: []string{"api.example.com"}},
		"arbor:memory": {Allow: &no},
	}}
	require.NoError(t, domain.ValidateSettingsShape(s))

	s.Capabilities = map[string]domain.CapabilityPolicy{
		"":             {Allow: &no},
		"arbor:":       {Allow: &no},
		"memory":       {Allow: &no}, // a bare name is not a capability: the import specifier is
		"arbor:memory": {Hosts: []string{"x.example"}},
		"arbor:http":   {Hosts: []string{"https://api.example.com/v1", ""}},
	}
	err := domain.ValidateSettingsShape(s)
	require.Error(t, err)
	fields := map[string]string{}
	for _, d := range domain.As(err).Details {
		fields[d.Field] = d.Code
	}
	assert.Equal(t, map[string]string{
		"capability.":                    "format.module",
		"capability.arbor:":              "format.module",
		"capability.memory":              "format.module",
		"capability.arbor:http.hosts[0]": "format.host",
		"capability.arbor:http.hosts[1]": "format.host",
	}, fields)
}

// arbor:node's policy is {"scopes": [...], "apps": [...]}: the coarse
// scopes the module acts with and the apps it may act on ("self", "*" or
// a name). It reads back as written; hosts beside scopes or apps is not a
// policy.
func TestCapabilityPolicyJSON_Node(t *testing.T) {
	var s domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{"capability":{"arbor:node":{"scopes":["admin:read","settings:write"],"apps":["self","assistant"]}}}`), &s))
	p := s.Capabilities[domain.NodeModule]
	assert.Nil(t, p.Allow)
	assert.Nil(t, p.Hosts)
	assert.Equal(t, []string{"admin:read", "settings:write"}, p.Scopes)
	assert.Equal(t, []string{"self", "assistant"}, p.Apps)
	assert.False(t, p.Refused())

	raw, err := json.Marshal(s.Capabilities)
	require.NoError(t, err)
	assert.JSONEq(t, `{"arbor:node":{"scopes":["admin:read","settings:write"],"apps":["self","assistant"]}}`, string(raw))

	var empty domain.CapabilityPolicy
	require.NoError(t, json.Unmarshal([]byte(`{"scopes":["admin:read"],"apps":[]}`), &empty))
	assert.NotNil(t, empty.Apps, "an empty list is no app, not every app")
	raw, err = json.Marshal(empty)
	require.NoError(t, err)
	assert.JSONEq(t, `{"scopes":["admin:read"],"apps":[]}`, string(raw))

	for _, bad := range []string{`{"scopes":"admin:read"}`, `{"hosts":["x.example"],"scopes":["admin:read"]}`, `{"apps":["self"],"hosts":[]}`, `{}`} {
		var p domain.CapabilityPolicy
		assert.Error(t, json.Unmarshal([]byte(bad), &p), bad)
	}
}

// The node policy's shape: scopes and apps on arbor:node only, each scope
// a coarse scope, each app self, * or a name.
func TestValidateSettingsShape_NodeCapability(t *testing.T) {
	s := domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}, Capabilities: map[string]domain.CapabilityPolicy{
		domain.NodeModule: {Scopes: []string{domain.ScopeAdminRead, domain.ScopeSettingsWrite}, Apps: []string{"self", "*", "assistant"}},
	}}
	require.NoError(t, domain.ValidateSettingsShape(s))

	s.Capabilities = map[string]domain.CapabilityPolicy{
		domain.NodeModule: {Scopes: []string{"admin:read", "root"}, Apps: []string{"self", "", "a b"}},
		"arbor:http":      {Scopes: []string{"admin:read"}},
		"arbor:memory":    {Apps: []string{"self"}},
	}
	err := domain.ValidateSettingsShape(s)
	require.Error(t, err)
	fields := map[string]string{}
	for _, d := range domain.As(err).Details {
		fields[d.Field] = d.Code
	}
	assert.Equal(t, map[string]string{
		"capability.arbor:node.scopes[1]": "format.scope",
		"capability.arbor:node.apps[1]":   "format.app",
		"capability.arbor:node.apps[2]":   "format.app",
		"capability.arbor:http.scopes":    "scopes_node_only",
		"capability.arbor:memory.apps":    "apps_node_only",
	}, fields)
}

// The node policy pinned on a session answers which apps it reaches: self
// is the importing app, * every app, a name that app; no list, none.
func TestNodePolicyReaches(t *testing.T) {
	p := domain.NodePolicy{Scopes: []string{domain.ScopeAdminRead}, Apps: []string{"self", "assistant"}}
	assert.True(t, p.Reaches("monitor", "monitor"))
	assert.True(t, p.Reaches("monitor", "assistant"))
	assert.False(t, p.Reaches("monitor", "steward"))
	assert.True(t, domain.NodePolicy{Apps: []string{"*"}}.Reaches("monitor", "anything"))
	assert.False(t, domain.NodePolicy{Apps: []string{}}.Reaches("monitor", "monitor"))
	assert.False(t, domain.NodePolicy{}.Reaches("monitor", "monitor"))
	assert.False(t, p.Reaches("monitor", ""), "no app is no app")
}

// A scope an identity holds is one it carries or one a wider scope
// implies, as the edge reads it: admin:write implies admin:read,
// bundles:publish and settings:write; sessions:read_all implies
// sessions:read.
func TestIdentityHolds(t *testing.T) {
	admin := domain.Identity{Subject: "x", Scopes: []string{domain.ScopeAdminWrite}}
	for _, s := range []string{domain.ScopeAdminRead, domain.ScopeBundlesPublish, domain.ScopeSettingsWrite, domain.ScopeAdminWrite} {
		assert.True(t, admin.Holds(s), s)
	}
	assert.False(t, admin.Holds(domain.ScopeSessionsRead))
	all := domain.Identity{Subject: "x", Scopes: []string{domain.ScopeSessionsReadAll}}
	assert.True(t, all.Holds(domain.ScopeSessionsRead))
	assert.False(t, all.Holds(domain.ScopeSessionsWrite))
	assert.False(t, domain.Identity{Subject: "x", Scopes: []string{domain.ScopeAdminRead}}.Holds(domain.ScopeSettingsWrite))
}

// {"hosts": [...]} narrows any component with a field tagged host: the
// kernel's http endpoints (http.*.url), a component's section (a test
// section here); on one with none it is refused, hosts_unsupported.
func TestHostsNarrowAComponentWithAURL(t *testing.T) {
	type repoSection struct {
		URL string `json:"url,omitempty" arbor:"scope=env,host"`
	}
	w, err := domain.ComposeSettings(domain.SettingsSection{Section: "repos", Zero: &repoSection{},
		Docs: map[string]domain.SettingsDoc{"repos": {Description: "r"}, "repos.url": {Description: "u"}}})
	require.NoError(t, err)
	assert.True(t, w.Narrowable("arbor:http"))
	assert.True(t, w.Narrowable("arbor:repos"))
	assert.False(t, w.Narrowable("arbor:memory"))
	assert.False(t, domain.KernelSettings().Narrowable("arbor:repos"))

	s := domain.AppSettings{Capabilities: map[string]domain.CapabilityPolicy{
		"arbor:http": {Hosts: []string{"a.example"}}, "arbor:repos": {Hosts: []string{"git.example"}}, "arbor:memory": {Hosts: []string{"x.example"}},
	}}
	ds := w.CapabilityDetails(s)
	require.Len(t, ds, 1)
	assert.Equal(t, "capability.arbor:memory.hosts", ds[0].Field)
	assert.Equal(t, "hosts_unsupported", ds[0].Code)

	s = s.WithSection("repos", json.RawMessage(`{"url":"https://git.example/a.git"}`))
	s.HTTP = map[string]domain.HTTPEndpointSettings{"crm": {URL: "https://a.example"}}
	assert.Equal(t, map[string]string{"repos.url": "https://git.example/a.git"}, w.HostValues(s, "arbor:repos"))
	assert.Equal(t, map[string]string{"http.crm.url": "https://a.example"}, w.HostValues(s, "arbor:http"))
}
