package sqlite_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/module/outbound/store/sqlite"
	"github.com/loaapp/arbor/module/outbound/storetest"
)

// The consistency checker's sweep reads the sessions that hold a cursor by
// the primary key (session, ingress), covering, in order: no scan of the
// table and no sort, young, grown and after ANALYZE.
func TestTheSessionSweepSeeksThePrimaryKey(t *testing.T) {
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	check := func(way string) {
		p := moduletest.SQLitePlan(t, db, sqlite.SessionsAfterQuery, "s5", 100)
		t.Logf("%s:\n%s", way, p)
		assert.Regexp(t, `SEARCH outbound_cursor USING (COVERING )?INDEX sqlite_autoindex_outbound_cursor_1`, p, way)
		assert.NotContains(t, p, "TEMP B-TREE", way)
	}
	check("young")
	for i := 0; i < 2000; i++ {
		require.NoError(t, s.Open(context.Background(), storetest.Cursor(fmt.Sprintf("s%05d", i), "sms")))
	}
	check("grown")
	_, err = db.Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")
}
