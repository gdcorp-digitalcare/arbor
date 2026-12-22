package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Gateways authenticate with extra headers (Cloudflare AI Gateway, company
// gateways). They are settings, merged key by key like options, and part of
// what identifies an endpoint's client.
func TestModelConfigHeadersMergeKeyByKey(t *testing.T) {
	base := domain.ModelConfig{Model: "m", Headers: map[string]string{"X-A": "1", "X-B": "2"}}
	over := domain.ModelConfig{Headers: map[string]string{"X-B": "two", "X-C": "3"}}
	got := base.Merge(over)
	assert.Equal(t, map[string]string{"X-A": "1", "X-B": "two", "X-C": "3"}, got.Headers)
	assert.Equal(t, map[string]string{"X-A": "1", "X-B": "2"}, base.Headers, "Merge never writes through")

	var cfg domain.ModelConfig
	require.NoError(t, json.Unmarshal([]byte(`{"model":"m","api":"anthropic","headers":{"cf-aig-authorization":"Bearer x"}}`), &cfg))
	assert.Equal(t, "Bearer x", cfg.Headers["cf-aig-authorization"])
	assert.NoError(t, cfg.Validate("model"), "anthropic is an API")
}

func TestModelConfigRejectsUnknownAPI(t *testing.T) {
	err := domain.ModelConfig{API: "gemini-live"}.Validate("model")
	require.Error(t, err)
	de := domain.As(err)
	require.NotNil(t, de)
	assert.Equal(t, "model.api", de.Details[0].Field)
	assert.Contains(t, de.Details[0].Message, "anthropic")
}

// Headers are credentials: a bundle carrying them is rejected at publish,
// like api_key and base_url.
func TestManifestRejectsHeadersInDefaults(t *testing.T) {
	_, err := domain.ParseManifest(json.RawMessage(`{
		"app":"care","roots":["front"], "session": {"exposed": ["front"]},
		"agents":{"front":{"instructions":"x","defaults":{"model":"m","headers":{"Authorization":"Bearer leak"}}}}
	}`))
	require.Error(t, err)
	de := domain.As(err)
	require.NotNil(t, de)
	var fields []string
	for _, d := range de.Details {
		fields = append(fields, d.Field)
	}
	assert.Contains(t, fields, "agents.front.defaults.headers")
}

func TestModelConfigReasoningLevels(t *testing.T) {
	for _, level := range []string{"", "none", "low", "medium", "high", "xhigh", "max"} {
		assert.NoError(t, domain.ModelConfig{Reasoning: level}.Validate("model"), level)
	}
	assert.Error(t, domain.ModelConfig{Reasoning: "enormous"}.Validate("model"))
}
