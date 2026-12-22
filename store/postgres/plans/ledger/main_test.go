//go:build integration

package ledger_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/plantest"
)

// adminURL points at a maintenance database on this package's own test
// server; each test's database is created from it.
var adminURL string

// TestMain boots one Postgres for the package (integtest.StartPostgres: the
// server named by ARBOR_TEST_POSTGRES_URL, or an embedded Postgres 17 of
// its own, on a port and under a runtime directory of its own).
func TestMain(m *testing.M) {
	integtest.RunWithPostgres(m, func(url string) { adminURL = url })
}

// newPool creates a fresh database, migrates it from the embedded SQL, and
// drops it when the test ends.
func newPool(t *testing.T) *pgxpool.Pool { return integtest.NewPool(t, adminURL) }

// newPlanPool is store/plantest's plan pool on this package's server.
func newPlanPool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	return plantest.NewPlanPool(t, adminURL)
}

// The kernel's readings this package shares with store/postgres
// (store/plantest's), by the names this package's tests call them.

const (
	ledgerSinceRowsReference = plantest.LedgerSinceRowsReference
	rowsColumns              = plantest.RowsColumns
)

var (
	analyzedByTheTest  = plantest.AnalyzedByTheTest
	sessionHeadsDiffer = plantest.SessionHeadsDiffer
)

// textScan is plantest.TextScan under this package's field names.
type textScan struct {
	nodeType, relation, line string
	rows, loops, removed     float64
}

// readRows is the rows the node read over all its loops.
func (n textScan) readRows() float64 {
	return plantest.TextScan{Rows: n.rows, Loops: n.loops, Removed: n.removed}.ReadRows()
}

// textScans is plantest.TextScans, each node under this package's names.
func textScans(plan string) ([]textScan, int) {
	scans, returned := plantest.TextScans(plan)
	out := make([]textScan, len(scans))
	for i, n := range scans {
		out[i] = textScan{nodeType: n.NodeType, relation: n.Relation, line: n.Line, rows: n.Rows, loops: n.Loops, removed: n.Removed}
	}
	return out, returned
}
