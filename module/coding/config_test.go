package coding_test

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/workspace/engine"
)

// codingShape is what the configuration's walk, with the module's section
// composed in, says of a coding section: field:code, sorted.
func codingShape(t *testing.T, c *coding.Config) []string {
	t.Helper()
	w, err := domain.ComposeSettings(*coding.SettingsFace())
	require.NoError(t, err)
	s := domain.AppSettings{App: "fixer"}
	if c != nil {
		raw, err := json.Marshal(c)
		require.NoError(t, err)
		s = s.WithSection(coding.Name, raw)
	}
	var out []string
	for _, d := range w.SectionDetails(s) {
		out = append(out, d.Field+":"+d.Code)
	}
	sort.Strings(out)
	return out
}

// The section's shape, checked where a document is written: alias names, a
// URL per alias, auth a reference, the enums, the durations; each field
// under coding.
func TestCodingSettingsShape(t *testing.T) {
	assert.Empty(t, codingShape(t, nil))
	assert.Empty(t, codingShape(t, &coding.Config{
		Repos:     map[string]coding.Repo{"app": {URL: "https://github.com/acme/app.git", Auth: "secret:gh", Push: "branch"}, "lib-2": {URL: "/srv/lib.git", Auth: "${LIB_TOKEN}"}},
		Workspace: &coding.WorkspaceSection{Local: "/Users/me/app"}, Sandbox: "seatbelt", Checkpoint: "turn", Keep: domain.Duration(time.Hour),
		Check: map[string]string{"go": "gofmt -l"},
	}))
	got := codingShape(t, &coding.Config{
		Repos:     map[string]coding.Repo{"App": {URL: "x"}, "nourl": {}, "lit": {URL: "x", Auth: "ghp_literal"}, "p": {URL: "x", Push: "always"}, "opt": {URL: "--upload-pack=x"}},
		Workspace: &coding.WorkspaceSection{Local: "relative"}, Sandbox: "maybe", Checkpoint: "step", Keep: -1, Check: map[string]string{"go": " "},
	})
	assert.Equal(t, []string{
		"coding.check.go:required", "coding.checkpoint:enum", "coding.keep:range",
		"coding.repo.App:format.name", "coding.repo.lit.auth:format.secret_ref", "coding.repo.nourl.url:required",
		"coding.repo.opt.url:format", "coding.repo.p.push:enum", "coding.sandbox:enum", "coding.workspace.local:format.path",
	}, got)
}

// coding.env names a variable and never one the module sets (the child's
// PATH, HOME, TMPDIR and proxy); coding.network.allow names hosts, a
// leading *. for the subdomains.
func TestCodingEnvAndNetworkShape(t *testing.T) {
	assert.Empty(t, codingShape(t, &coding.Config{Env: map[string]string{"NODE_ENV": "dev", "NPM_TOKEN": "secret:npm", "_X1": "y"},
		Network: &coding.Network{Allow: []string{"registry.npmjs.org", "*.github.com"}}}))
	got := codingShape(t, &coding.Config{Env: map[string]string{"PATH": "/evil", "HTTPS_PROXY": "x", "1BAD": "x", "no-dash": "x"},
		Network: &coding.Network{Allow: []string{"https://x.com", "*", "a.com:443", ""}}})
	assert.Equal(t, []string{
		"coding.env.1BAD:format.name", "coding.env.HTTPS_PROXY:reserved", "coding.env.PATH:reserved", "coding.env.no-dash:format.name",
		"coding.network.allow.0:format.host", "coding.network.allow.1:format.host", "coding.network.allow.2:format.host", "coding.network.allow.3:format.host",
	}, got)
}

func TestCodingSettingsDefaults(t *testing.T) {
	c := coding.Config{}
	assert.Equal(t, 7*24*time.Hour, c.KeepFor())
	assert.Equal(t, coding.PushBranch, coding.Repo{}.PushOf())
	assert.Equal(t, coding.PushNone, coding.Repo{Push: "none"}.PushOf())
	assert.Empty(t, c.LocalPath())
	assert.Nil(t, c.DenyRead())
}

// The module's section is coding.*, the environment's and read live, its
// credential a secret: what the tags said of it when it was the kernel's.
func TestTheCodingSectionsPolicy(t *testing.T) {
	w, err := domain.ComposeSettings(*coding.SettingsFace())
	require.NoError(t, err)
	env := domain.Scopes{domain.LevelEnv}
	for key, want := range map[string]domain.Policy{
		"coding":               {Scopes: env, Live: true},
		"coding.repo.app.url":  {Scopes: env, Live: true},
		"coding.repo.app.auth": {Scopes: env, Live: true, Secret: true},
		"coding.sandbox":       {Scopes: env, Live: true},
		// an agent's own checks (piece 3: the first component key tagged actor)
		"coding.check.go":             {Scopes: domain.Scopes{domain.LevelEnv, domain.LevelActor}, Live: true},
		"actor.coder.coding.check.go": {Scopes: domain.Scopes{domain.LevelEnv, domain.LevelActor}, Live: true},
	} {
		got, ok := w.KeyPolicy(key)
		if assert.True(t, ok, key) {
			assert.Equal(t, want, got, key)
		}
	}
	for _, key := range []string{"actor.coder.coding.repo.app.url", "actor.coder.coding.sandbox"} {
		_, ok := w.KeyPolicy(key)
		assert.False(t, ok, "%s: an actor overrides only what the section tags actor", key)
	}
}

// WithLocal gives the section the dev node's clone when it names none, and
// keeps one it names.
func TestWithLocal(t *testing.T) {
	s, c, err := coding.WithLocal(domain.AppSettings{App: "fixer"}, "/Users/me/app")
	require.NoError(t, err)
	assert.Equal(t, "/Users/me/app", c.LocalPath())
	got, err := coding.ConfigOf(&s, "")
	require.NoError(t, err)
	assert.Equal(t, "/Users/me/app", got.LocalPath())
	_, c, err = coding.WithLocal(s, "/elsewhere")
	require.NoError(t, err)
	assert.Equal(t, "/Users/me/app", c.LocalPath())
}

// The strings a tool's description prints are held to the engine's bounds
// (engine.MaxRemoteURL, MaxHost, MaxEnvName) at the settings write, each
// past one a detail on its field, so an operator hears it there and not at
// a workspace's open, where the engine refuses it. At the bound is kept.
func TestCodingSettingsHoldTheEnginesBounds(t *testing.T) {
	host := func(n int) string { return strings.Repeat("a", n-len(".test")) + ".test" }
	url := func(n int) string { return "https://" + strings.Repeat("u", n-len("https://")) }
	env := func(n int) string { return strings.Repeat("V", n) }
	at := &coding.Config{Repos: map[string]coding.Repo{"app": {URL: url(engine.MaxRemoteURL)}},
		Env:     map[string]string{env(engine.MaxEnvName): "x"},
		Network: &coding.Network{Allow: []string{host(engine.MaxHost)}}}
	assert.Empty(t, codingShape(t, at))
	long := host(engine.MaxHost + 1)
	got := codingShape(t, &coding.Config{Repos: map[string]coding.Repo{"app": {URL: url(engine.MaxRemoteURL + 1)}},
		Env:     map[string]string{env(engine.MaxEnvName + 1): "x"},
		Network: &coding.Network{Allow: []string{"ok.test", "*." + long}}})
	assert.Equal(t, []string{"coding.env." + env(engine.MaxEnvName+1) + ":too_long", "coding.network.allow.1:too_long",
		"coding.repo.app.url:too_long"}, got)
}
