package price_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/store/memory"
)

var (
	ctx = context.Background()
	t0  = time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)
)

const sheetYAML = `
version: "2026-09-29"
models:
  - provider: anthropic
    match: claude-opus-5
    per_million: {input: 5.00, output: 25.00, cache_read: 0.50, cache_write: 6.25}
  - provider: anthropic
    match: claude-opus-5-5
    per_million: {input: 4.00, output: 20.00, cache_read: 0.20, cache_write: 5.00}
  - match: gpt-x
    per_million: {input: 2.00, output: 8.00, cache_read: 0.50, cache_write: 0}
  - match: gpt-x
    valid_from: 2026-10-01
    per_million: {input: 1.00, output: 4.00, cache_read: 0.25, cache_write: 0}
  - provider: chat
    match: qwen
    per_million: {input: 0, output: 0, cache_read: 0, cache_write: 0}
`

func sheet(t *testing.T) *price.Sheet {
	t.Helper()
	s, err := price.ParseSheet([]byte(sheetYAML))
	require.NoError(t, err)
	return s
}

func ask(provider, model string, u domain.Usage) price.Request {
	return price.Request{Provider: provider, Model: model, Usage: u, At: t0}
}

// micros = tokens x dollars per million. Input excludes cached tokens;
// output includes reasoning, which is reported as its share of the output
// cost and not added again.
func TestSheetPricesTheFiveBuckets(t *testing.T) {
	got, err := sheet(t).Price(ctx, ask("anthropic", "claude-opus-5",
		domain.Usage{Input: 1000, Output: 400, CacheRead: 10_000, CacheWrite: 2000, Reasoning: 100}))
	require.NoError(t, err)
	assert.Equal(t, domain.Cost{
		Priced: true, Source: domain.CostFromSheet, SheetVersion: "2026-09-29",
		Input: 5000, Output: 10_000, CacheRead: 5000, CacheWrite: 12_500, Reasoning: 2500,
		Total: 32_500,
	}, got)
}

// An API that charges nothing for cache writes and discounts cached input
// prices from the same five buckets.
func TestSheetPricesAnAPIWithoutCacheWrites(t *testing.T) {
	got, err := sheet(t).Price(ctx, ask("responses", "gpt-x", domain.Usage{Input: 500, Output: 200, CacheRead: 1500, Reasoning: 150}))
	require.NoError(t, err)
	assert.EqualValues(t, 1000, got.Input)
	assert.EqualValues(t, 1600, got.Output)
	assert.EqualValues(t, 750, got.CacheRead, "cached input at its own price, not the list price")
	assert.EqualValues(t, 0, got.CacheWrite)
	assert.EqualValues(t, 1200, got.Reasoning)
	assert.EqualValues(t, 3350, got.Total)
}

func TestSheetMatching(t *testing.T) {
	s := sheet(t)
	u := domain.Usage{Input: 1_000_000}
	for _, tc := range []struct {
		provider, model string
		input           int64
		priced          bool
	}{
		{"anthropic", "claude-opus-5", 5_000_000, true},
		{"anthropic", "claude-opus-5-5", 4_000_000, true},          // the longest match wins
		{"anthropic", "anthropic.claude-opus-5", 5_000_000, true},  // a platform's spelling
		{"anthropic", "claude-opus-5-5@20260901", 4_000_000, true}, // a dated snapshot
		{"responses", "gpt-x", 2_000_000, true},                    // an entry without a provider matches any
		{"chat", "gpt-x", 2_000_000, true},
		{"chat", "qwen3.8:27b", 0, true},       // a local model costs nothing, and says so
		{"responses", "qwen3.8:27b", 0, false}, // the provider is part of the match
		{"responses", "claude-opus-5", 0, false},
		{"anthropic", "claude-haiku-4-5", 0, false}, // not on the sheet
	} {
		got, err := s.Price(ctx, ask(tc.provider, tc.model, u))
		require.NoError(t, err, tc.model)
		assert.Equal(t, tc.priced, got.Priced, "%s/%s", tc.provider, tc.model)
		if tc.priced {
			assert.Equal(t, tc.input, got.Input, "%s/%s", tc.provider, tc.model)
			assert.Equal(t, domain.CostFromSheet, got.Source)
		} else {
			assert.Equal(t, domain.Unpriced(), got, "%s/%s: unknown, never zero", tc.provider, tc.model)
		}
	}
}

