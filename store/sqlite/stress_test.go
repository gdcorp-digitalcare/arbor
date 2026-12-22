//go:build integration

package sqlite_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest/stress"
	"github.com/loaapp/arbor/store/sqlite"
)

// kernelTables are the SQLite store's kernel tables: after a run's
// teardown each must hold no row.
var kernelTables = []string{"session", "session_subject", "agent", "message", "turn_step", "agent_open_turn", "outbox_event", "ledger_event", "binding", "ledger_origin", "actor_ledger", "lifecycle_call", "write_end", "ledger_blob", "partition_erasing"}

// notKernelTables are the tables of the schema the teardown's check does
// not count, each with its reason.
var notKernelTables = map[string]string{
	"ledger_pos": "the ledger's position counter: one row, kept for the life of the file",
}

// sqliteHarness is the store on a file of its own per run (nothing is left
// from a run before). Every table of the schema is counted by the
// teardown's check or named in notKernelTables, or the harness fails, so a
// table added later is checked for rows left.
func sqliteHarness(tb testing.TB) stress.Harness {
	s, err := sqlite.Open(filepath.Join(tb.TempDir(), "arbor.db"))
	require.NoError(tb, err)
	ctx := context.Background()
	rs, err := s.DB().QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	require.NoError(tb, err)
	var schema []string
	for rs.Next() {
		var name string
		require.NoError(tb, rs.Scan(&name))
		schema = append(schema, name)
	}
	require.NoError(tb, rs.Err())
	require.NoError(tb, rs.Close())
	for _, table := range schema {
		if _, ok := notKernelTables[table]; !ok && !slices.Contains(kernelTables, table) {
			tb.Fatalf("table %s of the schema is neither a kernel table (checked for rows left) nor in notKernelTables", table)
		}
	}
	for _, table := range kernelTables {
		require.Contains(tb, schema, table, "a kernel table the schema does not have")
	}
	rows := func(ctx context.Context) (map[string]int, error) {
		out := map[string]int{}
		for _, table := range kernelTables {
			var n int
			if err := s.DB().QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
				return nil, err
			}
			out[table] = n
		}
		return out, nil
	}
	return stress.Harness{Store: s, Rows: rows, Close: func() { _ = s.Close() }}
}

// The kernel under random interleavings (docs/model.md §2 "Stress tests"):
// the sequential, exact mode against the reference model, a file per run,
// at the operations Postgres's runs take (at 80 no seed reached a terminate
// to a closing child with children of its own).
func TestStressSequential(t *testing.T) {
	stress.Sequential(t, "sqlite", sqliteHarness, stress.Budget{Seeds: 4, First: 1, Ops: 150, Shrink: 300, Cover: true, Process: osProcess()})
}

// The fixed seeds and traces (stress.Fixed): each once found a defect,
// run at what reached it.
func TestStressFixed(t *testing.T) {
	stress.Fixed(t, "sqlite", sqliteHarness)
}

// The concurrent mode: two nodes and three clients on one file at once,
// the invariants at quiescence.
func TestStressConcurrent(t *testing.T) {
	stress.Concurrent(t, "sqlite", sqliteHarness, stress.Budget{Seeds: 2, First: 1, Ops: 100, Cover: true, Process: osProcess()})
}

// osProcess is the process the stress harness reads ARBOR_STRESS_* from
// and writes a failing trace into (stress.Process).
func osProcess() stress.Process {
	return stress.Process{Getenv: os.Getenv, ReadFile: os.ReadFile, TempDir: os.TempDir,
		WriteFile: func(path string, b []byte) error {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			return os.WriteFile(path, b, 0o644)
		}}
}

// heldChecks' clauses for a closed actor, shown on this store (K-8): a
// store that renews one is caught, and this one is not reported.
func TestStressRenewalChecks(t *testing.T) {
	stress.RenewalChecks(t, "sqlite", sqliteHarness)
}

// The held-call invariants, shown on this store (K-7): a store that commits
// a hold without its timer, or loses the withdrawal that settles a call, is
// caught, and this one is not reported.
func TestStressHeldCallChecks(t *testing.T) {
	stress.HeldCallChecks(t, "sqlite", sqliteHarness)
}
