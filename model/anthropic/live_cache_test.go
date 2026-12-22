//go:build live

package anthropic_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/anthropic"
)

// The caching default against the real API: two calls sharing a prefix
// past the model's minimum, the first writing the cache and the second
// reading it. Real spend (a few cents), so it runs only under the live tag
// and fails, never skips, without its endpoint.
//
//	ARBOR_LIVE_ANTHROPIC_BASE_URL=https://gateway.ai.cloudflare.com/v1/<account>/<gateway>/anthropic \
//	ARBOR_LIVE_ANTHROPIC_HEADER='cf-aig-authorization=Bearer …' \
//	ARBOR_LIVE_ANTHROPIC_MODEL=claude-sonnet-5-5 \
//	go test -tags live -run '^TestLiveThePromptCacheIsWrittenThenRead$' -count=1 -v ./model/anthropic/
func TestLiveThePromptCacheIsWrittenThenRead(t *testing.T) {
	base, header, id := os.Getenv("ARBOR_LIVE_ANTHROPIC_BASE_URL"), os.Getenv("ARBOR_LIVE_ANTHROPIC_HEADER"), os.Getenv("ARBOR_LIVE_ANTHROPIC_MODEL")
	require.NotEmpty(t, base, "ARBOR_LIVE_ANTHROPIC_BASE_URL")
	require.NotEmpty(t, id, "ARBOR_LIVE_ANTHROPIC_MODEL")
	ep := model.Endpoint{BaseURL: base, APIKey: os.Getenv("ARBOR_LIVE_ANTHROPIC_KEY")}
	if k, v, ok := strings.Cut(header, "="); ok {
		ep.Headers = map[string]string{k: v}
	}
	p, err := anthropic.New(ep)
	require.NoError(t, err)

	// a stable prefix of about 3,000 tokens, well past any model's minimum,
	// unique to this run so no earlier run's cache answers
	var sys strings.Builder
	fmt.Fprintf(&sys, "Run %d. You are the front desk of a market. Answer in one short sentence.\n", time.Now().UnixNano())
	for i := range 150 {
		fmt.Fprintf(&sys, "Stall %d sells seasonal produce, opens at nine, closes at five, and takes cards and cash.\n", i)
	}
	first := []domain.Item{domain.UserText("When does stall 7 open?")}
	req := model.Request{Model: id, Instructions: sys.String(), Items: first, MaxTokens: 64}
	run := func(req model.Request) (*model.Response, time.Duration) {
		t0 := time.Now()
		_, resp, err := model.Collect(p.Generate(context.Background(), req))
		require.NoError(t, err)
		liveCost(t, id, resp)
		return resp, time.Since(t0)
	}
	r1, d1 := run(req)
	req.Items = append(append(first, r1.Output...), domain.UserText("And stall 9?"))
	r2, d2 := run(req)
	fmt.Printf("LIVE cache | call | input | cache_write | cache_read | output | latency |\n")
	fmt.Printf("LIVE cache | 1 | %d | %d | %d | %d | %s |\n", r1.Usage.Input, r1.Usage.CacheWrite, r1.Usage.CacheRead, r1.Usage.Output, d1.Round(time.Millisecond))
	fmt.Printf("LIVE cache | 2 | %d | %d | %d | %d | %s |\n", r2.Usage.Input, r2.Usage.CacheWrite, r2.Usage.CacheRead, r2.Usage.Output, d2.Round(time.Millisecond))
	require.Positive(t, r1.Usage.CacheWrite, "the first call writes the prefix")
	require.Positive(t, r2.Usage.CacheRead, "the second reads it")
}
