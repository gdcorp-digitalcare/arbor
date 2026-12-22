//go:build live

package anthropic_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/anthropic"
	"github.com/loaapp/arbor/model/price"
)

// liveProvider is the provider the live tests call, from the environment
// `make live` sets (scripts/live.sh): the gateway's base URL and header, and
// the model. Without them the test fails, never skips.
func liveProvider(t *testing.T) (*anthropic.Provider, string) {
	t.Helper()
	base, header, id := os.Getenv("ARBOR_LIVE_ANTHROPIC_BASE_URL"), os.Getenv("ARBOR_LIVE_ANTHROPIC_HEADER"), os.Getenv("ARBOR_LIVE_ANTHROPIC_MODEL")
	require.NotEmpty(t, base, "ARBOR_LIVE_ANTHROPIC_BASE_URL")
	require.NotEmpty(t, id, "ARBOR_LIVE_ANTHROPIC_MODEL")
	ep := model.Endpoint{BaseURL: base, APIKey: os.Getenv("ARBOR_LIVE_ANTHROPIC_KEY")}
	if k, v, ok := strings.Cut(header, "="); ok {
		ep.Headers = map[string]string{k: v}
	}
	p, err := anthropic.New(ep)
	require.NoError(t, err)
	return p, id
}

// liveCost prints what a response cost by the built-in price sheet, a line
// `make live` sums into the run's spend.
func liveCost(t *testing.T, id string, resp *model.Response) {
	t.Helper()
	if resp == nil {
		return
	}
	c, err := price.BuiltIn().Price(context.Background(), price.Request{Provider: "anthropic", Model: id, Usage: resp.Usage})
	if err != nil {
		fmt.Printf("LIVE cost %s %s unpriced: %v\n", t.Name(), id, err)
		return
	}
	fmt.Printf("LIVE cost %s %s %d micros\n", t.Name(), id, c.Total)
}
