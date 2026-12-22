//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/schedules"
	"github.com/loaapp/arbor/module/schedules/store/postgres"
)

// The consistency checker's reads of the sessions the schedules name seek
// the indexes on the session columns, once the tables have statistics
// (autovacuum analyzes a grown table at once; before that the planner's
// defaults read a table this small whole, which is logged and not held to
// the plan).
func TestTheSessionReadsSeekTheirIndexes(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	tick := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 3000; i++ {
		name := fmt.Sprintf("sched%d", i)
		_, err := s.Arm(ctx, "app", name, "every 5m", tick, tick)
		require.NoError(t, err)
		require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "app", Name: name, Tick: tick, At: tick, Outcome: domain.ScheduleFired, Session: fmt.Sprintf("s%05d", i)}, tick.Add(time.Hour), time.Time{}, 0))
	}
	cases := []struct{ name, query, index string }{
		{"firings", postgres.FiringSessionsQuery, "schedules_firing_session"},
		{"runs", postgres.RunSessionsQuery, "schedules_run_session"},
		{"count", postgres.SessionRowsQuery, "schedules_firing_session"},
	}
	check := func(way string, hold bool) {
		for _, c := range cases {
			q := strings.NewReplacer("$1", "'s00005'", "$2", "100").Replace(c.query)
			rows, err := pool.Query(ctx, `EXPLAIN (COSTS OFF) `+q)
			require.NoError(t, err)
			var plan []string
			for rows.Next() {
				var line string
				require.NoError(t, rows.Scan(&line))
				plan = append(plan, line)
			}
			rows.Close()
			p := strings.Join(plan, "\n")
			t.Logf("%s, %s:\n%s", way, c.name, p)
			if hold {
				assert.Contains(t, p, c.index, way+", "+c.name)
				assert.NotContains(t, p, "Seq Scan on schedules_firing", way+", "+c.name)
				assert.NotContains(t, p, "Sort", way+", "+c.name)
			}
		}
	}
	check("grown, no statistics", false)
	_, err = pool.Exec(ctx, `ANALYZE schedules_firing`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `ANALYZE schedules_run`)
	require.NoError(t, err)
	check("analyzed", true)
}
