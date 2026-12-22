//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/store/postgres"
)

// tableRowsRead is the rows the server read of table so far (by a
// sequential scan or fetched through an index), the counters flushed.
func tableRowsRead(ctx context.Context, t *testing.T, p *pgxpool.Pool, table string) int64 {
	t.Helper()
	_, _ = p.Exec(ctx, `SELECT pg_stat_force_next_flush()`)
	var n int64
	require.NoError(t, p.QueryRow(ctx, `SELECT coalesce(seq_tup_read, 0) + coalesce(idx_tup_fetch, 0) FROM pg_stat_user_tables WHERE relname = $1`, table).Scan(&n))
	return n
}

// Listing an app's prompts reads each version once, on the plan a
// connection keeps from when the tables were a few rows (docs/tasks.md K-23:
// the newest version found by a subquery that scanned the table once for
// every version, 10,000 x 10,000 rows, 4.6 s against 20 ms fresh).
func TestListingPromptsReadsEachVersionOnceOnAKeptYoungPlan(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `ALTER TABLE catalog_prompt SET (autovacuum_enabled = false); ALTER TABLE catalog_prompt_tag SET (autovacuum_enabled = false)`)
	require.NoError(t, err)
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	put := func(id string, v int) {
		_, _, err := s.PutPrompt(ctx, catalog.Prompt{App: "app", ID: id, Text: fmt.Sprintf("%s %d", id, v), By: "op", CreatedAt: at})
		require.NoError(t, err)
	}
	put("greeting", 0)
	put("farewell", 0)
	require.NoError(t, s.TagPrompt(ctx, catalog.PromptTag{App: "app", ID: "greeting", Tag: "stable", Version: 1}))
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	cfg := pool.Config()
	cfg.MaxConns = 1
	one, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(one.Close)
	held, err := postgres.New(ctx, one)
	require.NoError(t, err)
	for range 7 { // past the five custom plans: the generic plan the connection keeps
		_, err := held.ListPrompts(ctx, "app")
		require.NoError(t, err)
	}
	const versions = 2000
	for v := 1; v < versions; v++ {
		put("greeting", v)
	}
	before := tableRowsRead(ctx, t, one, "catalog_prompt")
	got, err := held.ListPrompts(ctx, "app")
	require.NoError(t, err)
	read := tableRowsRead(ctx, t, one, "catalog_prompt") - before
	t.Logf("catalog_prompt rows read by one listing of %d versions: %d", versions+1, read) // greeting's and farewell's
	require.Len(t, got, 2)
	assert.Equal(t, versions, got[1].Latest, "greeting's newest version") // ordered by id: farewell, greeting
	assert.Equal(t, 1, got[1].Tags["stable"])
	assert.Less(t, read, int64(3*versions), "each version read about once, not once for every version")
}
