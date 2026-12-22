//go:build integration

package races_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest/stress"
	"github.com/loaapp/arbor/store/postgres"
)

// notKernelTables are the tables of the schema a run neither empties nor
// counts, each with its reason. Empty: every table the migration creates is
// a kernel table.
var notKernelTables = map[string]string{}

// stressHarness is the store over one database, emptied (and its ledger
// sequence restarted) for each run: a fresh database per run would cost
// more than the run. Every table of the schema is emptied or named in
// notKernelTables, or the harness fails: a run that inherits rows from
// the one before fails at its first operation, and a shrink of a failure
// then never matches it (lifecycle_call, once left out, kept the owed
// calls of every run before).
func stressHarness(t *testing.T) stress.Factory {
	pool := newPool(t)
	ctx := context.Background()
	_, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	rows, err := pool.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = current_schema() ORDER BY tablename`)
	require.NoError(t, err)
	schema, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	for _, table := range schema {
		if _, ok := notKernelTables[table]; !ok && !slices.Contains(kernelTables, table) {
			t.Fatalf("table %s of the schema is neither a kernel table (emptied for each run) nor in notKernelTables", table)
		}
	}
	for _, table := range kernelTables {
		require.Contains(t, schema, table, "a kernel table the schema does not have")
	}
	truncate := `TRUNCATE ` + strings.Join(kernelTables, ", ") + ` RESTART IDENTITY`
	return func(tb testing.TB) stress.Harness {
		ctx := context.Background()
		_, err := pool.Exec(ctx, truncate)
		require.NoError(tb, err)
		_, err = pool.Exec(ctx, `ALTER SEQUENCE ledger_pos RESTART`)
		require.NoError(tb, err)
		s, err := postgres.NewCoordinationStore(ctx, pool)
		require.NoError(tb, err)
		return stress.Harness{Store: prevInvariantStore{CoordinationStore: blobInvariantStore{CoordinationStore: s, pool: pool}, pool: pool}, Rows: tableRows(pool)}
	}
}

func tableRows(pool *pgxpool.Pool) func(context.Context) (map[string]int, error) {
	return func(ctx context.Context) (map[string]int, error) {
		out := map[string]int{}
		for _, table := range kernelTables {
			var n int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
				return nil, err
			}
			out[table] = n
		}
		return out, nil
	}
}

// The kernel under random interleavings (docs/model.md §2 "Stress tests"):
// the sequential, exact mode against the reference model.
func TestStressSequential(t *testing.T) {
	stress.Sequential(t, "postgres", stressHarness(t), stress.Budget{Seeds: 8, First: 1, Ops: 150, Shrink: 200, Cover: true, Process: osProcess()})
}

// The fixed seeds and traces (stress.Fixed): each once found a defect,
// run at what reached it.
func TestStressFixed(t *testing.T) {
	stress.Fixed(t, "postgres", stressHarness(t))
}

// The concurrent mode: two nodes and three clients on one database at
// once, the invariants at quiescence.
func TestStressConcurrent(t *testing.T) {
	stress.Concurrent(t, "postgres", stressHarness(t), stress.Budget{Seeds: 10, First: 1, Ops: 120, Cover: true, Process: osProcess()})
}

// heldChecks' clauses for a closed actor, shown on this store (K-8): a
// store that renews one is caught, and this one is not reported.
func TestStressRenewalChecks(t *testing.T) {
	stress.RenewalChecks(t, "postgres", stressHarness(t))
}

// The held-call invariants, shown on this store (K-7): a store that commits
// a hold without its timer, or loses the withdrawal that settles a call, is
// caught, and this one is not reported.
func TestStressHeldCallChecks(t *testing.T) {
	stress.HeldCallChecks(t, "postgres", stressHarness(t))
}
