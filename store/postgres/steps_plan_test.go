//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The steps are read by position (docs/read-write.md W8), and every read
// of them seeks an index; none scans turn_step. With 200 other sessions in
// the database, written before and after the one read:
//
//   - a ledger page's steps have no statement of their own: they are the
//     step rows the ledger read already reads (StepRowsQuery, since K-25 the
//     procedure ledger_since_steps, whose statement is read in the plans of
//     its calls: plantest.ProcedurePlans), which seeks each of the session's
//     actors' steps by the key (turn_step_pkey);
//   - the snapshot's read of every step of a session, and of the window of
//     time the activity figures read, seeks each actor's steps by the key
//     and sorts them by position, the shape main's read by commit time had.
func TestStepReadsSeekAnIndex(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "before", 100, 3)
	coordtest.SeedConversations(t, s, "mine", 1, 3)
	coordtest.SeedConversations(t, s, "after", 100, 3)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	analyzedByTheTest(t, pool)
	var hi int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT max(t.pos) FROM turn_step t JOIN agent a ON a.id = t.agent_id WHERE a.session_id = 'mine-s0'`).Scan(&hi))

	type read struct {
		name, index string
		args        []any
	}
	// the snapshot's read of every step of a session, and of a window of
	// time, is a procedure's statement (session_steps, since K-25): read in the
	// plans of its calls (plantest.ProcedurePlans), the first call's made for
	// its arguments as the EXPLAIN of the Go statement was before
	for _, c := range []struct {
		name  string
		since time.Time
		limit int
	}{{"every step of the session", time.Time{}, 0}, {"a window of time", coordtest.T0(), 10_000}} {
		t.Run(c.name, func(t *testing.T) {
			q, args := postgres.StepsQuery("mine-s0", c.since, c.limit)
			plans := plantest.ProcedurePlans(t, pool, q, args...)
			first, kept, generic := plans.Of(t, "FROM turn_step t JOIN agent a")
			t.Logf("first call:\n%s\nthe kept plan:\n%s\nthe generic plan:\n%s", first, kept, generic)
			assert.Contains(t, first, "turn_step_pkey")
			for which, p := range map[string]string{"first call": first, "the kept plan": kept, "the generic plan": generic} {
				assert.NotContains(t, p, "Seq Scan on turn_step", "%s: no scan of the steps", which)
			}
		})
	}

	// the ledger read's step rows are a procedure's statement: every plan of
	// it, the first call's, the connection's kept one and the generic one,
	// seeks the session's steps by turn_step_session_pos_idx (session_id, pos)
	// from the cursor and stops at the limit (docs/bugs.md K-83). Before K-83
	// the first call sought each actor's steps by turn_step_pkey and sorted
	// them, and the kept and generic plans walked turn_step_pos_idx through
	// every session's positions past the cursor (the whole index here, from
	// the start).
	for _, r := range []read{
		{name: "the ledger read's step rows from the start", index: "turn_step_session_pos_idx", args: []any{"mine-s0", int64(0), 200}},
		{name: "the ledger read's step rows at the tip", index: "turn_step_session_pos_idx", args: []any{"mine-s0", hi, 200}},
	} {
		t.Run(r.name, func(t *testing.T) {
			require.Equal(t, `SELECT * FROM ledger_since_steps($1, $2, $3)`, postgres.StepRowsQuery)
			plans := plantest.ProcedurePlans(t, pool, postgres.StepRowsQuery, r.args...)
			first, kept, generic := plans.Of(t, stepsMarker)
			t.Logf("the kept plan:\n%s\nthe generic plan:\n%s", kept, generic)
			t.Logf("first call:\n%s", first)
			for which, p := range map[string]string{"first call": first, "the kept plan": kept, "the generic plan": generic} {
				assert.Contains(t, p, r.index, "%s: the session's steps by its index", which)
				assert.NotContains(t, p, "Seq Scan on turn_step", "%s: no scan of the steps", which)
			}
		})
	}

	// main's read, by commit time, for the record
	main := `SELECT t.agent_id FROM turn_step_read t JOIN agent a ON a.id = t.agent_id
		 WHERE a.session_id = $1 AND t.committed_at > $2
		 ORDER BY t.committed_at, t.agent_id, t.epoch, t.step
		 LIMIT CASE WHEN $3 > 0 THEN $3 END`
	t.Logf("main's read by commit time:\n%s", explainWith(t, pool, main, "mine-s0", time.Time{}, 200))
}

// The markers of the ledger page's two statements in the plans a call logs.
const (
	rowsMarker  = "FROM message m WHERE m.session_id = p_session AND m.seq > p_after"
	stepsMarker = "FROM turn_step x WHERE x.session_id = p_session"
)

// explainWith is q's plan with its arguments bound, made in the state
// assertPlanSteady asserts.
func explainWith(t *testing.T, pool *pgxpool.Pool, q string, args ...any) string {
	t.Helper()
	assertPlanSteady(t, pool)
	rows, err := pool.Query(context.Background(), `EXPLAIN `+q, args...)
	require.NoError(t, err)
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var l string
		require.NoError(t, rows.Scan(&l))
		lines = append(lines, l)
	}
	require.NoError(t, rows.Err())
	return strings.Join(lines, "\n")
}

// A page of a long session's ledger read from a late position costs the
// page, not the session before the cursor (the coordinator's question on
// ledger_since_rows and ledger_since_steps, K-25, 2026-11-16): a session of
// two actors and 400 turns, LedgerSince's two reads past a position 30
// entries from the end, a page of 10, in the plan of the first call, the one
// the connection keeps and the generic one, with no statistics and after
// ANALYZE. Each relation of the statements is logged with the rows read over
// the call, against the session's rows in it.
func TestLedgerSinceReadsOfALongSessionAtALatePosition(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "other", 20, 3)
	coordtest.SeedConversations(t, s, "longs", 1, 400)
	sid := "longs-s0"
	all, err := s.LedgerSince(ctx, sid, 0, 0)
	require.NoError(t, err)
	require.Greater(t, len(all), 3000)
	const limit = 10
	late := all[len(all)-30].Pos
	t.Logf("the session's ledger holds %d rows; the read is past position %d, 30 from the end", len(all), late)
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		for _, r := range []struct{ name, call, marker string }{
			{"ledger_since_rows", `SELECT * FROM ledger_since_rows($1, $2, $3)`, rowsMarker},
			{"ledger_since_steps", `SELECT * FROM ledger_since_steps($1, $2, $3)`, stepsMarker},
		} {
			t.Run(r.name, func(t *testing.T) {
				plans := plantest.ProcedurePlans(t, pool, r.call, sid, late, limit)
				first, kept, generic := plans.Of(t, r.marker)
				for which, text := range map[string]string{"first call": first, "the kept plan": kept, "the generic plan": generic} {
					scans, returned := textScans(text)
					read := map[string]float64{}
					for _, n := range scans {
						read[n.relation] += n.readRows()
					}
					t.Logf("%s, %s, %s: returned %d, rows read over the call: %v", way, r.name, which, returned, read)
					// every source read to the page's limit at most, in every
					// plan and with or without statistics (docs/bugs.md K-83;
					// before it only the analyzed steps' read was bounded)
					for rel, n := range read {
						assert.LessOrEqual(t, n, float64(4*limit+30), "%s, %s: %s's rows read are about the page's, not the session's", way, which, rel)
					}
					for _, n := range scans {
						if n.readRows() > 4*limit+30 {
							t.Logf("%s, %s, %s: %s", way, r.name, which, n.line)
						}
					}
				}
			})
		}
	})
}

// The newest steps of a session (session_steps with a limit keeps the
// highest positions) are read by the session's actors' keys and cut after
// the sort, never by walking turn_step_pos_idx backward from the end of the
// table looking for the session's rows: for a short session written first
// among many, that walk reads the whole table to find three rows. The limit
// below the session's steps, with and without a window, for a long session
// and the old short one, in the plan of the first call, the kept plan and
// the generic one, with no statistics and after ANALYZE.
func TestTheNewestStepsOfASessionSeekItsActorsKeys(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "small", 1, 3)
	coordtest.SeedConversations(t, s, "other", 150, 3)
	coordtest.SeedConversations(t, s, "long", 1, 600)
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		for _, c := range []struct {
			name, session string
			since         time.Time
			limit         int
		}{
			{"the old short session", "small-s0", time.Time{}, 2},
			{"the old short session in a window", "small-s0", coordtest.T0(), 2},
			{"the long session", "long-s0", time.Time{}, 100},
			{"the long session in a window", "long-s0", coordtest.T0(), 100},
		} {
			t.Run(c.name, func(t *testing.T) {
				q, args := postgres.StepsQuery(c.session, c.since, c.limit)
				plans := plantest.ProcedurePlans(t, pool, q, args...)
				first, kept, generic := plans.Of(t, "FROM turn_step t JOIN agent a")
				t.Logf("%s\nfirst call:\n%s\nthe kept plan:\n%s\nthe generic plan:\n%s", way, first, kept, generic)
				assert.Contains(t, first, "turn_step_pkey")
				for which, p := range map[string]string{"first call": first, "the kept plan": kept, "the generic plan": generic} {
					assert.NotContains(t, p, "Seq Scan on turn_step", "%s: no scan of the steps", which)
					assert.NotContains(t, p, "turn_step_pos_idx", "%s: no walk of the position index", which)
				}
			})
		}
	})
}
