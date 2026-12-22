//go:build integration

package races_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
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

// The kernel's invariants this package shares with store/postgres
// (store/plantest's), by the names this package's tests call them.

var (
	kernelTables = plantest.KernelTables()
	osProcess    = plantest.OSProcess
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

// prevInvariantStore is plantest.PrevInvariantStore under this package's
// field names: the prev invariant asserted before every StreamBacklog.
type prevInvariantStore struct {
	domain.CoordinationStore
	pool *pgxpool.Pool
}

func (s prevInvariantStore) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	return plantest.PrevInvariantStore{CoordinationStore: s.CoordinationStore, Pool: s.pool}.StreamBacklog(ctx, q)
}