// A price has a date it takes effect. A call is priced by what was in
// force when it was made, so history never restates.
func TestSheetValidity(t *testing.T) {
	s := sheet(t)
	u := domain.Usage{Input: 1_000_000}
	before, err := s.Price(ctx, price.Request{Provider: "responses", Model: "gpt-x", Usage: u, At: time.Date(2026, 9, 30, 23, 59, 0, 0, time.UTC)})
	require.NoError(t, err)
	assert.EqualValues(t, 2_000_000, before.Input)
	after, err := s.Price(ctx, price.Request{Provider: "responses", Model: "gpt-x", Usage: u, At: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)})
	require.NoError(t, err)
	assert.EqualValues(t, 1_000_000, after.Input)
}

// A sheet that leaves input or output out would silently price it at
// nothing. It is rejected when it is loaded. (A cache bucket left out is
// the input rate: TestSheetPricesAbsentCacheBucketsAtTheInputRate.)
func TestSheetRejectsWhatItCannotPrice(t *testing.T) {
	for name, doc := range map[string]string{
		"no version":        `models: [{match: m, per_million: {input: 1, output: 1, cache_read: 1, cache_write: 1}}]`,
		"no match":          `{version: v, models: [{per_million: {input: 1, output: 1, cache_read: 1, cache_write: 1}}]}`,
		"no input":          `{version: v, models: [{match: m, per_million: {output: 1, cache_read: 1, cache_write: 1}}]}`,
		"no output":         `{version: v, models: [{match: m, per_million: {input: 1, cache_read: 1, cache_write: 1}}]}`,
		"negative price":    `{version: v, models: [{match: m, per_million: {input: -1, output: 1, cache_read: 1, cache_write: 1}}]}`,
		"duplicate entries": `{version: v, models: [{match: m, per_million: {input: 1, output: 1, cache_read: 1, cache_write: 1}}, {match: m, per_million: {input: 2, output: 1, cache_read: 1, cache_write: 1}}]}`,
		"not yaml":          `{version: v, models: [`,
	} {
		_, err := price.ParseSheet([]byte(doc))
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err)
	}
	_, err := price.ParseSheet([]byte(`{version: v, models: [{match: m, per_million: {output: 1}}]}`))
	assert.Contains(t, domain.As(err).Details, domain.FieldDetail("models[0].per_million.input", "required", "input must be priced, as 0 when it is free"))
	empty, err := price.ParseSheet([]byte(`{version: v}`))
	require.NoError(t, err, "a sheet with no models prices nothing, which is allowed")
	got, err := empty.Price(ctx, ask("chat", "m", domain.Usage{Input: 1}))
	require.NoError(t, err)
	assert.False(t, got.Priced)
}

