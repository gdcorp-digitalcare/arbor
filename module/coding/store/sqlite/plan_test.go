package sqlite_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/store/sqlite"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/module/moduletest"
)

// The sweep's read of the hosts due (Store.Hosts) seeks the rows of the
// states it names by the host index and ranges their deadlines, young, grown
// and after ANALYZE, with the one and the several states it is asked for and
// a limit: a statement that read every workspace's row would cost a node
// more with each local workspace it had ever opened.
func TestTheHostsReadSeeksByTheHostIndex(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	explain := func(n int, limit bool) string {
		args := []any{}
		for range n {
			args = append(args, string(coding.HostProvisioning))
		}
		args = append(args, storetest.T0.UnixNano(), "node-1", storetest.T0.UnixNano())
		if limit {
			args = append(args, 10)
		}
		rows, err := db.Query(`EXPLAIN QUERY PLAN `+sqlite.HostsQuery(n, limit), args...)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
			out = append(out, detail)
		}
		require.NoError(t, rows.Err())
		return strings.Join(out, "\n")
	}
	check := func(way string) {
		for _, c := range []struct {
			n     int
			limit bool
		}{{1, false}, {3, false}, {3, true}} {
			p := explain(c.n, c.limit)
			t.Logf("%s, %d states, limit %v:\n%s", way, c.n, c.limit, p)
			assert.Contains(t, p, "USING INDEX coding_workspace_host", "%s: the host index", way)
			assert.NotContains(t, p, "SCAN coding_workspace", "%s: no read of every workspace", way)
		}
	}
	check("young")
	for i := range 3000 {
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
	check("grown")
	_, err = db.Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")

	got, err := s.Hosts(ctx, []coding.HostState{coding.HostProvisioning, coding.HostLost}, "node-1", storetest.T0.Add(time.Hour), 0)
	require.NoError(t, err)
	assert.Len(t, got, 20, "the read returns the remote rows of those states, no local one")
}

// The environment's read is a seek of its one row by the primary key, not a scan.
func TestTheEnvironmentReadSeeksItsOneRow(t *testing.T) {
	db := openKernel(t).DB()
	_, err := sqlite.New(db)
	require.NoError(t, err)
	rows, err := db.Query(`EXPLAIN QUERY PLAN SELECT id FROM coding_environment WHERE one = 1`)
	require.NoError(t, err)
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, rows.Err())
	p := strings.Join(plan, "\n")
	assert.Contains(t, p, "SEARCH coding_environment")
	assert.NotContains(t, p, "SCAN")
}

// The call record's read is a seek of its primary key, and the forgetting of old records ranges
// the time index: neither reads every call a workspace ever sent.
func TestTheCallRecordSeeksItsKeyAndForgettingRangesTheTimeIndex(t *testing.T) {
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	for i := range 3000 {
		_, _, err := s.RecordCall(context.Background(), coding.CallRecord{Actor: fmt.Sprintf("s1.a%d", i%30), Session: "s1", CallID: fmt.Sprintf("c%d", i), Generation: 1,
			Holder: "n1", At: storetest.T0.Add(time.Duration(i) * time.Second)})
		require.NoError(t, err)
		require.NoError(t, s.OweDestroy(context.Background(), coding.OwedDestroy{Backend: "b", Handle: fmt.Sprintf("h%d", i), NextAttempt: storetest.T0.Add(time.Duration(i) * time.Second)}))
	}
	_, err = db.Exec(`ANALYZE`)
	require.NoError(t, err)
	plan := func(q string, args ...any) string {
		rows, err := db.Query(`EXPLAIN QUERY PLAN `+q, args...)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
			out = append(out, detail)
		}
		require.NoError(t, rows.Err())
		return strings.Join(out, "\n")
	}
	p := plan(`SELECT generation FROM coding_call WHERE actor = ? AND call_id = ?`, "s1.a1", "c1")
	assert.Contains(t, p, "SEARCH coding_call")
	assert.NotContains(t, p, "SCAN")
	p = plan(`DELETE FROM coding_call WHERE at < ?`, storetest.T0.UnixNano())
	assert.Contains(t, p, "coding_call_at")
	assert.NotContains(t, p, "SCAN coding_call\n")
	p = plan(`DELETE FROM coding_call WHERE actor = ?`, "s1.a1")
	assert.NotContains(t, p, "SCAN")
	p = plan(`INSERT INTO coding_call (actor, call_id, session, generation, holder, lease_until, at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (actor, call_id) DO UPDATE SET holder = excluded.holder, lease_until = excluded.lease_until
		WHERE coding_call.generation = excluded.generation AND (coding_call.holder = excluded.holder OR coding_call.lease_until <= excluded.at)
		RETURNING generation, holder, lease_until, at`, "s1.a1", "c1", "s1", 1, "n1", 0, 0)
	assert.NotContains(t, p, "SCAN coding_call", "the record's own statement is a seek of the key")
	p = plan(`SELECT `+"backend, handle"+` FROM coding_owed_destroy WHERE next_attempt <= ? ORDER BY first_failure, handle LIMIT ?`, storetest.T0.UnixNano(), 20)
	assert.Contains(t, p, "coding_owed_destroy_next", "the due destroys range the time index")
}

// The consistency checker's reads of the sessions the workspaces, the
// approvals and the held waits name seek an index that leads with the
// session: no scan of the table and no sort, young, grown and after ANALYZE.
func TestTheSessionReadsSeekTheirIndexes(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	cases := []struct {
		name, query string
		args        []any
		want        string
	}{
		{"workspaces", sqlite.WorkspaceSessionsQuery, []any{"s5", 100}, `SEARCH coding_workspace USING (COVERING )?INDEX coding_workspace_session`},
		{"approvals", sqlite.ApprovalSessionsQuery, []any{"s5", 100}, `SEARCH coding_approval USING (COVERING )?INDEX sqlite_autoindex_coding_approval_1`},
		{"waits", sqlite.WaitSessionsQuery, []any{"s5", 100}, `SEARCH coding_wait USING (COVERING )?INDEX coding_wait_session`},
		{"workspace rows", sqlite.WorkspaceRowsQuery, []any{"s5"}, `SEARCH coding_workspace USING (COVERING )?INDEX coding_workspace_session`},
		{"approval rows", sqlite.ApprovalRowsQuery, []any{"s5"}, `SEARCH coding_approval USING (COVERING )?INDEX sqlite_autoindex_coding_approval_1`},
		{"wait rows", sqlite.WaitRowsQuery, []any{"s5"}, `SEARCH coding_wait USING (COVERING )?INDEX coding_wait_session`},
	}
	check := func(way string) {
		for _, c := range cases {
			p := moduletest.SQLitePlan(t, db, c.query, c.args...)
			t.Logf("%s, %s:\n%s", way, c.name, p)
			assert.Regexp(t, c.want, p, way+", "+c.name)
			assert.NotContains(t, p, "TEMP B-TREE", way+", "+c.name)
		}
	}
	check("young")
	for i := 0; i < 1000; i++ {
		id := fmt.Sprintf("s%05d", i)
		_, _, err := s.Create(ctx, storetest.Sample(id+".ws", id))
		require.NoError(t, err)
		require.NoError(t, s.RememberApproval(ctx, id, "shell:make", "ops", storetest.T0))
		require.NoError(t, s.AddWait(ctx, storetest.SampleWait("w"+id, id+".ws", id)))
	}
	check("grown")
	_, err = db.Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")
}
