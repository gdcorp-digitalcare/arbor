package arbor_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
)

const settingsYAML = `
name: care
role:
  user: [anonymous, customer, employee]
var:
  FRONT_PROMPT: "You are the front-line care agent. Be brief."
app:
  lifetime:
    max: 6h
actor:
  observer:
    lifetime: {max: 30m, onCrash: park}
`

func TestParseSettings_YAMLAndJSONAgree(t *testing.T) {
	fromYAML, err := arbor.ParseSettings([]byte(settingsYAML), ".yaml")
	require.NoError(t, err)
	fromJSON, err := arbor.ParseSettings([]byte(`{
	  "name": "care",
	  "role": {"user": ["anonymous", "customer", "employee"]},
	  "var": {"FRONT_PROMPT": "You are the front-line care agent. Be brief."},
	  "app": {"lifetime": {"max": "6h"}},
	  "actor": {"observer": {"lifetime": {"max": "30m", "onCrash": "park"}}}
	}`), ".json")
	require.NoError(t, err)
	assert.Equal(t, fromJSON, fromYAML)

	assert.Equal(t, "care", fromYAML.App)
	assert.Equal(t, map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer), domain.AdmitAudience(domain.AudienceEmployee)}}, fromYAML.Roles)
	assert.Equal(t, 6*time.Hour, fromYAML.Lifetime.Max.D())
	assert.Equal(t, domain.CrashPark, fromYAML.Actors["observer"].Lifetime.OnCrash)
	require.NoError(t, domain.ValidateSettingsShape(fromYAML))

	_, err = arbor.ParseSettings([]byte("name: [unclosed"), ".yml")
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	_, err = arbor.ParseSettings([]byte(`{"name": 1}`), ".json")
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
}

// The shipped example app, built from its sources as the node builds it at
// boot, and its settings pass the same checks the node runs: the settings
// carry the endpoints, and the researcher is routed to a second model while
// the observer stays on the app-wide one. (This read examples/care.json, a
// plain manifest, and checked its model defaults; that file went with
// manifest intake, since Arbor takes sources only.)
func TestExampleCareFilesValidate(t *testing.T) {
	loader, err := script.NewLoader(script.Options{Clock: arbor.SystemClock{}, IDs: arbor.UUIDGen{}})
	require.NoError(t, err)
	app := buildtest.App(t, "examples/care-ts")
	res, err := build.Build(context.Background(), loader, build.Options{Dir: app, SDK: filepath.Join(app, "..", "..", "sdk")})
	require.NoError(t, err)
	m, err := domain.ParseManifest(res.Manifest)
	require.NoError(t, err)

	s, err := arbor.ReadSettingsFile(filepath.Join("examples", "care.settings.yaml"))
	require.NoError(t, err)
	require.NoError(t, domain.ValidateSettings(s, m))
	require.NotNil(t, s.Model)
	assert.Equal(t, domain.ModelConfig{Model: "qwen3.8:27b", API: "responses", BaseURL: "http://localhost:11434/v1"}, *s.Model)
	require.NotNil(t, s.Actors["researcher"].Model, "researcher")
	assert.Equal(t, domain.ModelConfig{Model: "bonsai", API: "chat", BaseURL: "http://localhost:11435/v1"}, *s.Actors["researcher"].Model)
	for _, name := range []string{"front", "observer"} {
		_, tuned := s.Actors[name]
		assert.False(t, tuned, name+" stays on the app-wide model")
	}
}