// Tools are priced per call, by the longest match on the tool's name; a
// tool no entry matches is unpriced. Every entry must carry its price.
func TestSheetPricesTools(t *testing.T) {
	s, err := price.ParseSheet([]byte(`
version: v1
models: []
tools:
  - {match: "dns.", per_call: 0.001}
  - {match: "dns.lookup", per_call: 0.002}
  - {match: "free.", per_call: 0}
`))
	require.NoError(t, err)
	c, err := s.PriceTool(context.Background(), price.ToolRequest{Tool: "dns.lookup"})
	require.NoError(t, err)
	assert.Equal(t, domain.Cost{Priced: true, Total: 2000, Source: domain.CostFromSheet, SheetVersion: "v1"}, c, "the longest match wins")
	c, _ = s.PriceTool(context.Background(), price.ToolRequest{Tool: "dns.whois"})
	assert.EqualValues(t, 1000, c.Total)
	c, _ = s.PriceTool(context.Background(), price.ToolRequest{Tool: "free.echo"})
	assert.True(t, c.Priced, "free is a statement")
	assert.EqualValues(t, 0, c.Total)
	c, _ = s.PriceTool(context.Background(), price.ToolRequest{Tool: "billing.charge"})
	assert.Equal(t, domain.Unpriced(), c)

	for name, doc := range map[string]string{
		"no per_call":       "version: v1\ntools:\n  - {match: x}\n",
		"no match":          "version: v1\ntools:\n  - {per_call: 1}\n",
		"negative per_call": "version: v1\ntools:\n  - {match: x, per_call: -1}\n",
	} {
		_, err = price.ParseSheet([]byte(doc))
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err)
	}

	var _ price.ToolPricer = (*price.Live)(nil)
	var _ price.ToolPricer = (*price.Sheet)(nil)
	chain := price.ToolChain(nil, price.Func(func(context.Context, price.Request) (domain.Cost, error) { return domain.Unpriced(), nil }), s)
	c, _ = chain.PriceTool(context.Background(), price.ToolRequest{Tool: "dns.whois"})
	assert.EqualValues(t, 1000, c.Total, "a chain skips what cannot price tools and asks the next")
}

func TestNullPricer(t *testing.T) {
	got, err := price.Null{}.Price(ctx, ask("anthropic", "claude-opus-5", domain.Usage{Input: 1000}))
	require.NoError(t, err)
	assert.Equal(t, domain.Unpriced(), got)
}

// The first pricer that can price the call does; a pricer that fails is
// passed over; when none can, the cost is unpriced.
func TestChain(t *testing.T) {
	broken := price.Func(func(context.Context, price.Request) (domain.Cost, error) {
		return domain.Cost{}, errors.New("source down")
	})
	override := price.Func(func(_ context.Context, r price.Request) (domain.Cost, error) {
		if r.Model != "claude-opus-5" {
			return domain.Unpriced(), nil
		}
		return domain.Cost{Priced: true, Total: 1, Source: domain.CostFromSheet, SheetVersion: "live"}, nil
	})
	chain := price.Chain(broken, override, sheet(t))

	got, err := chain.Price(ctx, ask("anthropic", "claude-opus-5", domain.Usage{Input: 1000}))
	require.NoError(t, err)
	assert.Equal(t, "live", got.SheetVersion, "the earlier pricer wins")

	got, err = chain.Price(ctx, ask("responses", "gpt-x", domain.Usage{Input: 1000}))
	require.NoError(t, err)
	assert.Equal(t, "2026-09-29", got.SheetVersion, "the next one prices what the earlier could not")

	got, err = chain.Price(ctx, ask("chat", "unknown", domain.Usage{Input: 1000}))
	require.NoError(t, err)
	assert.Equal(t, domain.Unpriced(), got)

	got, err = price.Chain().Price(ctx, ask("chat", "m", domain.Usage{}))
	require.NoError(t, err)
	assert.Equal(t, domain.Unpriced(), got, "an empty chain is the null pricer")
}

