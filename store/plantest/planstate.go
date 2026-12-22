// Package plantest is test support for the Postgres store's plan tests,
// imported by tests alone: the state a plan is made in (NewPlanPool, a
// database autovacuum cannot reach, and the assertions on it), the seeds
// and the readings of a plan that the tests of two packages share. Those
// packages are store/postgres (the young-plan survey and the plan tests
// that need the store's test-only exports, export_test.go) and
// store/postgres/plans and store/postgres/plans/streams (every other plan
// test, the stream reads' in the second), split so that no integration
// package runs near the per-package timeout; the helpers are here once so
// none copies them.
package plantest

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/integtest"
)

// The state a plan test makes its plans in. A plan is the planner's choice
// by cost, and the cost reads each table's size and statistics as they
// are when the plan is made: a vacuum of one table the statement reads,
// partway through a seed, changes that table's size and can change the
// plan (2026-11-13: autovacuum reached the agent table during the
// sweeper's plan test on CI, run 43516399289, leaving it 6 pages where the
// seed alone makes 8, and the sweeper's kept plan changed shape; the test
// had turned autovacuum off on the outbox alone and asserted the outbox
// alone had no statistics; docs/read-write.md §4.6, docs/tasks.md). So a
// plan test's database is made by NewPlanPool, which turns autovacuum off
// on every ordinary table of the schema (and its TOAST table) before the
// first row is written, and every helper that makes a plan
// (explainedCalls, and so procedurePlans; explainWith; explain;
// functionCalls) asserts at that moment, with AssertPlanSteady, that
// autovacuum is still off on every table of the schema, that no automatic
// vacuum or analyze ever ran on one, and that the statistics are one of
// the two states a test sets: none on any table, or every table analyzed
// by the test's own ANALYZE. The tables are read from the catalog each
// time, so a table added to the schema later is held the same way, and a
// table created after the database was made fails the assertion.
//
// This steadies the tests; it does not cure the statement whose plan
// depends on a table's size (docs/tasks.md).
//
// A test that probes a plan with a table's size changed partway through
// its seed (the sweeper's read, store/postgres/plans/sweep_plan_test.go)
// runs its own VACUUM of that table at a named point of the seed through
// VacuumAt, which records the vacuum on the table itself (its comment,
// vacuumMark and the point).
// That is the one allowance the helpers make: a table so marked may have
// been vacuumed by hand and so have a size (reltuples) with no statistics
// (VACUUM writes no row of pg_stats), and counts as a table with no
// statistics until the test's own ANALYZE; a vacuum by hand of a table not
// so marked, and any automatic run, fail as before.

// vacuumMark begins the comment VacuumAt puts on a table it vacuumed.
const vacuumMark = "plan test: the test's own VACUUM at "

// VacuumAt is the test's own VACUUM of each table at point (a moment of a
// seed, named: "session 91 of 121"), recorded on the table as the
// allowance AssertPlanSteady makes for it.
func VacuumAt(t testing.TB, pool *pgxpool.Pool, point string, tables ...string) {
	t.Helper()
	ctx := context.Background()
	for _, tb := range tables {
		name := pgx.Identifier{tb}.Sanitize()
		_, err := pool.Exec(ctx, `VACUUM `+name)
		require.NoError(t, err, "VACUUM %s", tb)
		_, err = pool.Exec(ctx, fmt.Sprintf(`COMMENT ON TABLE %s IS '%s'`, name, strings.ReplaceAll(vacuumMark+point, "'", "''")))
		require.NoError(t, err, "the allowance on %s", tb)
	}
}

// NewPlanPool is a fresh, migrated database on the server at adminURL
// for a plan test, autovacuum off on every ordinary table of its schema
// (and their TOAST tables) before any row is written.
func NewPlanPool(t testing.TB, adminURL string) *pgxpool.Pool {
	t.Helper()
	pool := integtest.NewPool(t, adminURL)
	holdAutovacuumOff(t, pool)
	return pool
}

// holdAutovacuumOff turns autovacuum off on every ordinary table of
// pool's schema, and on its TOAST table where it has one.
func holdAutovacuumOff(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	tables := PlanTables(t, pool)
	require.NotEmpty(t, tables, "the schema's tables")
	for _, tb := range tables {
		opts := "autovacuum_enabled = false"
		if tb.HasToast {
			opts += ", toast.autovacuum_enabled = false"
		}
		_, err := pool.Exec(ctx, fmt.Sprintf(`ALTER TABLE %s SET (%s)`, pgx.Identifier{tb.Name}.Sanitize(), opts))
		require.NoError(t, err, "autovacuum off on %s", tb.Name)
	}
}

