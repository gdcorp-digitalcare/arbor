package sqlite_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/connections"
	"github.com/loaapp/arbor/module/connections/store/sqlite"
	"github.com/loaapp/arbor/module/moduletest"
)

// The consistency checker's reads of the sessions the flows and the held
// calls name seek an index that leads with the session (connections_state_session,
// the held calls' primary key): no scan of the table and no sort, young,
// grown and after ANALYZE.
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
		{"flows", sqlite.StateSessionsQuery, []any{"s5", 100}, `SEARCH connections_state USING (COVERING )?INDEX connections_state_session`},
		{"calls", sqlite.WaitSessionsQuery, []any{"s5", 100}, `SEARCH connections_wait USING (COVERING )?INDEX sqlite_autoindex_connections_wait_1`},
		{"flow rows", sqlite.StateRowsQuery, []any{"s5"}, `SEARCH connections_state USING (COVERING )?INDEX connections_state_session`},
		{"call rows", sqlite.WaitRowsQuery, []any{"s5"}, `SEARCH connections_wait USING (COVERING )?INDEX sqlite_autoindex_connections_wait_1`},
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
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	h := connections.ParticipantHolder("support", "okta|alice")
	for i := 0; i < 1000; i++ {
		id := fmt.Sprintf("s%05d", i)
		require.NoError(t, s.PutState(ctx, connections.State{ID: "st" + id, Holder: h, Name: "jira", Session: id, CreatedAt: at, ExpiresAt: at.Add(time.Hour)}))
		require.NoError(t, s.PutWait(ctx, connections.Wait{Holder: h, Name: "jira", Session: id, Agent: "a", CallID: "c", CreatedAt: at, ExpiresAt: at.Add(time.Hour)}))
	}
	check("grown")
	_, err = db.Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")
}
