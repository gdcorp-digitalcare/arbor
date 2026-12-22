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

	"github.com/loaapp/arbor/module/connections"
	"github.com/loaapp/arbor/module/connections/store/postgres"
)

// The consistency checker's reads of the sessions the flows and the held
// calls name seek an index that leads with the session, once the tables
// have statistics (autovacuum analyzes a grown table at once; before that
// the planner's defaults read a table this small whole, which is logged and
// not held to the plan).
// The plans are of the statements with literals in place of the parameters:
// the custom plan, which is the plan a prepared statement runs until a
// generic one costs no more.
func TestTheSessionReadsSeekTheirIndexes(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	h := connections.ParticipantHolder("support", "okta|alice")
	for i := 0; i < 3000; i++ {
		id := fmt.Sprintf("s%05d", i)
		require.NoError(t, s.PutState(ctx, connections.State{ID: "st" + id, Holder: h, Name: "jira", Session: id, CreatedAt: at, ExpiresAt: at.Add(time.Hour)}))
		require.NoError(t, s.PutWait(ctx, connections.Wait{Holder: h, Name: "jira", Session: id, Agent: "a", CallID: "c", CreatedAt: at, ExpiresAt: at.Add(time.Hour)}))
	}
	cases := []struct{ name, query, index, table string }{
		{"flows", postgres.StateSessionsQuery, "connections_state_session", "connections_state"},
		{"calls", postgres.WaitSessionsQuery, "connections_wait_pkey", "connections_wait"},
		{"flow rows", postgres.StateRowsQuery, "connections_state_session", "connections_state"},
		{"call rows", postgres.WaitRowsQuery, "connections_wait_pkey", "connections_wait"},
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
				assert.NotContains(t, p, "Seq Scan on "+c.table, way+", "+c.name)
				assert.NotContains(t, p, "Sort", way+", "+c.name)
			}
		}
	}
	check("grown, no statistics", false)
	for _, table := range []string{"connections_state", "connections_wait"} {
		_, err = pool.Exec(ctx, `ANALYZE `+table)
		require.NoError(t, err)
	}
	check("analyzed", true)
}
