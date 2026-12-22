package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A model config may name a provider (docs/2026-10-08-design-providers.md §2): a name
// of the provider records' form; a fallback that names one needs no api of
// its own (the provider gives it). A bundle's defaults never name one: a
// provider is fleet configuration, chosen by settings.
func TestModelConfigProviderIsValidated(t *testing.T) {
	assert.True(t, domain.ValidProviderName("cf"))
	assert.True(t, domain.ValidProviderName("local-2"))
	assert.False(t, domain.ValidProviderName("CF"))
	assert.False(t, domain.ValidProviderName("2cf"))
	assert.False(t, domain.ValidProviderName(""))

	assert.NoError(t, domain.ModelConfig{Provider: "cf", Model: "qwen3.8-27b"}.Validate("models.fast"))
	err := domain.ModelConfig{Provider: "Not A Name"}.Validate("models.fast")
	require.Error(t, err)
	assert.Equal(t, "format", settingsCodes(t, err)["models.fast.provider"])

	withFallback := domain.ModelConfig{Provider: "cf", Model: "a", Fallbacks: []domain.ModelConfig{{Provider: "anthropic", Model: "b"}}}
	assert.NoError(t, withFallback.Validate("model"), "a fallback on a provider names no api of its own")
	bare := domain.ModelConfig{Model: "a", Fallbacks: []domain.ModelConfig{{Model: "b"}}}
	assert.Equal(t, "required", settingsCodes(t, bare.Validate("model"))["model.fallbacks[0].api"], "without one it still does")

	_, err = domain.ParseManifest([]byte(`{"app":"care","roots":["front"], "session": {"exposed": ["front"]},"agents":{"front":{"behavior":"agent","defaults":{"provider":"cf","model":"m"}}}}`))
	require.Error(t, err)
	assert.Contains(t, domain.As(err).Details, domain.FieldDetail("agents.front.defaults.provider", "not_allowed", "a provider is a setting, not bundle content"))
}

// Merge carries the provider a layer names; a layer that moves the
// endpoint to another origin without naming one leaves the provider behind
// with its credentials.
func TestModelConfigMergeCarriesTheProvider(t *testing.T) {
	cf := domain.ModelConfig{Provider: "cf", API: "chat", BaseURL: "https://gw.example/v1", APIKey: "k", Model: "a"}
	got := domain.ModelConfig{}.Merge(cf)
	assert.Equal(t, "cf", got.Provider)
	assert.Equal(t, "cf", got.Merge(domain.ModelConfig{Model: "b"}).Provider, "another model on the same provider")
	assert.Equal(t, "cf", got.Merge(domain.ModelConfig{BaseURL: "https://gw.example/other/v1"}).Provider, "another path on the same origin")
	moved := got.Merge(domain.ModelConfig{BaseURL: "http://localhost:11434/v1"})
	assert.Empty(t, moved.Provider, "another origin is no longer the provider")
	assert.Empty(t, moved.APIKey)
	assert.Equal(t, "local", got.Merge(domain.ModelConfig{Provider: "local", BaseURL: "http://localhost:11434/v1"}).Provider)
}

// One redaction rule for a model endpoint's credentials, exported for the
// provider records: a literal key and header values are hidden, references
// shown; a PUT that hands back the redacted marker keeps what is stored.
func TestRedactModelConfigAndResolveIt(t *testing.T) {
	stored := domain.ModelConfig{APIKey: "sk-live", Headers: map[string]string{"cf-aig-authorization": "Bearer t", "x-ref": "${GW}"}}
	shown := domain.RedactModelConfig(stored)
	assert.Empty(t, shown.APIKey)
	assert.Equal(t, domain.Redacted, shown.Headers["cf-aig-authorization"])
	assert.Equal(t, "${GW}", shown.Headers["x-ref"])
	assert.Equal(t, "sk-live", stored.APIKey, "the caller's config is untouched")

	back := domain.ModelConfig{APIKey: domain.Redacted, Headers: map[string]string{"cf-aig-authorization": domain.Redacted, "x-ref": "${GW}"}}
	ds := domain.ResolveRedactedModelConfig(&back, &stored, "provider")
	assert.Empty(t, ds)
	assert.Equal(t, "sk-live", back.APIKey)
	assert.Equal(t, "Bearer t", back.Headers["cf-aig-authorization"])

	fresh := domain.ModelConfig{APIKey: domain.Redacted}
	ds = domain.ResolveRedactedModelConfig(&fresh, nil, "provider")
	require.Len(t, ds, 1)
	assert.Equal(t, "provider.api_key", ds[0].Field)
}
