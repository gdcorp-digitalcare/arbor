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

	"github.com/loaapp/arbor/module/quality/store/postgres"
	"github.com/loaapp/arbor/module/quality/storetest"
)

// The consistency checker's sweep reads the sessions that hold a follow by
// the primary key, in order, once the table has statistics (autovacuum
// analyzes a grown table at once; before that the planner's defaults read a
// table this small whole, which is logged and not held to the plan).
func TestTheFollowSweepSeeksThePrimaryKey(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	check := func(way string, hold bool) {
		q := strings.NewReplacer("$1", "'s00005'", "$2", "100").Replace(postgres.FollowSessionsQuery)
		rows, err := pool.Query(ctx, `EXPLAIN (COSTS OFF) `+q)
		require.NoError(t, err)
		defer rows.Close()
		var plan []string
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			plan = append(plan, line)
		}
		p := strings.Join(plan, "\n")
		t.Logf("%s:\n%s", way, p)
		if hold {
			assert.Contains(t, p, "Index Only Scan using quality_follow_pkey", way)
			assert.NotContains(t, p, "Seq Scan", way)
			assert.NotContains(t, p, "Sort", way)
		}
	}
	for i := 0; i < 3000; i++ {
		require.NoError(t, s.OpenFollow(ctx, storetest.SampleFollow("shop", fmt.Sprintf("s%05d", i), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))))
	}
	check("grown, no statistics", false)
	_, err = pool.Exec(ctx, `ANALYZE quality_follow`)
	require.NoError(t, err)
	check("analyzed", true)
}

// The residue check's one read of a session's live grades goes by the
// (app, session) index (after ANALYZE; before it the planner's defaults read
// a table this small whole, which is logged and not held).
func TestTheLiveGradeProbeSeeksTheSessionIndex(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	check := func(way string, hold bool) {
		q := strings.NewReplacer("$1", "'shop'", "$2", "'s00005'").Replace(postgres.HasLiveGradeQuery)
		rows, err := pool.Query(ctx, `EXPLAIN (COSTS OFF) `+q)
		require.NoError(t, err)
		defer rows.Close()
		var plan []string
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			plan = append(plan, line)
		}
		p := strings.Join(plan, "\n")
		t.Logf("%s:\n%s", way, p)
		if hold {
			assert.Contains(t, p, "quality_grade_session", way)
			assert.NotContains(t, p, "Seq Scan", way)
		}
	}
	for i := 0; i < 20; i++ {
		require.NoError(t, s.PutEval(ctx, storetest.SampleEval("shop", fmt.Sprintf("e%02d", i), 1, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))))
	}
	for i := 0; i < 3000; i++ {
		require.NoError(t, s.PutGrade(ctx, storetest.SampleGrade("shop", fmt.Sprintf("e%02d", i%20), 1, fmt.Sprintf("s%05d", i), int64(10+i), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))))
	}
	check("grown, no statistics", false)
	_, err = pool.Exec(ctx, `ANALYZE quality_grade`)
	require.NoError(t, err)
	check("analyzed", true)
}
