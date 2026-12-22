package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func ptr[T any](v T) *T { return &v }

// A model config is a policy: the model it names is the primary, and its
// fallbacks are tried in order when the primary cannot serve a call. A
// fallback is its own endpoint and takes the primary's generation options
// unless it sets its own.
func TestModelConfigPolicy(t *testing.T) {
	var cfg domain.ModelConfig
	require.NoError(t, json.Unmarshal([]byte(`{
		"model":"claude-opus-5","api":"anthropic","base_url":"https://a","api_key":"ka",
		"headers":{"x-gw":"1"},"temperature":0.3,"max_tokens":2000,"reasoning":"high",
		"options":{"anthropic":{"seed":7},"responses":{"seed":8},"chat":{"seed":6}},
		"fallbacks":[
			{"model":"gpt-x","api":"responses","base_url":"https://o","api_key":"ko"},
			{"model":"qwen","api":"chat","base_url":"http://local/v1","max_tokens":800,"reasoning":"none","options":{"chat":{"seed":9,"top_k":40}}}
		],
		"strategy":{"retries":1,"backoff":"250ms","idle_timeout":"90s","retract":false}
	}`), &cfg))
	require.NoError(t, cfg.Validate("model"))

	p := cfg.Policy()
	require.Len(t, p.Candidates, 3)
	primary, second, third := p.Candidates[0], p.Candidates[1], p.Candidates[2]

	assert.Equal(t, "claude-opus-5", primary.Model)
	assert.Empty(t, primary.Fallbacks, "a candidate is one endpoint")
	assert.Nil(t, primary.Strategy)

	assert.Equal(t, "gpt-x", second.Model)
	assert.Equal(t, "responses", second.API)
	assert.Equal(t, "https://o", second.BaseURL)
	assert.Equal(t, "ko", second.APIKey)
	assert.Empty(t, second.Headers, "credentials and headers are never inherited: they belong to an endpoint")
	assert.Equal(t, 0.3, *second.Temperature, "generation options are inherited")
	assert.Equal(t, 2000, second.MaxTokens)
	assert.Equal(t, "high", second.Reasoning)
	assert.JSONEq(t, `8`, string(second.OptionsFor()["seed"]), "a fallback takes the entry of its own API")

	assert.Equal(t, 800, third.MaxTokens, "and overridden by the fallback's own")
	assert.Equal(t, "none", third.Reasoning)
	assert.JSONEq(t, `9`, string(third.OptionsFor()["seed"]))
	assert.JSONEq(t, `40`, string(third.OptionsFor()["top_k"]))

	assert.Equal(t, 1, p.Strategy.Retries)
	assert.Equal(t, 250*time.Millisecond, p.Strategy.Backoff)
	assert.Equal(t, 90*time.Second, p.Strategy.IdleTimeout)
	assert.False(t, p.Strategy.Retract)
	assert.True(t, p.Strategy.FallbackOnRefusal, "unset fields take the defaults")
	assert.Equal(t, domain.DefaultModelStrategy().MaxBackoff, p.Strategy.MaxBackoff)
}

func TestModelPolicyDefaults(t *testing.T) {
	p := domain.ModelConfig{Model: "m"}.Policy()
	require.Len(t, p.Candidates, 1)
	assert.Equal(t, domain.DefaultModelStrategy(), p.Strategy)
	assert.Equal(t, 2, p.Strategy.Retries)
	assert.True(t, p.Strategy.Retract, "a visible restart beats dead air")
	assert.True(t, p.Strategy.FallbackOnRefusal)

	zero := domain.ModelConfig{Model: "m", Strategy: &domain.ModelStrategy{Retries: ptr(0)}}.Policy()
	assert.Equal(t, 0, zero.Strategy.Retries, "zero retries is a setting, not an absence")
}

// Layers merge: fallbacks are replaced whole by the layer that sets them
// (a list has no keys to merge by); the strategy merges field by field.
func TestModelConfigMergePolicy(t *testing.T) {
	base := domain.ModelConfig{
		Model:     "a",
		Fallbacks: []domain.ModelConfig{{Model: "b", API: "chat", BaseURL: "http://b"}},
		Strategy:  &domain.ModelStrategy{Retries: ptr(3), IdleTimeout: domain.Duration(time.Minute)},
		Limits:    &domain.ModelLimits{MaxConcurrent: 8},
	}
	over := domain.ModelConfig{
		Fallbacks: []domain.ModelConfig{{Model: "c", API: "chat", BaseURL: "http://c"}, {Model: "d", API: "chat", BaseURL: "http://d"}},
		Strategy:  &domain.ModelStrategy{Retract: ptr(false)},
		Limits:    &domain.ModelLimits{PerMinute: 600},
	}
	got := base.Merge(over)
	require.Len(t, got.Fallbacks, 2)
	assert.Equal(t, "c", got.Fallbacks[0].Model)
	assert.Equal(t, 3, *got.Strategy.Retries)
	assert.Equal(t, domain.Duration(time.Minute), got.Strategy.IdleTimeout)
	assert.False(t, *got.Strategy.Retract)
	assert.Equal(t, 8, got.Limits.MaxConcurrent)
	assert.Equal(t, 600, got.Limits.PerMinute)
	assert.Len(t, base.Fallbacks, 1, "Merge never writes through")
	assert.Nil(t, base.Strategy.Retract)

	assert.Len(t, base.Merge(domain.ModelConfig{Reasoning: "low"}).Fallbacks, 1, "a layer that sets none keeps them")
}