// PlanTable is one ordinary table of the schema as the planner finds it.
type PlanTable struct {
	Name string
	// Autovacuum and ToastAutovacuum are whether autovacuum may reach the
	// table and its TOAST table (HasToast)
	Autovacuum, ToastAutovacuum, HasToast bool
	Reltuples                             float64
	// Stats is the table's rows in pg_stats
	Stats int
	// AutoRuns is the automatic vacuums and analyzes it had, AutoAt
	// whether pg_stat_user_tables records the time of one; ManualRuns the
	// vacuums and analyzes run by hand, of them Vacuums the vacuums
	AutoRuns, ManualRuns, Vacuums int64
	AutoAt                        bool
	// VacuumedAt is the point of the test's own VACUUM of the table
	// (VacuumAt), "" for none
	VacuumedAt string
}

func (p PlanTable) String() string {
	s := fmt.Sprintf("%s (autovacuum %v, toast %v/%v, reltuples %v, pg_stats rows %d, automatic runs %d at %v, by hand %d, vacuums %d",
		p.Name, p.Autovacuum, p.HasToast, p.ToastAutovacuum, p.Reltuples, p.Stats, p.AutoRuns, p.AutoAt, p.ManualRuns, p.Vacuums)
	if p.VacuumedAt != "" {
		s += ", the test's own VACUUM at " + p.VacuumedAt
	}
	return s + ")"
}

// noStatistics says the table has no statistics: never analyzed, its
// size unknown (reltuples -1) or known only from the test's own VACUUM
// (VacuumAt).
func (p PlanTable) noStatistics() bool {
	if p.Stats > 0 {
		return false
	}
	return p.Reltuples < 0 || (p.VacuumedAt != "" && p.ManualRuns == p.Vacuums)
}

// PlanTables is every ordinary table of pool's schema, read now.
func PlanTables(t require.TestingT, pool *pgxpool.Pool) []PlanTable {
	if h, ok := t.(interface{ Helper() }); ok {
		h.Helper()
	}
	rows, err := pool.Query(context.Background(), `
		SELECT c.relname,
		       NOT coalesce('autovacuum_enabled=false' = ANY (c.reloptions), false),
		       c.reltoastrelid <> 0,
		       c.reltoastrelid <> 0 AND NOT coalesce('autovacuum_enabled=false' = ANY (tc.reloptions), false),
		       c.Reltuples,
		       (SELECT count(*) FROM pg_stats s WHERE s.schemaname = n.nspname AND s.tablename = c.relname),
		       coalesce(st.autovacuum_count + st.autoanalyze_count, 0),
		       coalesce(st.vacuum_count + st.analyze_count, 0),
		       coalesce(st.vacuum_count, 0),
		       st.last_autovacuum IS NOT NULL OR st.last_autoanalyze IS NOT NULL,
		       CASE WHEN starts_with(coalesce(obj_description(c.oid, 'pg_class'), ''), $1)
		            THEN substr(obj_description(c.oid, 'pg_class'), length($1) + 1) ELSE '' END
		  FROM pg_class c
		  JOIN pg_namespace n ON n.oid = c.relnamespace
		  LEFT JOIN pg_class tc ON tc.oid = c.reltoastrelid
		  LEFT JOIN pg_stat_user_tables st ON st.relid = c.oid
		 WHERE n.nspname = current_schema() AND c.relkind = 'r'
		 ORDER BY c.relname`, vacuumMark)
	require.NoError(t, err)
	defer rows.Close()
	var out []PlanTable
	for rows.Next() {
		var p PlanTable
		require.NoError(t, rows.Scan(&p.Name, &p.Autovacuum, &p.HasToast, &p.ToastAutovacuum, &p.Reltuples, &p.Stats, &p.AutoRuns, &p.ManualRuns,
			&p.Vacuums, &p.AutoAt, &p.VacuumedAt))
		out = append(out, p)
	}
	require.NoError(t, rows.Err())
	return out
}

