//go:build integration

package plans_test

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/postgres"
)

// recorder is a require.TestingT that records a failure and stops the
// goroutine it runs in, as a test's FailNow does.
type recorder struct{ failed []string }

func (r *recorder) Errorf(format string, args ...any) {
	r.failed = append(r.failed, fmt.Sprintf(format, args...))
}
func (r *recorder) FailNow() { runtime.Goexit() }

// failure is what check reported on pool's database, "" when it passed.
func failure(check func(require.TestingT, *pgxpool.Pool), pool *pgxpool.Pool) string {
	r := &recorder{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		check(r, pool)
	}()
	<-done
	return strings.Join(r.failed, "\n")
}

// The plan helpers refuse a database autovacuum can reach or whose
// statistics are not the state the test set: a database made by
// newPool (autovacuum on), one table's autovacuum or its TOAST table's
// turned back on, a table created after newPlanPool, one table analyzed
// alone; and accept newPlanPool's database before and after the test's
// own ANALYZE. Every plan test makes its plans through those helpers, so
// one that seeds a database autovacuum can reach fails.
func TestThePlanHelpersHoldEveryTableOfTheSchema(t *testing.T) {
	ctx := context.Background()
	exec := func(t *testing.T, pool *pgxpool.Pool, q string) {
		t.Helper()
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	t.Run("newPlanPool's database, no statistics", func(t *testing.T) {
		pool := newPlanPool(t)
		require.Empty(t, failure(assertPlanSteady, pool))
		require.Empty(t, failure(neverAnalyzed, pool))
		require.NotEmpty(t, failure(analyzedByTheTest, pool), "not analyzed")
		tables := planTables(t, pool)
		require.Greater(t, len(tables), 10, "the kernel's tables")
		toast := 0
		for _, tb := range tables {
			require.False(t, tb.Autovacuum, "%s", tb)
			if tb.HasToast {
				toast++
				require.False(t, tb.ToastAutovacuum, "%s", tb)
			}
		}
		require.Positive(t, toast, "tables with a TOAST table")
	})
	t.Run("newPlanPool's database, analyzed", func(t *testing.T) {
		pool := newPlanPool(t)
		exec(t, pool, `ANALYZE`)
		require.Empty(t, failure(assertPlanSteady, pool))
		require.Empty(t, failure(analyzedByTheTest, pool))
		require.NotEmpty(t, failure(neverAnalyzed, pool), "analyzed")
	})
	t.Run("newPool's database", func(t *testing.T) {
		pool := newPool(t)
		got := failure(assertPlanSteady, pool)
		require.Contains(t, got, "agent (autovacuum true")
		require.Contains(t, got, "outbox_event (autovacuum true")
	})
	t.Run("one table's autovacuum on", func(t *testing.T) {
		pool := newPlanPool(t)
		exec(t, pool, `ALTER TABLE agent RESET (autovacuum_enabled)`)
		require.Contains(t, failure(assertPlanSteady, pool), "agent (autovacuum true")
		require.Contains(t, failure(neverAnalyzed, pool), "agent (autovacuum true")
	})
	t.Run("one TOAST table's autovacuum on", func(t *testing.T) {
		pool := newPlanPool(t)
		exec(t, pool, `ALTER TABLE ledger_blob RESET (toast.autovacuum_enabled)`)
		require.Contains(t, failure(assertPlanSteady, pool), "ledger_blob (autovacuum false, toast true/true")
	})
	t.Run("a table created after the database was made", func(t *testing.T) {
		pool := newPlanPool(t)
		exec(t, pool, `CREATE TABLE later (id text PRIMARY KEY)`)
		require.Contains(t, failure(assertPlanSteady, pool), "later (autovacuum true")
	})
	t.Run("one table vacuumed by hand, no allowance", func(t *testing.T) {
		pool := newPlanPool(t)
		s, err := postgres.NewCoordinationStore(ctx, pool)
		require.NoError(t, err)
		chattySession(t, s, "one", 3, 2)
		exec(t, pool, `VACUUM agent`)
		require.Contains(t, failure(assertPlanSteady, pool), "a table vacuumed by hand is the test's own VACUUM")
		require.NotEmpty(t, failure(neverAnalyzed, pool))
	})
	t.Run("the test's own VACUUM at a point", func(t *testing.T) {
		pool := newPlanPool(t)
		s, err := postgres.NewCoordinationStore(ctx, pool)
		require.NoError(t, err)
		chattySession(t, s, "one", 3, 2)
		vacuumAt(t, pool, "session 1 of 2", "agent", "session")
		chattySession(t, s, "two", 3, 2)
		require.Empty(t, failure(assertPlanSteady, pool))
		require.Empty(t, failure(neverAnalyzed, pool))
		require.NotEmpty(t, failure(analyzedByTheTest, pool), "not analyzed")
		var agent planTable
		for _, tb := range planTables(t, pool) {
			if tb.Name == "agent" {
				agent = tb
			}
		}
		require.Equal(t, "session 1 of 2", agent.VacuumedAt)
		require.GreaterOrEqual(t, agent.Reltuples, float64(0), "the VACUUM gave agent its size: %s", agent)
		require.Contains(t, agent.String(), "the test's own VACUUM at session 1 of 2")
		// the allowance excuses that VACUUM alone: an ANALYZE of the table
		// alone is still a mixed state
		exec(t, pool, `ANALYZE agent`)
		require.Contains(t, failure(assertPlanSteady, pool), "no statistics on any table or with every table analyzed")
		require.NotEmpty(t, failure(neverAnalyzed, pool))
		exec(t, pool, `ANALYZE`)
		require.Empty(t, failure(assertPlanSteady, pool))
		require.Empty(t, failure(analyzedByTheTest, pool))
	})
	t.Run("the allowance does not excuse autovacuum", func(t *testing.T) {
		pool := newPlanPool(t)
		vacuumAt(t, pool, "the start", "agent")
		exec(t, pool, `ALTER TABLE agent RESET (autovacuum_enabled)`)
		require.Contains(t, failure(assertPlanSteady, pool), "agent (autovacuum true")
	})
	t.Run("one table analyzed alone", func(t *testing.T) {
		pool := newPlanPool(t)
		s, err := postgres.NewCoordinationStore(ctx, pool)
		require.NoError(t, err)
		chattySession(t, s, "one", 3, 2)
		exec(t, pool, `ANALYZE agent`)
		require.Contains(t, failure(assertPlanSteady, pool), "no statistics on any table or with every table analyzed")
		require.NotEmpty(t, failure(neverAnalyzed, pool))
		require.NotEmpty(t, failure(analyzedByTheTest, pool))
	})
}
