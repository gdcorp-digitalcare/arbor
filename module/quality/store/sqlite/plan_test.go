package sqlite_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/module/quality/store/sqlite"
	"github.com/loaapp/arbor/module/quality/storetest"
)

// The consistency checker's sweep reads the sessions that hold a follow by
// the primary key (session), covering, in order: no scan, no sort, young,
// grown and after ANALYZE.
func TestTheFollowSweepSeeksThePrimaryKey(t *testing.T) {
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	check := func(way string) {
		p := moduletest.SQLitePlan(t, db, sqlite.FollowSessionsQuery, "s5", 100)
		t.Logf("%s:\n%s", way, p)
		assert.Regexp(t, `SEARCH quality_follow USING (COVERING )?INDEX sqlite_autoindex_quality_follow_1`, p, way)
		assert.NotContains(t, p, "TEMP B-TREE", way)
	}
	check("young")
	for i := 0; i < 2000; i++ {
		require.NoError(t, s.OpenFollow(context.Background(), storetest.SampleFollow("shop", fmt.Sprintf("s%05d", i), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))))
	}
	check("grown")
	_, err = db.Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")
}

// The residue check's one read of a session's live grades goes by the
// (app, session) index, whatever the number of evals.
func TestTheLiveGradeProbeSeeksTheSessionIndex(t *testing.T) {
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	ctx := context.Background()
	check := func(way string) {
		p := moduletest.SQLitePlan(t, db, sqlite.HasLiveGradeQuery, "shop", "s5")
		t.Logf("%s:\n%s", way, p)
		assert.Regexp(t, `SEARCH quality_grade USING INDEX quality_grade_session`, p, way)
		assert.NotContains(t, p, "TEMP B-TREE", way)
	}
	check("young")
	for i := 0; i < 20; i++ {
		require.NoError(t, s.PutEval(ctx, storetest.SampleEval("shop", fmt.Sprintf("e%02d", i), 1, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))))
	}
	for i := 0; i < 1000; i++ {
		require.NoError(t, s.PutGrade(ctx, storetest.SampleGrade("shop", fmt.Sprintf("e%02d", i%20), 1, fmt.Sprintf("s%05d", i), int64(10+i), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))))
	}
	check("grown")
	_, err = db.Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")
}
