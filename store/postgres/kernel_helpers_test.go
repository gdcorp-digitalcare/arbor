//go:build integration

package postgres_test

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The kernel's invariants and readings this package shares with
// store/postgres/races and store/postgres/plans/ledger (store/plantest's),
// by the names this package's tests call them.

var (
	kernelTables                = plantest.KernelTables()
	osProcess                   = plantest.OSProcess
	prevInvariant               = plantest.PrevInvariant
	requirePrevInvariantAfter   = plantest.RequirePrevInvariantAfter
	danglingBlobs               = plantest.DanglingBlobs
	requireNoDanglingBlobsAfter = plantest.RequireNoDanglingBlobsAfter
	requireSessionHeadsAfter    = plantest.RequireSessionHeadsAfter
	requireLedgerPagesAfter     = plantest.RequireLedgerPagesAfter
	requireSessionColumnsAfter  = plantest.RequireSessionColumnsAfter
)

// blobInvariantStore is plantest.BlobInvariantStore under this package's
// field names: the blob invariant checked after every commit that succeeded.
type blobInvariantStore struct {
	*postgres.CoordinationStore
	pool *pgxpool.Pool
}

func (s blobInvariantStore) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	return plantest.BlobInvariantStore{CoordinationStore: s.CoordinationStore, Pool: s.pool}.CommitStep(ctx, c, now)
}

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
