//go:build integration

package plans_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The listing an erase makes of the imports of a partition's archives
// (SessionFilter.OriginApp, OriginPartition) seeks the partial index of the
// origin, session_origin_idx, on a table grown past what a planner reads whole:
// as a fresh call plans it for its values and as a kept connection plans it
// generically, statistics stale and fresh, with sequential scans off and on.
// The statement states the index's condition (origin_partition <> ”), which
// a parameter alone does not prove to a generic plan.
func TestTheListingOfAPartitionsImportsSeeksTheOriginIndex(t *testing.T) {
	ctx := context.Background()
	pool := plantest.NewPlanPool(t, adminURL)
	_, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	off := seqScansOff(t, pool)
	seed := func(from, n int) {
		_, err := pool.Exec(ctx, `INSERT INTO session (id, app, status, created_at, kind, origin_app, origin_partition)
			SELECT 'p0.s' || g, 'care', 'closed', timestamptz '2026-09-01 00:00:00+00' + g * interval '1 minute', CASE WHEN g % 5 = 0 THEN 'replay' ELSE 'live' END,
			       CASE WHEN g % 100 = 0 THEN 'care' ELSE '' END, CASE WHEN g % 100 = 0 THEN 'part-' || (g % 7) ELSE '' END
			  FROM generate_series($1::int, $2::int) g`, from, from+n-1)
		require.NoError(t, err)
	}
	now := time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC)
	filters := []domain.SessionFilter{
		{OriginApp: "care", OriginPartition: "part-3", Kind: domain.SessionKindAny, Limit: 500, Now: now},
		{OriginApp: "care", OriginPartition: "part-3", Kind: domain.SessionKindAny, Status: domain.SessionStatusAll, Limit: 500, Now: now,
			After: &domain.SessionCursor{CreatedAt: now, ID: "p0.s99999"}},
	}
	check := func(way string) {
		for _, scans := range []struct {
			name string
			on   bool
		}{{"scans off", false}, {"scans on", true}} {
			target := off
			if scans.on {
				target = pool
			}
			for _, mode := range []string{"auto", "force_generic_plan"} {
				for i, f := range filters {
					for _, st := range postgres.SessionStatements(f, domain.TallyQuery{Counts: true}) {
						if st.Name != "page" && st.Name != "ended" {
							continue
						}
						text := strings.Join(plantest.ExplainedCalls(t, target, mode, 1, st.SQL, st.Args...)[0], "\n")
						what := fmt.Sprintf("%s, %s, %s, filter %d, %s", way, scans.name, mode, i, st.Name)
						t.Logf("%s:\n%s", what, text)
						assert.Contains(t, text, "session_origin_idx", what)
						assert.NotRegexp(t, seqScanSession, text, what)
					}
				}
			}
		}
	}
	seed(1, 30000)
	check("grown, statistics stale")
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	check("grown, analyzed")
}
