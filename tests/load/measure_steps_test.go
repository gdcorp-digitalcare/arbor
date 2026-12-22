//go:build measure

package load_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The step read of a ledger page, before and after W8 (docs/read-write.md
// §4.6's third table): one session filled to 1,000 and to 9,000 ledger
// positions through the store's own calls (coordtest.SeedConversations),
// on SQLite and on an embedded Postgres 17, read as ReadLedger reads a
// page of 200 (usecase.DefaultLedgerLimit), from the start and at the tip.
//
//   - main: the step read main's SessionSnapshot made beside the page's
//     rows, its statement copied below as main had it on 2026-11-13 (the
//     steps committed after the cursor's time, sorted by time, at most the
//     page's size), run on the store's own database handle with the
//     follower's arguments: from the start, no time (a page of 200 steps);
//     at the tip, the last step's time (none);
//   - now, the page's steps: they are the steps of the page's rows
//     (domain.SnapshotQuery.StepsOfRows over the rows the ledger read
//     returned), with no statement of their own: timed in process;
//   - now, the ledger read whole: SessionSnapshot{Ledger, AfterPos,
//     Limit: 200, Steps} through the store, for scale.
//
// Every cell is the mean of MEASURE_STEP_READS (default 200) reads, timed
// by the wall clock around each, after 20 that are not timed (Postgres
// plans a statement on its first calls on a connection, then keeps it). It
// asserts nothing about the values; it prints one line per cell and the
// table:
//
//	go test -tags measure -run '^TestMeasureLedgerStepRead$' -count=1 -v -timeout 30m ./tests/load/
func TestMeasureLedgerStepRead(t *testing.T) {
	reads := measureEnv(t, "MEASURE_STEP_READS", 200)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Store | Ledger positions | Cursor | main: the step read | now: the page's steps | now: the ledger read whole |\n|---|---|---|---|---|---|\n")
	for _, store := range []string{"SQLite", "Postgres"} {
		for _, positions := range []int{1000, 9000} {
			t.Run(fmt.Sprintf("%s/positions=%d", store, positions), func(t *testing.T) {
				ctx := context.Background()
				var s domain.CoordinationStore
				var pool *pgxpool.Pool
				var mainRead func(after time.Time) (int, error)
				switch store {
				case "SQLite":
					st := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
					t.Cleanup(func() { _ = st.Close() })
					s = st
					mainRead = func(after time.Time) (int, error) {
						var ns int64
						if !after.IsZero() {
							ns = after.UnixNano()
						}
						return drainSQL(st.DB().QueryContext(ctx, mainStepsSQLite, ns, measureSession, 200))
					}
				default:
					pool = integtest.NewPool(t, url)
					st, err := postgres.NewCoordinationStore(ctx, pool)
					require.NoError(t, err)
					s = st
					mainRead = func(after time.Time) (int, error) { return drainPG(ctx, pool, after) }
				}
				coordtest.SeedConversations(t, s, "m", 1, positions/9)
				if pool != nil {
					_, err := pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
				}
				all, err := s.LedgerSince(ctx, measureSession, 0, 0)
				require.NoError(t, err)
				head := all[len(all)-1].Pos
				var lastStep time.Time
				for _, e := range all {
					if e.Step != nil {
						lastStep = e.Step.CommittedAt
					}
				}
				for _, cursor := range []string{"start", "tip"} {
					var afterPos int64
					var afterTime time.Time
					if cursor == "tip" {
						afterPos, afterTime = head, lastStep
					}
					q := domain.SnapshotQuery{SessionIDs: []string{measureSession}, Ledger: true, AfterPos: afterPos, Limit: 200, Steps: true}
					snap, err := domain.SessionSnapshotOf(ctx, s, q)
					require.NoError(t, err)
					n, err := mainRead(afterTime)
					require.NoError(t, err)
					mainMean := timeIt(t, reads, func() error { _, err := mainRead(afterTime); return err })
					pageMean := timeIt(t, reads, func() error { _ = q.StepsOfRows(snap.Entries); return nil })
					wholeMean := timeIt(t, reads, func() error { _, err := domain.SessionSnapshotOf(ctx, s, q); return err })
					t.Logf("MEASURE steps store=%s positions=%d (head %d) cursor=%s main_rows=%d page_steps=%d main=%s page=%s whole=%s",
						store, positions, head, cursor, n, len(snap.Steps), mainMean, pageMean, wholeMean)
					fmt.Fprintf(&b, "| %s | %d (%d) | %s | %s (%d steps) | %s (%d steps) | %s |\n", store, positions, head, cursor, mainMean, n, pageMean, len(snap.Steps), wholeMean)
				}
			})
		}
	}
	t.Logf("MEASURE ledger step read table (%d reads a cell):\n%s", reads, b.String())
}

// timeIt is the mean of reads calls of f by the wall clock, after 20 not
// timed.
func timeIt(t *testing.T, reads int, f func() error) time.Duration {
	t.Helper()
	for range 20 {
		require.NoError(t, f())
	}
	var total time.Duration
	for range reads {
		began := time.Now()
		require.NoError(t, f())
		total += time.Since(began)
	}
	return total / time.Duration(reads)
}

// drainSQL reads every row of a database/sql query, every column, and
// counts them.
func drainSQL(rows *sql.Rows, err error) (int, error) {
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return 0, err
	}
	vals := make([]any, len(cols))
	for i := range vals {
		vals[i] = new(sql.RawBytes)
	}
	n := 0
	for rows.Next() {
		if err := rows.Scan(vals...); err != nil {
			return n, err
		}
		n++
	}
	return n, rows.Err()
}

// drainPG reads main's step statement on Postgres, every row and column.
func drainPG(ctx context.Context, pool *pgxpool.Pool, after time.Time) (int, error) {
	rows, err := pool.Query(ctx, mainStepsPostgres, measureSession, after, 200)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		if _, err := rows.Values(); err != nil {
			return n, err
		}
		n++
	}
	return n, rows.Err()
}

// main's step read as it was on 2026-11-13 (store/sqlite/coordination.go
// and store/postgres/coordination.go at origin/main, stepsSince): the
// steps committed after a time, sorted by time.
const (
	mainStepsSQLite = `SELECT agent_id, epoch, step, pos, entries, processed, meter, final, committed_at, notes, rekey FROM turn_step_read
		WHERE committed_at > ? AND agent_id IN (SELECT id FROM agent WHERE session_id = ?)
		ORDER BY committed_at, agent_id, epoch, step LIMIT ?`
	mainStepsPostgres = `SELECT t.agent_id, t.epoch, t.step, t.entries, t.processed, t.final, t.committed_at, t.meter, t.pos, t.notes
		  FROM turn_step_read t JOIN agent a ON a.id = t.agent_id
		 WHERE a.session_id = $1 AND t.committed_at > $2
		 ORDER BY t.committed_at, t.agent_id, t.epoch, t.step
		 LIMIT CASE WHEN $3 > 0 THEN $3 END`
)