// The sheet shipped in the binary is the floor behind any other pricer. It
// prices the models it has a published price for, all five buckets.
func TestBuiltInSheet(t *testing.T) {
	s := price.BuiltIn()
	assert.NotEmpty(t, s.Version())
	got, err := s.Price(ctx, ask("anthropic", "claude-opus-5", domain.Usage{Input: 1_000_000, Output: 1_000_000, CacheRead: 1_000_000, CacheWrite: 1_000_000}))
	require.NoError(t, err)
	require.True(t, got.Priced)
	assert.EqualValues(t, 5_000_000, got.Input)
	assert.EqualValues(t, 25_000_000, got.Output)
	assert.Less(t, got.CacheRead, got.Input, "a cache read is discounted")
	assert.Greater(t, got.CacheWrite, got.Input, "a cache write carries a premium")
	for _, m := range []string{"claude-fable-5-1", "claude-opus-5-5", "claude-opus-4-8", "claude-sonnet-5", "claude-sonnet-5-5", "claude-sonnet-4-6", "claude-haiku-4-5"} {
		c, err := s.Price(ctx, ask("anthropic", m, domain.Usage{Input: 1000, Output: 1000}))
		require.NoError(t, err)
		assert.True(t, c.Priced, m)
		assert.Positive(t, c.Total, m)
	}

	// Sonnet 5.5 has its own entry: its cache read is 0.10 per million, half
	// claude-sonnet-5's, and the longest match picks it over claude-sonnet-5.
	for m, want := range map[string]int64{"claude-sonnet-5-5": 100_000, "claude-sonnet-5": 200_000} {
		c, err := s.Price(ctx, ask("anthropic", m, domain.Usage{CacheRead: 1_000_000}))
		require.NoError(t, err)
		assert.EqualValues(t, want, c.CacheRead, m)
	}
	c, err := s.Price(ctx, ask("anthropic", "claude-sonnet-5-5", domain.Usage{Input: 1_000_000, Output: 1_000_000, CacheWrite: 1_000_000}))
	require.NoError(t, err)
	assert.EqualValues(t, 2_000_000, c.Input)
	assert.EqualValues(t, 10_000_000, c.Output)
	assert.EqualValues(t, 2_500_000, c.CacheWrite)
}

// Workers AI models are served through the OpenAI-compatible chat API, so
// Request.Provider is "chat" (the API kind), not a vendor name: every
// Workers AI entry is matched by its "@cf/..." model name under provider
// chat. Every one of them must parse and price.
func TestBuiltInSheetWorkersAI(t *testing.T) {
	s := price.BuiltIn()
	for _, m := range []string{
		"@cf/meta/llama-3.3-70b-instruct-fp8-fast",
		"@cf/openai/gpt-oss-120b",
		"@cf/openai/gpt-oss-20b",
		"@cf/qwen/qwen3.8-27b",
		"@cf/meta/llama-4-scout-17b-16e-instruct",
		"@cf/meta/llama-3.1-8b-instruct-fp8-fast",
	} {
		c, err := s.Price(ctx, ask("chat", m, domain.Usage{Input: 1000, Output: 1000}))
		require.NoError(t, err, m)
		assert.True(t, c.Priced, m)
		assert.Positive(t, c.Total, m)
	}

	// Qwen3.8-27B at its published rates: 1000 * 0.45/1e6 = 450 micros
	// input, 100 * 3.20/1e6 = 320 output.
	q, err := s.Price(ctx, ask("chat", "@cf/qwen/qwen3.8-27b", domain.Usage{Input: 1000, Output: 100}))
	require.NoError(t, err)
	assert.Equal(t, int64(770), q.Total)

	// Workers AI retired qwen3-30b (2026-11-20): the sheet prices it no more.
	gone, err := s.Price(ctx, ask("chat", "@cf/qwen/qwen3-30b-a3b-fp8", domain.Usage{Input: 1000, Output: 100}))
	require.NoError(t, err)
	assert.False(t, gone.Priced, "a retired model is unpriced")

	// A usage of 1000 input / 100 output tokens prices correctly:
	// 1000 * 0.293/1e6 = 293 micros input, 100 * 2.253/1e6 rounds to 225.
	got, err := s.Price(ctx, ask("chat", "@cf/meta/llama-3.3-70b-instruct-fp8-fast", domain.Usage{Input: 1000, Output: 100}))
	require.NoError(t, err)
	require.True(t, got.Priced)
	assert.EqualValues(t, 293, got.Input)
	assert.EqualValues(t, 225, got.Output)
	assert.EqualValues(t, 518, got.Total)

	// The same model name under a different provider (not served over the
	// chat API) does not match: there is no "workers-ai" provider key.
	unpriced, err := s.Price(ctx, ask("responses", "@cf/meta/llama-3.3-70b-instruct-fp8-fast", domain.Usage{Input: 1000}))
	require.NoError(t, err)
	assert.False(t, unpriced.Priced)
}

