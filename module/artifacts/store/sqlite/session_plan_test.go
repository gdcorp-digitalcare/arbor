package sqlite_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/artifacts/store/sqlite"
	"github.com/loaapp/arbor/module/moduletest"
)

// The consistency checker's reads of the sessions the instances name use the
// index that leads with (app, scope), never a scan of the table or a sort,
// young, grown and after ANALYZE, on a realistic table: scopes that sort before
// "session:" (agent:, partition:, the app's own) and after it (user:), many
// versions a scope, and an app with no session scope. The sweep's range
// (scope > cursor and scope < 'session;') must be an index condition, so the
// scopes outside it are never read.
func TestTheSessionReadsSeekTheirIndex(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	cases := []struct {
		name, query, want string
		args              []any
	}{
		{"sweep", sqlite.SessionScopesAfterQuery, `SEARCH artifacts_version USING (COVERING )?INDEX (artifacts_version_scope|sqlite_autoindex_artifacts_version_1) \(app=\? AND scope>\? AND scope<\?\)`, []any{"rpg", "session:s00005", 100}},
		{"next app", sqlite.NextAppQuery, `SEARCH artifacts_version USING (COVERING )?INDEX (artifacts_version_scope|sqlite_autoindex_artifacts_version_1) \(app>\?\)`, []any{"care"}},
		{"tree", sqlite.SessionRowsQuery, `SEARCH artifacts_version USING (COVERING )?INDEX (artifacts_version_scope|sqlite_autoindex_artifacts_version_1) \(app=\? AND scope>\? AND scope<\?\)`, []any{"rpg", "session:s5", "session:s50", "session:s5", "session:s5/", "session:s5/"}},
	}
	check := func(way string) {
		for _, c := range cases {
			p := moduletest.SQLitePlan(t, db, c.query, c.args...)
			t.Logf("%s, %s:\n%s", way, c.name, p)
			assert.Regexp(t, c.want, p, way+", "+c.name)
			assert.NotContains(t, p, "TEMP B-TREE", way+", "+c.name)
			assert.NotContains(t, p, "SCAN artifacts_version", way+", "+c.name)
		}
	}
	check("young")
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	put := func(app, scope string, versions int) {
		for v := 0; v < versions; v++ {
			_, _, err := s.Put(ctx, artifacts.Version{ID: artifacts.ID{App: app, Scope: scope, Kind: "draft", Name: "plan"}, CreatedBy: "u", CreatedAt: at}, nil)
			require.NoError(t, err)
		}
	}
	for i := 0; i < 300; i++ {
		put("rpg", fmt.Sprintf("agent:a%04d", i), 1)
		put("rpg", fmt.Sprintf("partition:p%04d", i), 1)
		put("rpg", fmt.Sprintf("user:u%04d", i), 1)
		put("rpg", fmt.Sprintf("session:s%05d", i), 2)
		put("care", fmt.Sprintf("partition:p%04d", i), 1)
	}
	put("rpg", "app", 1)
	put("zed", "session:z1", 1)
	check("grown")
	_, err = db.Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")
}
