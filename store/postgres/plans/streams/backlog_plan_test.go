//go:build integration

package streams_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The backlog read's prev on Postgres is computed once per stream and
// page, never searched once per row (2026-11-13: a burst of 144 rows, the
// shape of tests/scenarios' OutboxRebuild, called _stream_prev 144 times,
// each running the binding test on every earlier row of the actor before a
// sort, 1.45 s for one read): with 120 other sessions in the database, a
// read of one session's burst calls _stream_prev once, and the binding
// test function only on the few rows that search reads. The plans of the
// two reads it once asserted on look-alike statements written out with
// literals are asserted on the procedure itself: the prev search's by
// TestThePumpsReadSeeksOnlyTheSessionsUndeliveredRows (the real
// _stream_prev in the kept and the generic plan, with no statistics and
// after ANALYZE: no walk of outbox_event_pkey, no Seq Scan of the outbox,
// no other actor's row removed by a filter), and the page's range of a
// stream's rows (the others step) by
// TestTheOthersStepReadsTheActorsRowsInThePagesRange.
func TestBacklogReadComputesPrevOncePerPage(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	for i := range 120 {
		chattySession(t, s, fmt.Sprintf("other-%d", i), 30, 0)
	}
	rows := chattySession(t, s, "mine", 30, 120)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	analyzedByTheTest(t, pool)

	got, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "mine", Limit: 500})
	require.NoError(t, err)
	require.Len(t, got, rows)
	for i := 1; i < len(got); i++ {
		require.Equal(t, got[i-1].Pos, got[i].Prev, "each row's prev is the one before it")
	}
	require.NotZero(t, got[0].Prev, "the burst's first names the last reply delivered before it")

	calls := plantest.FunctionCalls(t, pool, func(tx pgx.Tx) {
		_, err := tx.Exec(ctx, `SELECT * FROM stream_backlog('mine', '', 0, false, NULL, 500)`)
		require.NoError(t, err)
	})
	assert.Equal(t, int64(1), calls["_stream_prev"], "one search for the row before the page, not one a row")
	assert.LessOrEqual(t, calls["_stream_binding_of"], int64(64), "the binding test on the search's few rows (the page's rows are matched once, in the read), never on every earlier row for every row")

}
