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

	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/store/postgres"
	"github.com/loaapp/arbor/module/coding/storetest"
)

// The sweep's read of the hosts due (Store.Hosts) seeks the rows of the
// states it names by the host index and ranges their deadlines, in the
// custom plan of a call and in the generic plan a prepared statement keeps,
// on a database no statistics describe and after ANALYZE, with the limit and
// without: a statement that read every workspace's row would cost a node
// more with each local workspace it had ever opened.
func TestTheHostsReadSeeksByTheHostIndex(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	// the seed is the database's whole size and statistics: no vacuum
	// between the seed and the plan
	_, err = pool.Exec(ctx, `ALTER TABLE coding_workspace SET (autovacuum_enabled = false)`)
	require.NoError(t, err)

	plan := func(mode string, limit bool) string {
		conn, err := pool.Acquire(ctx)
		require.NoError(t, err)
		defer conn.Release()
		_, err = conn.Exec(ctx, `SET plan_cache_mode = `+mode)
		require.NoError(t, err)
		call := `EXPLAIN EXECUTE hosts_due(ARRAY['provisioning', 'lost'], '` + storetest.T0.Format(time.RFC3339) + `'::timestamptz, 'node-1'`
		types := `text[], timestamptz, text`
		if limit {
			call += `, 10`
			types += `, int`
		}
		call += `)`
		_, err = conn.Exec(ctx, `PREPARE hosts_due(`+types+`) AS `+strings.TrimSpace(postgres.HostsQuery(limit)))
		require.NoError(t, err)
		defer func() { _, _ = conn.Exec(ctx, `DEALLOCATE hosts_due`) }()
		rows, err := conn.Query(ctx, call)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			out = append(out, line)
		}
		require.NoError(t, rows.Err())
		return strings.Join(out, "\n")
	}
	check := func(way string) {
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			for _, limit := range []bool{false, true} {
				p := plan(mode, limit)
				t.Logf("%s, %s, limit %v:\n%s", way, mode, limit, p)
				assert.Contains(t, p, "coding_workspace_host", "%s, %s: the host index", way, mode)
				assert.NotContains(t, p, "Seq Scan on coding_workspace", "%s, %s: no read of every workspace", way, mode)
			}
		}
	}
	for i := range 4000 {
		w := storetest.Sample(fmt.Sprintf("s1.l%04d", i), "s1")
		w.OpenedAt = storetest.T0.Add(time.Duration(i) * time.Second)
		_, _, err := s.Create(ctx, w)
		require.NoError(t, err)
	}
	for i := range 40 {
		w := storetest.Remote(fmt.Sprintf("s1.r%02d", i), "s1")
		w.Host.State = []coding.HostState{coding.HostProvisioning, coding.HostOpen, coding.HostLost, coding.HostStopped}[i%4]
		_, _, err := s.Create(ctx, w)
		require.NoError(t, err)
	}
	check("young")
	_, err = pool.Exec(ctx, `ANALYZE coding_workspace`)
	require.NoError(t, err)
	check("analyzed")

	got, err := s.Hosts(ctx, []coding.HostState{coding.HostProvisioning, coding.HostLost}, "node-1", storetest.T0.Add(time.Hour), 0)
	require.NoError(t, err)
	assert.Len(t, got, 20, "the read returns the remote rows of those states, no local one")
}

// The call record's read is an index seek of its primary key and the forgetting of old records ranges the
// time index, in the custom and the generic plan, on a table of thousands: neither reads every call.
func TestTheCallRecordSeeksItsKeyAndForgettingRangesTheTimeIndex(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `ALTER TABLE coding_call SET (autovacuum_enabled = false)`)
	require.NoError(t, err)
	for i := range 4000 {
		_, _, err := s.RecordCall(ctx, coding.CallRecord{Actor: fmt.Sprintf("s1.a%d", i%30), Session: "s1", CallID: fmt.Sprintf("c%d", i), Generation: 1,
			Holder: "n1", At: storetest.T0.Add(time.Duration(i) * time.Second)})
		require.NoError(t, err)
	}
	_, err = pool.Exec(ctx, `ANALYZE coding_call`)
	require.NoError(t, err)
	explain := func(mode, prepared, types, call string) string {
		conn, err := pool.Acquire(ctx)
		require.NoError(t, err)
		defer conn.Release()
		_, err = conn.Exec(ctx, `SET plan_cache_mode = `+mode)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, `PREPARE q(`+types+`) AS `+prepared)
		require.NoError(t, err)
		defer func() { _, _ = conn.Exec(ctx, `DEALLOCATE q`) }()
		rows, err := conn.Query(ctx, `EXPLAIN EXECUTE q(`+call+`)`)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			out = append(out, line)
		}
		require.NoError(t, rows.Err())
		return strings.Join(out, "\n")
	}
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		p := explain(mode, `SELECT generation FROM coding_call WHERE actor = $1 AND call_id = $2`, `text, text`, `'s1.a1', 'c1'`)
		assert.Contains(t, p, "coding_call_pkey", "%s: the key", mode)
		assert.NotContains(t, p, "Seq Scan on coding_call", mode)
		p = explain(mode, `DELETE FROM coding_call WHERE at < $1`, `timestamptz`, `'`+storetest.T0.Format(time.RFC3339)+`'::timestamptz`)
		assert.Contains(t, p, "coding_call_at", "%s: the time index", mode)
	}
}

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
