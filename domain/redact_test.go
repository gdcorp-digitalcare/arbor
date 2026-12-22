package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A session's pinned model configs carry the operator's credentials; a
// reader of the session never sees them, at any depth of fallbacks.
func TestRedactParamsStripsCredentialsFromPinnedModels(t *testing.T) {
	in := json.RawMessage(`{"vars":{"A":"1"},"models":{"front":{"model":"m","api_key":"sk-secret-123","headers":{"Authorization":"hdr-secret-456","X-Trace":"keep?"},
		"fallbacks":[{"model":"f","api_key":"sk-secret-789","headers":{"Authorization":"hdr-secret-000"}}]}}}`)
	out := string(domain.RedactParams(in))
	for _, secret := range []string{"sk-secret-123", "sk-secret-789", "hdr-secret-456", "hdr-secret-000", "api_key"} {
		assert.NotContains(t, out, secret)
	}
	assert.Contains(t, out, `"vars":{"A":"1"}`, "everything else is kept")
	assert.Contains(t, out, `"model":"m"`)
	assert.Contains(t, out, `"model":"f"`)
	assert.Contains(t, out, `"Authorization":"[redacted]"`, "headers keep their names, lose their values")

	// Nothing to redact: returned as given.
	plain := json.RawMessage(`{"vars":{"A":"1"}}`)
	assert.Equal(t, plain, domain.RedactParams(plain))
	assert.Equal(t, json.RawMessage(`[1,2]`), domain.RedactParams(json.RawMessage(`[1,2]`)))
	assert.Nil(t, domain.RedactParams(nil))
}

// Settings carry the operator's model credentials at two places: the
// app-wide model and any agents.<name>.model override, each possibly with
// its own fallback chain. A reader of settings never sees either, but keeps
// everything else (roles, capabilities, supervisor).
func TestRedactSettingsStripsModelCredentialsEverywhereTheyAppear(t *testing.T) {
	in := domain.AppSettings{
		App:          "care",
		Roles:        map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
		Capabilities: map[string]domain.CapabilityPolicy{"arbor:http": {Hosts: []string{"api.example"}}},
		Actors: map[string]domain.ActorTuning{
			"one": {Model: &domain.ModelConfig{Model: "m2", APIKey: "sk-agent-secret", Headers: map[string]string{"X-Key": "hdr-agent-secret"}}},
			"two": {}, // no model override: nothing to redact, left alone
		},
		Models: map[string]domain.ModelConfig{
			"fast": {Model: "m3", APIKey: "sk-role-secret", Headers: map[string]string{"X-Role": "hdr-role-secret"}},
		},
		AppWideSettings: domain.AppWideSettings{Model: &domain.ModelConfig{
			Model: "m", APIKey: "sk-app-secret", Headers: map[string]string{"Authorization": "hdr-app-secret"},
			Fallbacks: []domain.ModelConfig{{Model: "fb", APIKey: "sk-app-fb-secret"}},
		}}}
	out := domain.RedactSettings(in)

	require.Contains(t, out.Models, "fast")
	assert.Empty(t, out.Models["fast"].APIKey, "a model role's credential is redacted like the app's and an agent's")
	assert.Equal(t, domain.Redacted, out.Models["fast"].Headers["X-Role"])

	require.NotNil(t, out.Model)
	assert.Empty(t, out.Model.APIKey)
	assert.Equal(t, domain.Redacted, out.Model.Headers["Authorization"])
	require.Len(t, out.Model.Fallbacks, 1)
	assert.Empty(t, out.Model.Fallbacks[0].APIKey)

	require.NotNil(t, out.Actors["one"].Model)
	assert.Empty(t, out.Actors["one"].Model.APIKey)
	assert.Equal(t, domain.Redacted, out.Actors["one"].Model.Headers["X-Key"])
	assert.Nil(t, out.Actors["two"].Model)

	// Everything else is kept.
	assert.Equal(t, "care", out.App)
	assert.Equal(t, in.Roles, out.Roles)
	assert.Equal(t, in.Capabilities, out.Capabilities)

	// The caller's own copy is untouched: redaction never mutates in place.
	assert.Equal(t, "sk-app-secret", in.Model.APIKey)
	assert.Equal(t, "hdr-app-secret", in.Model.Headers["Authorization"])
	assert.Equal(t, "sk-agent-secret", in.Actors["one"].Model.APIKey)

	// No model anywhere: returned as given, Settings stays nil-safe.
	bare := domain.AppSettings{App: "care"}
	assert.Equal(t, bare, domain.RedactSettings(bare))
}

// The node's own --model-header flags are boot configuration, not an
// operator's stored settings: unlike RedactSettings' blanket redaction of
// every header, only a header whose name looks like a credential
// (authorization, api-key, token — case-insensitive) is hidden; a routing
// header such as a gateway id is shown as given. A "${VAR}" reference is
// never hidden either way, matching RedactSettings' treatment of a
// settings header reference.
func TestRedactNodeHeadersOnlyHidesCredentialNames(t *testing.T) {
	in := map[string]string{
		"cf-aig-gateway-id": "my-gateway",
		"Authorization":     "Bearer literal-secret",
		"X-Api-Key":         "literal-key",
		"X-Auth-Token":      "${API_TOKEN}",
		"X-Trace":           "keep-me",
	}
	out := domain.RedactNodeHeaders(in)

	assert.Equal(t, "my-gateway", out["cf-aig-gateway-id"], "a routing header is not a credential by name")
	assert.Equal(t, domain.Redacted, out["Authorization"])
	assert.Equal(t, domain.Redacted, out["X-Api-Key"])
	assert.Equal(t, "${API_TOKEN}", out["X-Auth-Token"], "a reference is not a secret, even under a credential-looking name")
	assert.Equal(t, "keep-me", out["X-Trace"])

	// The caller's own map is untouched.
	assert.Equal(t, "Bearer literal-secret", in["Authorization"])

	assert.Nil(t, domain.RedactNodeHeaders(nil))
	assert.Empty(t, domain.RedactNodeHeaders(map[string]string{}))
}

// The plan's sources a session pins (PlanSources: the node's base model,
// the providers' endpoints, credentials and all) are the kernel's
// provenance for a later overlay's plan: a reader never sees them.
func TestRedactParamsLeavesThePlansSourcesOut(t *testing.T) {
	in := json.RawMessage(`{"vars":{"A":"1"},"sources":{"settings":"abc","base":{"model":"b","api_key":"sk-base-secret"},
		"providers":{"cf":{"endpoint":{"provider":"cf","api":"chat","api_key":"sk-cf-secret"}}}}}`)
	out := string(domain.RedactParams(in))
	assert.JSONEq(t, `{"vars":{"A":"1"}}`, out)
}

// A settings document's digest is the document's: the record's members
// (name, version, time of the last put) do not change it; a key does.
func TestSettingsDigestIsTheDocuments(t *testing.T) {
	a := domain.AppSettings{App: "care", Vars: map[string]string{"A": "1"}, Version: 3}
	b := domain.AppSettings{App: "other", Vars: map[string]string{"A": "1"}, Version: 9}
	assert.Equal(t, domain.SettingsDigest(a), domain.SettingsDigest(b))
	b.Vars["A"] = "2"
	assert.NotEqual(t, domain.SettingsDigest(a), domain.SettingsDigest(b))
}
