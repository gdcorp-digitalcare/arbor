//go:build live

package anthropic_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/anthropic"
	"github.com/loaapp/arbor/model/price"
)

// The provider's own web search against the real API: one call that needs a
// search keeps the server blocks and counts the use, the built-in price sheet
// prices the search on top of the tokens, and a second call sends the first's
// output back (the blocks round-trip) and is answered. Real spend (a search
// is $0.01), so it runs only under the live tag and fails, never skips,
// without its endpoint.
//
//	ARBOR_LIVE_ANTHROPIC_BASE_URL=https://gateway.ai.cloudflare.com/v1/<account>/<gateway>/anthropic \
//	ARBOR_LIVE_ANTHROPIC_HEADER='cf-aig-authorization=Bearer …' \
//	ARBOR_LIVE_ANTHROPIC_MODEL=claude-sonnet-5-5 \
//	go test -tags live -run '^TestLiveAServerToolSearchesAndRoundTrips$' -count=1 -v ./model/anthropic/
func TestLiveAServerToolSearchesAndRoundTrips(t *testing.T) {
	base, header, id := os.Getenv("ARBOR_LIVE_ANTHROPIC_BASE_URL"), os.Getenv("ARBOR_LIVE_ANTHROPIC_HEADER"), os.Getenv("ARBOR_LIVE_ANTHROPIC_MODEL")
	require.NotEmpty(t, base, "ARBOR_LIVE_ANTHROPIC_BASE_URL")
	require.NotEmpty(t, id, "ARBOR_LIVE_ANTHROPIC_MODEL")
	ep := model.Endpoint{BaseURL: base, APIKey: os.Getenv("ARBOR_LIVE_ANTHROPIC_KEY")}
	if k, v, ok := strings.Cut(header, "="); ok {
		ep.Headers = map[string]string{k: v}
	}
	p, err := anthropic.New(ep)
	require.NoError(t, err)

	first := []domain.Item{domain.UserText("What is today's top headline on bbc.com? One sentence.")}
	req := model.Request{Model: id, Items: first, MaxTokens: 1024,
		ServerTools: []json.RawMessage{json.RawMessage(`{"type":"web_search","max_uses":1}`)}}
	run := func(req model.Request) (*model.Response, time.Duration) {
		t0 := time.Now()
		_, resp, err := model.Collect(p.Generate(context.Background(), req))
		require.NoError(t, err)
		return resp, time.Since(t0)
	}
	sheet := price.BuiltIn()
	cost := func(u domain.Usage) (domain.Cost, domain.Cost) {
		withTools, err := sheet.Price(context.Background(), price.Request{Provider: "anthropic", Model: id, Usage: u})
		require.NoError(t, err)
		tokens := u
		tokens.ServerTools = nil
		tokensOnly, err := sheet.Price(context.Background(), price.Request{Provider: "anthropic", Model: id, Usage: tokens})
		require.NoError(t, err)
		return withTools, tokensOnly
	}

	r1, d1 := run(req)
	req.Items = append(append(append([]domain.Item{}, first...), r1.Output...), domain.UserText("Thanks. In one word, which site was that?"))
	r2, d2 := run(req)

	c1, tok1 := cost(r1.Usage)
	c2, _ := cost(r2.Usage)
	fmt.Printf("LIVE server tools | call | input | output | searches | cost_micros | tokens_only_micros | latency |\n")
	fmt.Printf("LIVE server tools | 1 | %d | %d | %d | %d | %d | %s |\n", r1.Usage.Input, r1.Usage.Output, r1.Usage.ServerTools["web_search"], c1.Total, tok1.Total, d1.Round(time.Millisecond))
	fmt.Printf("LIVE server tools | 2 | %d | %d | %d | %d | %d | %s |\n", r2.Usage.Input, r2.Usage.Output, r2.Usage.ServerTools["web_search"], c2.Total, c2.Total-c2.Tools, d2.Round(time.Millisecond))

	var kinds []string
	for _, it := range r1.Output {
		kinds = append(kinds, string(it.Kind()))
	}
	assert.Contains(t, kinds, "server_tool_use", "the search's use is kept")
	assert.Contains(t, kinds, "web_search_tool_result", "and its result")
	require.GreaterOrEqual(t, r1.Usage.ServerTools["web_search"], int64(1), "the API counted the search")
	require.True(t, c1.Priced, "the built-in sheet prices %s", id)
	assert.Greater(t, c1.Total, tok1.Total, "the search costs on top of the tokens")
	assert.NotEmpty(t, strings.TrimSpace(r2.Text()), "the second call, with the first's blocks sent back, is answered")
}