// schemaStats is the rows pg_stats holds for any relation of the schema
// (a table's columns, an expression index's).
func schemaStats(t require.TestingT, pool *pgxpool.Pool) int {
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_stats WHERE schemaname = current_schema()`).Scan(&n))
	return n
}

// AssertPlanSteady asserts the state a plan is made in (the doc above):
// autovacuum off on every table of the schema and its TOAST table, no
// automatic vacuum or analyze ever run on one, and the statistics either
// absent from every table or present on every table.
func AssertPlanSteady(t require.TestingT, pool *pgxpool.Pool) {
	if h, ok := t.(interface{ Helper() }); ok {
		h.Helper()
	}
	tables := PlanTables(t, pool)
	require.NotEmpty(t, tables, "the schema's tables")
	var reached, vacuumed, none, analyzed []string
	for _, tb := range tables {
		if tb.Autovacuum || tb.ToastAutovacuum || tb.AutoRuns > 0 || tb.AutoAt {
			reached = append(reached, tb.String())
		}
		if tb.Vacuums > 0 && tb.VacuumedAt == "" {
			vacuumed = append(vacuumed, tb.String())
		}
		if tb.noStatistics() {
			none = append(none, tb.Name)
		} else {
			analyzed = append(analyzed, tb.Name)
		}
	}
	require.Empty(t, reached, "a plan is made with autovacuum off on every table since before the seed (NewPlanPool) and no automatic vacuum or analyze run: %s",
		strings.Join(reached, "; "))
	require.Empty(t, vacuumed, "a table vacuumed by hand is the test's own VACUUM, recorded at its point (VacuumAt): %s", strings.Join(vacuumed, "; "))
	if len(none) > 0 && len(analyzed) > 0 {
		var all []string
		for _, tb := range tables {
			all = append(all, tb.String())
		}
		require.Fail(t, "a plan is made with no statistics on any table or with every table analyzed by the test",
			"no statistics on %v, statistics on %v: %s", none, analyzed, strings.Join(all, "; "))
	}
	if len(analyzed) > 0 {
		for _, tb := range tables {
			require.GreaterOrEqual(t, tb.Reltuples, float64(0), "every table analyzed: %s", tb)
		}
	} else {
		require.Zero(t, schemaStats(t, pool), "no statistics in pg_stats for any relation of the schema")
	}
}

// NeverAnalyzed asserts the database has no statistics: no table of the
// schema analyzed or vacuumed, by hand or by autovacuum (reltuples -1, no
// row in pg_stats for any relation of the schema, no vacuum or analyze
// recorded in pg_stat_user_tables), autovacuum off on every table; but a
// table the test vacuumed itself (VacuumAt), which has its size from that
// VACUUM and no statistics, and no analyze.
func NeverAnalyzed(t require.TestingT, pool *pgxpool.Pool) {
	if h, ok := t.(interface{ Helper() }); ok {
		h.Helper()
	}
	AssertPlanSteady(t, pool)
	for _, tb := range PlanTables(t, pool) {
		if tb.VacuumedAt != "" {
			require.Zero(t, tb.Stats, "%s has no statistics: %s", tb.Name, tb)
			require.Equal(t, tb.Vacuums, tb.ManualRuns, "%s was vacuumed by the test and never analyzed: %s", tb.Name, tb)
			require.Positive(t, tb.Vacuums, "%s: the test's own VACUUM recorded: %s", tb.Name, tb)
			continue
		}
		require.Equal(t, float64(-1), tb.Reltuples, "%s has never been analyzed: %s", tb.Name, tb)
		require.Zero(t, tb.Stats, "%s has no statistics: %s", tb.Name, tb)
		require.Zero(t, tb.ManualRuns, "%s was never vacuumed or analyzed by hand: %s", tb.Name, tb)
	}
	require.Zero(t, schemaStats(t, pool), "no statistics in pg_stats for any relation of the schema")
}

// AnalyzedByTheTest asserts every table of the schema was analyzed, by
// the test's own ANALYZE (autovacuum off and never run on any).
func AnalyzedByTheTest(t require.TestingT, pool *pgxpool.Pool) {
	if h, ok := t.(interface{ Helper() }); ok {
		h.Helper()
	}
	AssertPlanSteady(t, pool)
	for _, tb := range PlanTables(t, pool) {
		require.GreaterOrEqual(t, tb.Reltuples, float64(0), "%s analyzed by the test's ANALYZE: %s", tb.Name, tb)
		require.Positive(t, tb.ManualRuns, "%s analyzed by hand: %s", tb.Name, tb)
	}
}
