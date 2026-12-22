//go:build integration

package plans_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// A session's step is found by its session step (turn_step.session_step) by
// one seek of turn_step_session_step_idx (session_id, session_step), whatever
// the other sessions hold: the position of the step a reader names by its
// number, the steps from a number on, and the newest steps by number
// backward, which stop at their limit with no sort. The reads that ask them
// are the next change's; this holds the index to their statements.
func TestASessionStepIsOneSeekOfItsIndex(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "other", 60, 3)
	coordtest.SeedConversations(t, s, "mine", 1, 40)
	var total int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM turn_step`).Scan(&total))
	// as the procedures that read the ledger set them (enable_seqscan off,
	// and no bitmap scan, which on a few hundred rows is the cheapest plan of
	// an ordered read and sorts it)
	conn, err := pool.Acquire(ctx)
	require.NoError(t, err)
	defer conn.Release()
	for _, set := range []string{`SET enable_seqscan = off`, `SET enable_bitmapscan = off`} {
		_, err := conn.Exec(ctx, set)
		require.NoError(t, err)
	}
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		for _, c := range []struct {
			name, q string
			max     int
		}{
			{"the position of a step by its number", `SELECT t.pos FROM turn_step t WHERE t.session_id = 'mine-s0' AND t.session_step = 2`, 1},
			{"the steps from a number on", `SELECT t.pos FROM turn_step t WHERE t.session_id = 'mine-s0' AND t.session_step >= 60 ORDER BY t.session_step LIMIT 10`, 10},
			{"the newest steps by number", `SELECT t.pos FROM turn_step t WHERE t.session_id = 'mine-s0' AND t.session_step <= 30 ORDER BY t.session_step DESC LIMIT 10`, 10},
		} {
			rows, err := conn.Query(ctx, `EXPLAIN (ANALYZE, COSTS OFF) `+c.q)
			require.NoError(t, err)
			var lines []string
			for rows.Next() {
				var l string
				require.NoError(t, rows.Scan(&l))
				lines = append(lines, l)
			}
			require.NoError(t, rows.Err())
			plan := strings.Join(lines, "\n")
			name := way + ", " + c.name
			t.Logf("%s:\n%s", name, plan)
			assert.Contains(t, plan, "turn_step_session_step_idx", "%s: the index of the session step", name)
			assert.NotContains(t, plan, "Seq Scan", "%s", name)
			assert.NotContains(t, plan, "Sort", "%s: ordered by the index", name)
			read := 0
			for _, n := range nodesOn(plan, "turn_step") {
				read += max(rowsRead(n), 0)
			}
			assert.LessOrEqual(t, read, c.max, "%s: no row of another session read (%d rows in the table)", name, total)
		}
	})
}

// The sweeper's and the pump's reads leave an uncarried outbox row out, and
// the partial indexes that serve them (outbox_unpumped_pos_idx,
// outbox_unpumped_agent_pos_idx) exclude it: a row marked in the table is
// not read by either, and the heal's read of the delivered rows still reads it.
func TestTheSweepersAndThePumpsReadsLeaveAnUncarriedRowOut(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	session, before := coordtest.UncarriedFixture(t, s)
	marked := before[len(before)-1].Pos
	_, err = pool.Exec(ctx, `UPDATE outbox_event SET uncarried = true WHERE pos = $1`, marked)
	require.NoError(t, err)
	coordtest.CheckUncarriedSkipped(t, s, session, before, marked)
}
