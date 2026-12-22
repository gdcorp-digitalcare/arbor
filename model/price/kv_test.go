package price_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/store/memory"
)

const kvSheet = `
version: live-1
models:
  - {provider: chat, match: fake-1, per_million: {input: 1.0, output: 2.0, cache_read: 0.1, cache_write: 1.25}}
`

// A sheet put once is what every node's Live pricer serves after its next
// refresh: a price change is a put, never a deploy.
func TestStoredSourceFeedsTheLivePricer(t *testing.T) {
	ctx := context.Background()
	clock := memory.NewClock(time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC))
	var stored []byte // the operator's stored sheet (the catalog's)
	src := price.StoredSource{Read: func(context.Context) ([]byte, bool, error) { return stored, stored != nil, nil }}
	_, err := src.Load(ctx)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "not_found.price_sheet"))

	live := price.NewLive(src, clock, time.Minute)
	_ = live.Refresh(ctx)
	req := price.Request{Provider: "chat", Model: "fake-1", Usage: domain.Usage{Input: 1_000_000}}
	c, err := live.Price(ctx, req)
	require.NoError(t, err)
	assert.False(t, c.Priced, "no sheet yet: unpriced, not an error")

	sheet, err := price.ParseSheet([]byte(kvSheet))
	require.NoError(t, err)
	assert.Equal(t, "live-1", sheet.Version())
	stored = []byte(kvSheet)

	clock.Advance(2 * time.Minute) // stale: the next price reloads behind the call
	_, _ = live.Price(ctx, req)
	live.Wait()
	c, err = live.Price(ctx, req)
	require.NoError(t, err)
	assert.True(t, c.Priced)
	assert.EqualValues(t, 1_000_000, c.Total, "$1 per million input tokens")
	assert.Equal(t, "live-1", c.SheetVersion)
}
