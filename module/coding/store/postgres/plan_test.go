//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/store/postgres"
	"github.com/loaapp/arbor/module/coding/storetest"
)

// The consistency checker's reads of the sessions the workspaces, the
// approvals and the held waits name seek an index that leads with the
// session, once the tables have statistics (autovacuum analyzes a grown
// table at once; before that the planner's defaults read a table this small
// whole, which is logged and not held to the plan).
// The plans are of the statements with literals in place of the parameters:
// the custom plan, which is the plan a prepared statement runs until a
// generic one costs no more.
func TestTheSessionReadsSeekTheirIndexes(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	for i := 0; i < 3000; i++ {
		id := fmt.Sprintf("s%05d", i)
		_, _, err := s.Create(ctx, storetest.Sample(id+".ws", id))
		require.NoError(t, err)
		require.NoError(t, s.RememberApproval(ctx, id, "shell:make", "ops", storetest.T0))
		require.NoError(t, s.AddWait(ctx, storetest.SampleWait("w"+id, id+".ws", id)))
	}
	cases := []struct{ name, query, index, table string }{
		{"workspaces", postgres.WorkspaceSessionsQuery, "coding_workspace_session", "coding_workspace"},
		{"approvals", postgres.ApprovalSessionsQuery, "coding_approval_pkey", "coding_approval"},
		{"waits", postgres.WaitSessionsQuery, "coding_wait_session", "coding_wait"},
		{"workspace rows", postgres.WorkspaceRowsQuery, "coding_workspace_session", "coding_workspace"},
		{"approval rows", postgres.ApprovalRowsQuery, "coding_approval_pkey", "coding_approval"},
		{"wait rows", postgres.WaitRowsQuery, "coding_wait_session", "coding_wait"},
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
	for _, table := range []string{"coding_workspace", "coding_approval", "coding_wait"} {
		_, err = pool.Exec(ctx, `ANALYZE `+table)
		require.NoError(t, err)
	}
	check("analyzed", true)
}
