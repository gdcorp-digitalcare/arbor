//go:build integration

package postgres_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The plan helpers (store/plantest, which store/postgres/plans shares) by
// the names this package's tests call them: newPlanPool and pumpSeed on
// this package's server (adminURL).

func newPlanPool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	return plantest.NewPlanPool(t, adminURL)
}

func pumpSeed(t *testing.T, vacuum ...seedVacuum) (*pgxpool.Pool, *postgres.CoordinationStore, int) {
	t.Helper()
	return plantest.PumpSeed(t, adminURL, vacuum...)
}

type seedVacuum = plantest.SeedVacuum

const keptCalls = plantest.KeptCalls

var (
	vacuumAt          = plantest.VacuumAt
	planTables        = plantest.PlanTables
	assertPlanSteady  = plantest.AssertPlanSteady
	neverAnalyzed     = plantest.NeverAnalyzed
	analyzedByTheTest = plantest.AnalyzedByTheTest
	pageScan          = plantest.PageScan
	marker            = plantest.Marker
	queryText         = plantest.QueryText
	planLineRe        = plantest.PlanLineRe
	sweepProbeTables  = plantest.SweepProbeTables()
)
