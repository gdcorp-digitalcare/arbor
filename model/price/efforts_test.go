package price_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/price"
)

const effortsSheet = `
version: t1
models:
  - {provider: chat, match: "vendor/small", efforts: [low, high], per_million: {input: 1, output: 2}}
  - {provider: chat, match: "vendor/plain", per_million: {input: 1, output: 2}}
`

// An entry's efforts are the levels the model accepts: found the way a
// price is, by the model's name; an entry that lists none is unknown.
func TestASheetEntryNamesTheEffortsItsModelAccepts(t *testing.T) {
	s, err := price.ParseSheet([]byte(effortsSheet))
	require.NoError(t, err)
	got, ok := s.Efforts(context.Background(), price.Request{Provider: "chat", Model: "vendor/small-v2"})
	require.True(t, ok)
	assert.Equal(t, []string{"low", "high"}, got)
	_, ok = s.Efforts(context.Background(), price.Request{Provider: "chat", Model: "vendor/plain"})
	assert.False(t, ok, "no list is unknown")
	_, ok = s.Efforts(context.Background(), price.Request{Provider: "chat", Model: "vendor/other"})
	assert.False(t, ok)
	_, ok = s.Efforts(context.Background(), price.Request{Provider: "anthropic", Model: "vendor/small"})
	assert.False(t, ok, "another API's model")

	// and by the model alone, where no API is known (a configuration's check)
	got, ok = s.EffortsOf(context.Background(), "vendor/small")
	require.True(t, ok)
	assert.Equal(t, []string{"low", "high"}, got)
	// the entry is still priced
	c, err := s.Price(context.Background(), price.Request{Provider: "chat", Model: "vendor/small", Usage: domain.Usage{Input: 1_000_000}})
	require.NoError(t, err)
	assert.Equal(t, int64(1_000_000), c.Total)
}

func TestAnEffortThatIsNotALevelIsRefused(t *testing.T) {
	for name, list := range map[string]string{"an unknown level": "[low, ludicrous]", "a repeat": "[low, low]", "an empty list": "[]", "the wrong case": "[Low]"} {
		_, err := price.ParseSheet([]byte(`
version: t1
models:
  - {provider: chat, match: m, efforts: ` + list + `, per_million: {input: 1, output: 2}}
`))
		require.Error(t, err, name)
		d := domain.As(err).Details
		require.NotEmpty(t, d, name)
		assert.Equal(t, "models[0].efforts", d[0].Field, name)
	}
}

// The chain asks each sheet in order; the first entry that lists efforts
// decides, so a configured sheet overrides the built-in one like prices do.
func TestAConfiguredSheetOverridesTheEfforts(t *testing.T) {
	over, err := price.ParseSheet([]byte(`
version: o
models:
  - {provider: chat, match: "@cf/qwen/qwen3.8-27b", efforts: [low, high], per_million: {input: 1, output: 2}}
`))
	require.NoError(t, err)
	noList, err := price.ParseSheet([]byte(`
version: n
models:
  - {provider: chat, match: "@cf/qwen/qwen3.8-27b", per_million: {input: 1, output: 2}}
`))
	require.NoError(t, err)
	req := price.Request{Provider: "chat", Model: "@cf/qwen/qwen3.8-27b"}
	chain := price.Chain(over, price.BuiltIn()).(price.Profiler)
	got, ok := chain.Efforts(context.Background(), req)
	require.True(t, ok)
	assert.Equal(t, []string{"low", "high"}, got)
	chain = price.Chain(noList, price.BuiltIn()).(price.Profiler)
	got, ok = chain.Efforts(context.Background(), req)
	require.True(t, ok, "a priced entry that lists none leaves the next sheet's list in force")
	assert.Equal(t, []string{"low", "medium", "xhigh"}, got)
}

// The built-in sheet lists efforts for the two Workers AI models whose
// documentation lists them, and for no other.
func TestTheBuiltInSheetListsOnlyWhatIsDocumented(t *testing.T) {
	s := price.BuiltIn()
	ctx := context.Background()
	got, ok := s.Efforts(ctx, price.Request{Provider: "chat", Model: "@cf/qwen/qwen3.8-27b"})
	require.True(t, ok)
	assert.Equal(t, []string{"low", "medium", "xhigh"}, got)
	got, ok = s.Efforts(ctx, price.Request{Provider: "chat", Model: "@cf/openai/gpt-oss-120b"})
	require.True(t, ok)
	assert.Equal(t, []string{"low", "medium", "high"}, got)
	assert.Equal(t, []string{"@cf/openai/gpt-oss-120b", "@cf/qwen/qwen3.8-27b"}, s.ModelsWithEfforts())
}
