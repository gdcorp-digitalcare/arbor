package price_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/price"
)

func pp(v float64) *float64 { return &v }

// A sheet built from exact entries (the prices operators typed on a
// provider's models) prices only the ids it names, by API; PerMillion is a
// sheet's price for a model as a settings price is written.
func TestSheetOfEntriesAndPerMillion(t *testing.T) {
	s := price.SheetOf("providers", []price.Entry{
		{Provider: "chat", Model: "qwen3", Price: domain.ModelPrice{Input: pp(1), Output: pp(2), CacheRead: pp(0), CacheWrite: pp(0)}},
	})
	c, err := s.Price(context.Background(), price.Request{Provider: "chat", Model: "qwen3", Usage: domain.Usage{Input: 1_000_000, Output: 1_000_000}})
	require.NoError(t, err)
	assert.True(t, c.Priced)
	assert.Equal(t, int64(3_000_000), c.Total)
	assert.Equal(t, "providers", c.SheetVersion)
	c, _ = s.Price(context.Background(), price.Request{Provider: "chat", Model: "qwen3-30b"})
	assert.False(t, c.Priced, "an exact entry is not a substring match")
	c, _ = s.Price(context.Background(), price.Request{Provider: "anthropic", Model: "qwen3"})
	assert.False(t, c.Priced, "another API's model")

	p, ok := price.BuiltIn().PerMillion(price.Request{Provider: "anthropic", Model: "claude-opus-5-5"})
	require.True(t, ok)
	require.NotNil(t, p.Input)
	assert.Greater(t, *p.Input, 0.0)
	require.NotNil(t, p.CacheWrite)
	_, ok = price.BuiltIn().PerMillion(price.Request{Provider: "chat", Model: "no-such-model"})
	assert.False(t, ok)
}