// A live source (a config system, a Redis key) is read in the background
// and served from memory: no call waits on the source.
type fakeSource struct {
	docs  []string
	err   error
	loads int
}

func (f *fakeSource) Load(context.Context) (*price.Sheet, error) {
	f.loads++
	if f.err != nil {
		return nil, f.err
	}
	doc := f.docs[min(f.loads-1, len(f.docs)-1)]
	return price.ParseSheet([]byte(doc))
}

const (
	liveV1 = `{version: live-1, models: [{match: m, per_million: {input: 1, output: 1, cache_read: 1, cache_write: 1}}]}`
	liveV2 = `{version: live-2, models: [{match: m, per_million: {input: 3, output: 3, cache_read: 3, cache_write: 3}}]}`
)

func TestLiveSourceIsCachedAndRefreshed(t *testing.T) {
	clock := memory.NewClock(t0)
	src := &fakeSource{docs: []string{liveV1, liveV2}}
	live := price.NewLive(src, clock, time.Minute)
	req := price.Request{Provider: "chat", Model: "m", Usage: domain.Usage{Input: 1_000_000}}

	require.NoError(t, live.Refresh(ctx), "the first load is explicit, at startup")
	got, err := live.Price(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "live-1", got.SheetVersion)
	for range 5 {
		_, _ = live.Price(ctx, req)
	}
	assert.Equal(t, 1, src.loads, "pricing reads memory")

	clock.Advance(time.Minute)
	got, err = live.Price(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "live-1", got.SheetVersion, "a stale sheet still prices: the call never waits on the source")
	live.Wait()
	assert.Equal(t, 2, src.loads, "and a refresh was started behind it")
	got, err = live.Price(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "live-2", got.SheetVersion)
	assert.EqualValues(t, 3_000_000, got.Input)
}

// A node that started before any sheet was put prices nothing until the
// interval passes; then the first call loads the sheet itself rather than
// staying unpriced for another interval.
func TestLiveLoadsOnFirstUseWhenNothingWasEverLoaded(t *testing.T) {
	clock := memory.NewClock(time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC))
	var raw []byte
	src := price.SourceFunc(func(context.Context) (*price.Sheet, error) {
		if raw == nil {
			return nil, domain.NotFound("price_sheet", "live")
		}
		return price.ParseSheet(raw)
	})
	live := price.NewLive(src, clock, 30*time.Second)
	require.Error(t, live.Refresh(ctx), "nothing there yet")
	got, _ := live.Price(ctx, ask("chat", "m", domain.Usage{Input: 1000}))
	assert.False(t, got.Priced)
	raw = []byte("version: v2\nmodels: [{match: m, per_million: {input: 1, output: 1, cache_read: 1, cache_write: 1}}]\n")
	got, _ = live.Price(ctx, ask("chat", "m", domain.Usage{Input: 1000}))
	assert.False(t, got.Priced, "within the interval the empty result stands")
	clock.Advance(31 * time.Second)
	got, _ = live.Price(ctx, ask("chat", "m", domain.Usage{Input: 1000}))
	assert.True(t, got.Priced, "the first call after the interval loads the sheet itself")
	assert.EqualValues(t, 1000, got.Total)
}

