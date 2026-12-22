//go:build integration

package streams_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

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

// The plan helpers (store/plantest, which store/postgres shares) by the
// names this package's tests call them: newPlanPool and pumpSeed on this
// package's server (adminURL).

func newPlanPool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	return plantest.NewPlanPool(t, adminURL)
}

func pumpSeed(t *testing.T, vacuum ...seedVacuum) (*pgxpool.Pool, *postgres.CoordinationStore, int) {
	t.Helper()
	return plantest.PumpSeed(t, adminURL, vacuum...)
}

type (
	probeVariant = plantest.ProbeVariant
	seedVacuum   = plantest.SeedVacuum
	planTable    = plantest.PlanTable
)

const (
	keptCalls        = plantest.KeptCalls
	prevLookupMarker = plantest.PrevLookupMarker
	prevSearchMarker = plantest.PrevSearchMarker
)

var (
	probeVariants     = plantest.ProbeVariants
	planRowsRe        = plantest.PlanRowsRe
	vacuumAt          = plantest.VacuumAt
	planTables        = plantest.PlanTables
	assertPlanSteady  = plantest.AssertPlanSteady
	neverAnalyzed     = plantest.NeverAnalyzed
	analyzedByTheTest = plantest.AnalyzedByTheTest
	chattySession     = plantest.ChattySession
	pageScan          = plantest.PageScan
	removedByFilter   = plantest.RemovedByFilter
	marker            = plantest.Marker
	sweepProbeTables  = plantest.SweepProbeTables()
)
