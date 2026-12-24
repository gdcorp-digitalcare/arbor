package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
)

func codingManifest(uses bool) domain.Manifest {
	m := domain.Manifest{App: "fixer", Roots: []string{"fixer"}, Agents: map[string]domain.AgentDef{"fixer": {Instructions: "x"}}}
	if uses {
		m.Uses = map[string]json.RawMessage{domain.CodingModule: json.RawMessage(`{}`)}
	}
	return m
}

func codingFields(ds []domain.Detail) []string {
	out := []string{}
	for _, d := range ds {
		out = append(out, d.Field+":"+d.Code)
	}
	return out
}

// withCoding is s with c as its coding section (the module's).
func withCoding(t *testing.T, s domain.AppSettings, c codingmod.Config) domain.AppSettings {
	t.Helper()
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	return s.WithSection(codingmod.Name, raw)
}

// A bundle that uses the coding module needs a repository or the local
// clone: without either a revision is refused (a workspace could open
// nothing), and the sandbox off is a warning.
func TestCodingRequirement(t *testing.T) {
	s := domain.AppSettings{App: "fixer"}
	assert.Nil(t, catalog.RequirementsOf(nil, codingManifest(false), s, nil, nil).Coding)
	assert.NotContains(t, codingFields(catalog.CheckRevision(nil, codingManifest(false), s, nil, nil).Blocking), "coding.repo:required")

	m := codingManifest(true)
	r := catalog.RequirementsOf(nil, m, s, nil, nil).Coding
	require.NotNil(t, r)
	assert.False(t, r.Satisfied)
	assert.Equal(t, codingmod.SandboxAuto, r.Sandbox)
	assert.Contains(t, codingFields(catalog.CheckRevision(nil, m, s, nil, nil).Blocking), "coding.repo:required")
	assert.Error(t, catalog.CheckCrashRisk(m, s), "a session is refused too")
	assert.Contains(t, codingFields(catalog.RequirementWarnings(catalog.RequirementsOf(nil, m, s, nil, nil))), "coding.repo:required")

	s = withCoding(t, s, codingmod.Config{Repos: map[string]codingmod.Repo{"app": {URL: "/srv/app.git"}, "empty": {}}})
	r = catalog.RequirementsOf(nil, m, s, nil, nil).Coding
	assert.True(t, r.Satisfied)
	assert.Equal(t, []string{"app"}, r.Repos)
	assert.NotContains(t, codingFields(catalog.CheckRevision(nil, m, s, nil, nil).Blocking), "coding.repo:required")

	s = withCoding(t, s, codingmod.Config{Workspace: &codingmod.WorkspaceSection{Local: "/Users/me/app"}, Sandbox: codingmod.SandboxNone})
	check := catalog.CheckRevision(nil, m, s, nil, nil)
	assert.NotContains(t, codingFields(check.Blocking), "coding.repo:required", "the local clone is enough")
	assert.Contains(t, codingFields(check.Warnings), "coding.sandbox:sandbox_off")
}

// The environment refuses the module as it refuses any (capability.arbor:coding:
// false, by its specifier arbor:coding).
func TestCodingCapabilityRefused(t *testing.T) {
	m := codingManifest(true)
	caps := []string{domain.CapabilityName(domain.CodingModule)}
	s := withCoding(t, domain.AppSettings{App: "fixer"}, codingmod.Config{Repos: map[string]codingmod.Repo{"app": {URL: "/srv/app.git"}}})
	require.NoError(t, catalog.CheckCapabilities(nil, m, s, caps))
	no := false
	s.Capabilities = map[string]domain.CapabilityPolicy{domain.CapabilityName(domain.CodingModule): {Allow: &no}}
	err := catalog.CheckCapabilities(nil, m, s, caps)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "coding")
	assert.Error(t, catalog.CheckCapabilities(nil, m, domain.AppSettings{App: "fixer"}, []string{"arbor:http"}), "a node without the module")
}