func TestLiveSourceFailureKeepsTheLastSheet(t *testing.T) {
	clock := memory.NewClock(t0)
	src := &fakeSource{docs: []string{liveV1}}
	live := price.NewLive(src, clock, time.Minute)
	req := price.Request{Provider: "chat", Model: "m", Usage: domain.Usage{Input: 1_000_000}}
	require.NoError(t, live.Refresh(ctx))

	src.err = errors.New("source down")
	clock.Advance(2 * time.Minute)
	got, err := live.Price(ctx, req)
	require.NoError(t, err)
	live.Wait()
	assert.Equal(t, "live-1", got.SheetVersion)
	assert.Error(t, live.LastError(), "the failure is visible")
	got, err = live.Price(ctx, req)
	require.NoError(t, err)
	assert.True(t, got.Priced, "the last good sheet stands")

	never := price.NewLive(&fakeSource{err: errors.New("down")}, clock, time.Minute)
	assert.Error(t, never.Refresh(ctx))
	got, err = never.Price(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, domain.Unpriced(), got, "a source that never loaded prices nothing; the chain moves on")
}

// A sheet entry that leaves a cache bucket out bills it at the input rate
// (field report 2026-10-28, decision 5), and the effective sheet the node
// serves writes the rate it assumed into the entry, so a reader never sees
// a blank; the sheet as the operator wrote it is otherwise untouched.
func TestSheetPricesAbsentCacheBucketsAtTheInputRate(t *testing.T) {
	raw := []byte(`version: v1
models:
  # a local model
  - match: qwen
    per_million: {input: 2, output: 8}
  - match: gpt-x
    per_million:
      input: 1
      output: 4
      cache_read: 0.25
`)
	s, err := price.ParseSheet(raw)
	require.NoError(t, err)
	got, err := s.Price(ctx, ask("chat", "qwen", domain.Usage{Input: 1000, Output: 100, CacheRead: 500, CacheWrite: 250}))
	require.NoError(t, err)
	assert.EqualValues(t, 1000, got.CacheRead, "at the input rate")
	assert.EqualValues(t, 500, got.CacheWrite, "at the input rate")
	got, err = s.Price(ctx, ask("chat", "gpt-x", domain.Usage{CacheRead: 1000, CacheWrite: 1000}))
	require.NoError(t, err)
	assert.EqualValues(t, 250, got.CacheRead, "the rate written")
	assert.EqualValues(t, 1000, got.CacheWrite, "the input rate")
	pm, ok := s.PerMillion(price.Request{Model: "qwen"})
	require.True(t, ok)
	assert.Equal(t, 2.0, *pm.CacheRead)
	assert.Equal(t, 2.0, *pm.CacheWrite)

	eff, version, err := price.EffectiveSheet(raw)
	require.NoError(t, err)
	assert.Equal(t, "v1", version)
	assert.Contains(t, string(eff), "# a local model", "the operator's sheet, comments and all")
	again, err := price.ParseSheet(eff)
	require.NoError(t, err)
	var doc struct {
		Models []struct {
			PerMillion map[string]*float64 `yaml:"per_million"`
		} `yaml:"models"`
	}
	require.NoError(t, yaml.Unmarshal(eff, &doc))
	require.Len(t, doc.Models, 2)
	assert.Equal(t, map[string]*float64{"input": f(2), "output": f(8), "cache_read": f(2), "cache_write": f(2)}, doc.Models[0].PerMillion, "the assumed rate written as a value")
	assert.Equal(t, map[string]*float64{"input": f(1), "output": f(4), "cache_read": f(0.25), "cache_write": f(1)}, doc.Models[1].PerMillion)
	assert.Contains(t, string(eff), "assumed: the input rate")
	assert.Equal(t, again.Version(), s.Version())

	// SheetOf (the prices typed on a provider's models) bills the same way
	typed := price.SheetOf("providers", []price.Entry{{Model: "qwen", Price: domain.ModelPrice{Input: f(2), Output: f(8)}}})
	got, err = typed.Price(ctx, ask("chat", "qwen", domain.Usage{CacheRead: 1000}))
	require.NoError(t, err)
	assert.EqualValues(t, 2000, got.CacheRead)

	// the built-in sheet is served as it ships
	b, version, err := price.EffectiveSheet(price.BuiltInYAML())
	require.NoError(t, err)
	assert.Equal(t, price.BuiltIn().Version(), version)
	assert.NotEmpty(t, b)
}

