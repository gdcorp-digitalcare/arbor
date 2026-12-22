package sqlite_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/module/schedules"
	"github.com/loaapp/arbor/module/schedules/store/sqlite"
)

// The consistency checker's reads of the sessions the schedules name seek
// the indexes on the session columns (schedules_firing_session,
// schedules_run_session): no scan of the table and no sort, young, grown and
// after ANALYZE.
func TestTheSessionReadsSeekTheirIndexes(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	cases := []struct {
		name, query string
		args        []any
		want        []string
	}{
		{"firings", sqlite.FiringSessionsQuery, []any{"s5", 100}, []string{`SEARCH schedules_firing USING (COVERING )?INDEX schedules_firing_session`}},
		{"runs", sqlite.RunSessionsQuery, []any{"s5", 100}, []string{`SEARCH schedules_run USING (COVERING )?INDEX schedules_run_session`}},
		{"count", sqlite.SessionRowsQuery, []any{"s5", "s5"}, []string{`SEARCH schedules_firing USING (COVERING )?INDEX schedules_firing_session`, `SEARCH schedules_run USING (COVERING )?INDEX schedules_run_session`}},
	}
	check := func(way string) {
		for _, c := range cases {
			p := moduletest.SQLitePlan(t, db, c.query, c.args...)
			t.Logf("%s, %s:\n%s", way, c.name, p)
			for _, w := range c.want {
				assert.Regexp(t, w, p, way+", "+c.name)
			}
			assert.NotContains(t, p, "TEMP B-TREE", way+", "+c.name)
		}
	}
	check("young")
	tick := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 1000; i++ {
		name := fmt.Sprintf("sched%d", i)
		_, err := s.Arm(ctx, "app", name, "every 5m", tick, tick)
		require.NoError(t, err)
		require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "app", Name: name, Tick: tick, At: tick, Outcome: domain.ScheduleFired, Session: fmt.Sprintf("s%05d", i)}, tick.Add(time.Hour), time.Time{}, 0))
	}
	check("grown")
	_, err = db.Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")
}
