//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/outbound/store/postgres"
	"github.com/loaapp/arbor/module/outbound/storetest"
)

// The consistency checker's sweep reads the sessions that hold a cursor by
// the primary key, in order: an index scan, no sort of the table, once the
// table has statistics (autovacuum analyzes a table grown past a few rows
// at once; before that the planner's defaults are a table this small's
// sequential read, which is logged and not held to the plan).
func TestTheSessionSweepSeeksThePrimaryKey(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	check := func(way string, hold bool) {
		rows, err := pool.Query(ctx, `EXPLAIN (COSTS OFF) `+strings.NewReplacer("$1", "'s00005'", "$2", "100").Replace(postgres.SessionsAfterQuery))
		require.NoError(t, err)
		defer rows.Close()
		var plan []string
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			plan = append(plan, line)
		}
		p := strings.Join(plan, "\n")
		t.Logf("%s:\n%s", way, p)
		if !hold {
			return
		}
		assert.Contains(t, p, "Index Only Scan using outbound_cursor_pkey", way)
		assert.NotContains(t, p, "Seq Scan", way)
		assert.NotContains(t, p, "Sort", way)
	}
	for i := 0; i < 3000; i++ {
		require.NoError(t, s.Open(ctx, storetest.Cursor(fmt.Sprintf("s%05d", i), "sms")))
	}
	check("grown, no statistics", false)
	_, err = pool.Exec(ctx, `ANALYZE outbound_cursor`)
	require.NoError(t, err)
	check("analyzed", true)
}
