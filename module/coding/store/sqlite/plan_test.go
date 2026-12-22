package sqlite_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/store/sqlite"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/module/moduletest"
)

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