func TestModelPolicyValidation(t *testing.T) {
	for name, tc := range map[string]struct {
		doc   string
		field string
		code  string
	}{
		"fallback without a model": {`{"model":"a","fallbacks":[{"api":"chat","base_url":"http://b"}]}`, "model.fallbacks[0].model", "required"},
		"fallback without an api":  {`{"model":"a","fallbacks":[{"model":"b","base_url":"http://b"}]}`, "model.fallbacks[0].api", "required"},
		"fallback with a bad api":  {`{"model":"a","fallbacks":[{"model":"b","api":"grpc","base_url":"http://b"}]}`, "model.fallbacks[0].api", "enum"},
		"nested fallbacks":         {`{"model":"a","fallbacks":[{"model":"b","api":"chat","base_url":"http://b","fallbacks":[{"model":"c","api":"chat"}]}]}`, "model.fallbacks[0].fallbacks", "not_allowed"},
		"strategy on a fallback":   {`{"model":"a","fallbacks":[{"model":"b","api":"chat","base_url":"http://b","strategy":{"retries":1}}]}`, "model.fallbacks[0].strategy", "not_allowed"},
		"too many candidates":      {`{"model":"a","fallbacks":[{"model":"b","api":"chat"},{"model":"c","api":"chat"},{"model":"d","api":"chat"},{"model":"e","api":"chat"},{"model":"f","api":"chat"}]}`, "model.fallbacks", "max_items"},
		"negative retries":         {`{"model":"a","strategy":{"retries":-1}}`, "model.strategy.retries", "range"},
		"too many retries":         {`{"model":"a","strategy":{"retries":9}}`, "model.strategy.retries", "range"},
		"negative concurrency":     {`{"model":"a","limits":{"max_concurrent":-1}}`, "model.limits.max_concurrent", "range"},
	} {
		var cfg domain.ModelConfig
		require.NoError(t, json.Unmarshal([]byte(tc.doc), &cfg), name)
		err := cfg.Validate("model")
		require.Error(t, err, name)
		got := map[string]string{}
		for _, d := range domain.As(err).Details {
			got[d.Field] = d.Code
		}
		assert.Equal(t, tc.code, got[tc.field], "%s: details %v", name, got)
	}
}

// A layer may set fallbacks and leave the primary model to a lower layer;
// the resolved policy must name it.
func TestResolvedPolicyNamesItsPrimary(t *testing.T) {
	layer := domain.ModelConfig{Fallbacks: []domain.ModelConfig{{Model: "b", API: "chat"}}}
	require.NoError(t, layer.Validate("agents.one.model"), "a layer is partial")
	err := layer.CheckResolved("models.one")
	require.Error(t, err)
	assert.Equal(t, "models.one.model", domain.As(err).Details[0].Field)
	assert.NoError(t, domain.ModelConfig{Model: "a"}.Merge(layer).CheckResolved("models.one"))
}

// A policy belongs to settings: a bundle may set generation options only.
func TestManifestRejectsPolicyInDefaults(t *testing.T) {
	_, err := domain.ParseManifest(json.RawMessage(`{
		"app":"care","roots":["front"], "session": {"exposed": ["front"]},
		"agents":{"front":{"instructions":"x","defaults":{"reasoning":"low",
			"fallbacks":[{"model":"b","api":"chat","base_url":"http://b"}],
			"strategy":{"retries":1},"limits":{"max_concurrent":2}}}}
	}`))
	require.Error(t, err)
	got := map[string]string{}
	for _, d := range domain.As(err).Details {
		got[d.Field] = d.Code
	}
	for _, f := range []string{"fallbacks", "strategy", "limits"} {
		assert.Equal(t, "not_allowed", got["agents.front.defaults."+f], f)
	}
}

// The endpoint key identifies a client and a circuit: credentials and
// headers are part of it without being readable from it.
func TestModelConfigKeys(t *testing.T) {
	a := domain.ModelConfig{Model: "m", API: "chat", BaseURL: "http://x/v1", APIKey: "secret-1"}
	b := a
	b.APIKey = "secret-2"
	c := a
	c.Model = "other"
	assert.NotEqual(t, a.EndpointKey(), b.EndpointKey(), "another credential is another client")
	assert.Equal(t, a.EndpointKey(), c.EndpointKey(), "one endpoint serves many models")
	assert.NotContains(t, a.EndpointKey(), "secret-1")
	assert.NotEqual(t, a.CircuitKey(), c.CircuitKey(), "a circuit is per endpoint and model")
	assert.Contains(t, a.CircuitKey(), "m")
}

func TestCostJSON(t *testing.T) {
	c := domain.Cost{Priced: true, Total: 1250, Input: 500, Output: 750, Source: domain.CostFromSheet, SheetVersion: "2026-09-29"}
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	assert.JSONEq(t, `{"priced":true,"total_micros":1250,"input_micros":500,"output_micros":750,"cache_read_micros":0,"cache_write_micros":0,"reasoning_micros":0,"source":"price_sheet","sheet_version":"2026-09-29"}`, string(raw))

	raw, err = json.Marshal(domain.Unpriced())
	require.NoError(t, err)
	assert.JSONEq(t, `{"priced":false,"total_micros":null,"source":"unpriced"}`, string(raw), "an unknown cost is null, never zero")

	var back domain.Cost
	require.NoError(t, json.Unmarshal(raw, &back))
	assert.False(t, back.Priced)
	assert.Equal(t, domain.CostUnpriced, back.Source)
}