// The Cloudflare example maps care-ts's model roles (model.md §6 "Model
// roles"): fast to open weights on Workers AI, smart to Claude through the
// AI gateway, with no per-agent model override; and validates against the
// release, with every role mapped.
func TestCloudflareExampleMapsTheCareRoles(t *testing.T) {
	loader, err := script.NewLoader(script.Options{Clock: arbor.SystemClock{}, IDs: arbor.UUIDGen{}})
	require.NoError(t, err)
	app := buildtest.App(t, "examples/care-ts")
	res, err := build.Build(context.Background(), loader, build.Options{Dir: app, SDK: filepath.Join(app, "..", "..", "sdk")})
	require.NoError(t, err)
	m, err := domain.ParseManifest(res.Manifest)
	require.NoError(t, err)
	s, err := arbor.ReadSettingsFile(filepath.Join("examples", "settings", "cloudflare-ai-gateway.yaml"))
	require.NoError(t, err)
	require.NoError(t, domain.ValidateSettings(s, m))
	assert.Empty(t, s.Actors, "roles, not per-agent overrides")
	assert.Equal(t, "@cf/qwen/qwen3.8-27b", s.Models["fast"].Model)
	assert.Equal(t, "chat", s.Models["fast"].API)
	assert.Equal(t, "claude-sonnet-4-5", s.Models["smart"].Model)
	assert.Equal(t, "anthropic", s.Models["smart"].API)
	assert.Equal(t, "Bearer ${CLOUDFLARE_GW_API_TOKEN}", s.Models["smart"].Headers["cf-aig-authorization"])
	assert.Empty(t, s.Models["smart"].APIKey)
	for _, r := range catalog.RequirementsOf(nil, m, s, nil, nil).Models {
		assert.True(t, r.Mapped, r.Role)
	}
}

// Every settings example under examples/settings reads and validates; the
// ones naming secrets name an environment reference, resolved only at use
// (docs/tasks.md §8a), so reading them here needs none of those variables
// set.
func TestSettingsExamplesValidate(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("examples", "settings", "*.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		s, err := arbor.ReadSettingsFile(f)
		require.NoError(t, err, f)
		assert.NoError(t, domain.ValidateSettingsShape(s), f)
		assert.Equal(t, "care", s.App, f)
		require.NotNil(t, s.Model, f)
		assert.NotEmpty(t, s.Model.Model, f)
	}

	// The local example prices its model at zero on purpose (tasks 30e).
	local, err := arbor.ReadSettingsFile(filepath.Join("examples", "settings", "local-llama.yaml"))
	require.NoError(t, err)
	require.NotNil(t, local.Model.Price, "a local model priced at zero is expressible")
	for _, v := range []*float64{local.Model.Price.Input, local.Model.Price.Output, local.Model.Price.CacheRead, local.Model.Price.CacheWrite} {
		require.NotNil(t, v)
		assert.Zero(t, *v)
	}
}

// ${NAME} (and secret:<ref>) in a settings file names a reference, not a
// secret (docs/tasks.md §8a): ReadSettingsFile stores it as given, with no
// environment lookup and no error for a name that happens not to be set
// here — resolution happens only where a provider client is built from the
// config, against the node's own environment at that moment, never at
// load (secrets.ResolveRef, model/providers.Registry.For).
func TestSettingsFileKeepsSecretReferencesUnresolved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.yaml")
	require.NoError(t, os.WriteFile(path, []byte("name: care\nrole: {user: [customer]}\napp: {model: {model: m, api: chat, base_url: https://x/v1, api_key: \"${MY_KEY}\", headers: {Authorization: \"Bearer ${MY_KEY}\", X-Secret: \"secret:gw-ref\"}}}\n"), 0o600))
	s, err := arbor.ReadSettingsFile(path)
	require.NoError(t, err, "no environment lookup at load time, so an unset name is not an error here")
	assert.Equal(t, "${MY_KEY}", s.Model.APIKey)
	assert.Equal(t, "Bearer ${MY_KEY}", s.Model.Headers["Authorization"])
	assert.Equal(t, "secret:gw-ref", s.Model.Headers["X-Secret"])

	// Even with the variable set, the file's load never resolves it: that
	// is secrets.ResolveRef's job, at use.
	t.Setenv("MY_KEY", "sk-1")
	s, err = arbor.ReadSettingsFile(path)
	require.NoError(t, err)
	assert.Equal(t, "${MY_KEY}", s.Model.APIKey, "still the reference, not the value")
}
