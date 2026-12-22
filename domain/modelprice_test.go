package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func f64(v float64) *float64 { return &v }

// A model's price can be stated in settings (tasks 30e): dollars per
// million tokens in each bucket, input and output required (0 when it is
// free), so a local model can be priced at zero on purpose, which is a
// statement, where unpriced is an absence. The cache buckets are optional:
// absent, each is the input rate (field report 2026-10-28, decision 5).
func TestModelPriceInSettings(t *testing.T) {
	var cfg domain.ModelConfig
	require.NoError(t, json.Unmarshal([]byte(`{"model":"bonsai","api":"chat","base_url":"http://127.0.0.1:8080/v1",
		"price":{"input":0,"output":0,"cache_read":0,"cache_write":0}}`), &cfg))
	require.NotNil(t, cfg.Price)
	assert.NoError(t, cfg.Validate("model"))
	assert.Equal(t, 0.0, *cfg.Price.Output)

	bad := domain.ModelConfig{Model: "m", Price: &domain.ModelPrice{Input: f64(0), Output: f64(-1), CacheRead: f64(0)}}
	err := bad.Validate("model")
	require.Error(t, err)
	fields := map[string]string{}
	for _, d := range domain.As(err).Details {
		fields[d.Field] = d.Code
	}
	assert.Equal(t, "range", fields["model.price.output"])
	_, named := fields["model.price.cache_write"]
	assert.False(t, named, "an absent cache bucket is the input rate, not an error")

	noInput := domain.ModelConfig{Model: "m", Price: &domain.ModelPrice{Output: f64(1)}}
	err = noInput.Validate("model")
	require.Error(t, err)
	assert.Contains(t, domain.As(err).Details, domain.FieldDetail("model.price.input", "required", "input must be priced, as 0 when it is free"))
	noOutput := domain.ModelConfig{Model: "m", Price: &domain.ModelPrice{Input: f64(1)}}
	assert.Error(t, noOutput.Validate("model"), "output stays required")

	// the effective price fills each absent cache bucket with the input rate
	// and keeps what was written
	eff := domain.ModelPrice{Input: f64(3), Output: f64(15)}.Effective()
	assert.Equal(t, 3.0, *eff.CacheRead)
	assert.Equal(t, 3.0, *eff.CacheWrite)
	eff = domain.ModelPrice{Input: f64(3), Output: f64(15), CacheRead: f64(0.3)}.Effective()
	assert.Equal(t, 0.3, *eff.CacheRead)
	assert.Equal(t, 3.0, *eff.CacheWrite)

	// Layering: a layer's price replaces the one below; a layer that names
	// another model leaves the price below behind (it priced another model).
	priced := domain.ModelConfig{Model: "bonsai", Price: &domain.ModelPrice{Input: f64(0), Output: f64(0), CacheRead: f64(0), CacheWrite: f64(0)}}
	assert.NotNil(t, priced.Merge(domain.ModelConfig{MaxTokens: 10}).Price)
	assert.Nil(t, priced.Merge(domain.ModelConfig{Model: "gpt"}).Price)
	assert.Nil(t, priced.Merge(domain.ModelConfig{Model: "gpt", Fallbacks: []domain.ModelConfig{{Model: "x", API: "chat"}}}).Policy().Candidates[1].Price, "a fallback is priced by its own entry only")

	// Bundles never carry it.
	_, err = domain.ParseManifest(json.RawMessage(`{"app":"care","roots":["front"], "session": {"exposed": ["front"]},
		"agents":{"front":{"instructions":"x","defaults":{"model":"m","price":{"input":0,"output":0,"cache_read":0,"cache_write":0}}}}}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid")
	found := false
	for _, d := range domain.As(err).Details {
		found = found || d.Field == "agents.front.defaults.price"
	}
	assert.True(t, found, "price is a setting, not bundle content")
}