// capability.arbor:coding narrows the module as capability.arbor:http does:
// {"hosts": [...]} allows only the repositories whose URL's host is listed
// (coding.repo.*.url is tagged host); one off the list, or a path on the
// node, refuses the module, the way an endpoint off the list refuses
// arbor:http.
func TestCodingCapabilityNarrowsTheRepositories(t *testing.T) {
	m := codingManifest(true)
	caps := []string{domain.CapabilityName(domain.CodingModule)}
	name := domain.CapabilityName(domain.CodingModule)
	s := withCoding(t, domain.AppSettings{App: "fixer"}, codingmod.Config{Repos: map[string]codingmod.Repo{"app": {URL: "https://github.com/acme/app.git"}}})
	s.Capabilities = map[string]domain.CapabilityPolicy{name: {Hosts: []string{"github.com"}}}
	require.NoError(t, catalog.CheckCapabilities(shipped(), m, s, caps))

	s = withCoding(t, s, codingmod.Config{Repos: map[string]codingmod.Repo{"app": {URL: "https://github.com/acme/app.git"}, "lib": {URL: "/srv/lib.git"}}})
	err := catalog.CheckCapabilities(shipped(), m, s, caps)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, catalog.CodeCapabilityRefused), "%v", err)
	assert.Contains(t, domain.As(err).Details[0].Message, "coding.repo.lib.url")
	reqs := catalog.RequirementsOf(shipped(), m, s, nil, caps)
	require.Len(t, reqs.Capabilities, 1)
	assert.Equal(t, catalog.CapabilityRefused, reqs.Capabilities[0].Status)
}

// The trifecta, stated (docs/2026-11-09-design-coding-tools.md §3): a coding actor
// always reads untrusted content (the repository); it holds credentials when
// coding.env or a repository's auth names a reference; it reaches out when
// coding.network.allow names a host or a repository may be pushed. All three
// are a warning, which coding.trifecta: acknowledged clears; not a control.
func TestCodingTrifectaIsStated(t *testing.T) {
	m := codingManifest(true)
	warn := func(c codingmod.Config) []string {
		return codingFields(catalog.CheckRevision(nil, m, withCoding(t, domain.AppSettings{App: "fixer"}, c), nil, nil).Warnings)
	}
	noPush := map[string]codingmod.Repo{"app": {URL: "/srv/app.git", Push: codingmod.PushNone}}
	assert.NotContains(t, warn(codingmod.Config{Repos: noPush}), "coding.trifecta:trifecta", "no credential, no way out")
	pushTok := map[string]codingmod.Repo{"app": {URL: "https://x/app.git", Auth: "secret:gh"}}
	assert.Contains(t, warn(codingmod.Config{Repos: pushTok}), "coding.trifecta:trifecta", "a token and a push")
	envNet := codingmod.Config{Repos: noPush, Env: map[string]string{"NPM_TOKEN": "secret:npm"}, Network: &codingmod.Network{Allow: []string{"registry.npmjs.org"}}}
	assert.Contains(t, warn(envNet), "coding.trifecta:trifecta", "a referenced variable and an allowed host")
	lit := codingmod.Config{Repos: noPush, Env: map[string]string{"NODE_ENV": "dev"}, Network: &codingmod.Network{Allow: []string{"registry.npmjs.org"}}}
	assert.NotContains(t, warn(lit), "coding.trifecta:trifecta", "a literal is no credential")
	envNet.Trifecta = "acknowledged"
	assert.NotContains(t, warn(envNet), "coding.trifecta:trifecta", "a person read it")
	r := catalog.RequirementsOf(nil, m, withCoding(t, domain.AppSettings{App: "fixer"}, codingmod.Config{Repos: pushTok}), nil, nil).Coding
	assert.Equal(t, catalog.Trifecta{Untrusted: true, Private: true, Outward: true}, r.Trifecta)
}