func f(v float64) *float64 { return &v }

// A model's entry prices the provider's own tools per 1,000 uses (per_thousand):
// one search at $10 per 1,000 is 10,000 micro-dollars on top of the tokens; a
// tool at 0 is priced, at 0; a tool the entry lists nowhere leaves the call
// unpriced, never free.
func TestSheetPricesServerTools(t *testing.T) {
	s, err := price.ParseSheet([]byte(`
version: v1
models:
  - {provider: anthropic, match: claude-x, per_thousand: {web_search: 10.00, web_fetch: 0}, per_million: {input: 1.00, output: 1.00}}
  - {provider: anthropic, match: claude-y, per_million: {input: 1.00, output: 1.00}}
`))
	require.NoError(t, err)
	tokens := domain.Usage{Input: 1000, Output: 1000}
	base, err := s.Price(ctx, ask("anthropic", "claude-x", tokens))
	require.NoError(t, err)

	search := tokens
	search.ServerTools = map[string]int64{"web_search": 1}
	got, err := s.Price(ctx, ask("anthropic", "claude-x", search))
	require.NoError(t, err)
	require.True(t, got.Priced)
	assert.EqualValues(t, 10_000, got.Tools)
	assert.Equal(t, base.Total+10_000, got.Total)

	fetch := tokens
	fetch.ServerTools = map[string]int64{"web_fetch": 4}
	got, err = s.Price(ctx, ask("anthropic", "claude-x", fetch))
	require.NoError(t, err)
	require.True(t, got.Priced, "a fetch is priced, at 0")
	assert.Zero(t, got.Tools)
	assert.Equal(t, base.Total, got.Total)

	other := tokens
	other.ServerTools = map[string]int64{"code_execution": 1}
	got, err = s.Price(ctx, ask("anthropic", "claude-x", other))
	require.NoError(t, err)
	assert.False(t, got.Priced, "a tool with no price leaves the call unpriced")

	got, err = s.Price(ctx, ask("anthropic", "claude-y", search))
	require.NoError(t, err)
	assert.False(t, got.Priced, "an entry that lists no tool prices none")

	pm, ok := s.PerMillion(ask("anthropic", "claude-x", tokens))
	require.True(t, ok)
	assert.Equal(t, map[string]float64{"web_search": 10, "web_fetch": 0}, pm.Tools)

	_, err = price.ParseSheet([]byte("version: v1\nmodels:\n  - {match: m, per_thousand: {web_search: -1}, per_million: {input: 1, output: 1}}\n"))
	assert.Error(t, err, "a negative tool price is refused")
}

// The built-in sheet states both Anthropic tools for every Anthropic model it
// lists: web search at $10 per 1,000, and web fetch at nothing beyond the tokens
// of the pages it fetches.
func TestBuiltInSheetPricesAnthropicServerTools(t *testing.T) {
	s := price.BuiltIn()
	for _, m := range []string{"claude-fable-5-1", "claude-opus-5-5", "claude-opus-4-8", "claude-sonnet-5", "claude-sonnet-5-5", "claude-sonnet-4-6", "claude-haiku-4-5"} {
		c, err := s.Price(ctx, ask("anthropic", m, domain.Usage{ServerTools: map[string]int64{"web_search": 1, "web_fetch": 3}}))
		require.NoError(t, err)
		require.True(t, c.Priced, m)
		assert.EqualValues(t, 10_000, c.Tools, m)
		assert.EqualValues(t, 10_000, c.Total, m)
	}
}
