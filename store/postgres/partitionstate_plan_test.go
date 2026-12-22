//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A partition's state (GetPartition, K-42) is read at the store for that
// partition alone: the tally by revision and status over every session of
// it, and the page of its running sessions. Each reads session by an index
// whose condition names the partition, and no sequential scan of session,
// whatever the app's other partitions hold, in each state of the
// statistics: none (a fresh connection's first call, and the plan the held
// connection keeps after more than five), analyzed, and mature (analyzed
// over the app's other partitions, then the partition grown past what the
// statistics saw).
func TestAPartitionsStateReadsThePartitionByItsIndex(t *testing.T) {
	ctx := context.Background()
	base := newPlanPool(t)
	seed := func(from, n int, partition string) {
		_, err := base.Exec(ctx, fmt.Sprintf(`INSERT INTO session (id, app, status, created_at, partition, revision)
			SELECT 's' || i, 'care', CASE WHEN i %% 10 = 0 THEN 'closed' ELSE 'running' END,
			       timestamptz '2026-01-01' + i * interval '1 minute', %s, i %% 3
			  FROM generate_series(%d, %d) i`, partition, from, from+n-1))
		require.NoError(t, err)
	}
	reads := func(h *held) {
		_, err := h.s.TallySessions(ctx, domain.SessionFilter{App: "care", Partition: "part-7", Status: domain.SessionStatusAll, Kind: domain.SessionKindAny},
			domain.TallyQuery{ByRevision: true})
		require.NoError(t, err)
		_, err = h.s.FindSessions(ctx, domain.SessionFilter{App: "care", Partition: "part-7", Status: domain.SessionRunning})
		require.NoError(t, err)
	}
	check := func(state string, h *held) {
		plans, err := h.explain(t, func() error { reads(h); return nil })
		require.NoError(t, err)
		var sessionReads int
		for _, p := range plans {
			if !strings.Contains(p.plan, " on session ") {
				continue
			}
			sessionReads++
			t.Logf("%s:\n%s", state, p.plan)
			assert.NotContains(t, p.plan, "Seq Scan on session ", "%s: a sequential scan of session", state)
			assert.Contains(t, p.plan, "session_app_partition_idx", "%s: the partition read by its index", state)
		}
		assert.GreaterOrEqual(t, sessionReads, 2, "%s: both reads explained", state)
	}
	seed(1, 400, `'part-' || (i % 200)`)
	seed(401, 40000, `'part-' || (i % 200)`)

	none := newHeld(t, base)
	check("no statistics, first call", none)
	for i := 0; i < 6; i++ {
		reads(none)
	}
	check("no statistics, the plan kept", none)

	_, err := base.Exec(ctx, `ANALYZE session`)
	require.NoError(t, err)
	check("analyzed", newHeld(t, base))

	seed(40401, 20000, `'part-7'`)
	mature := newHeld(t, base)
	check("mature, the partition grown past the statistics", mature)
	for i := 0; i < 6; i++ {
		reads(mature)
	}
	check("mature, the plan kept", mature)
}
