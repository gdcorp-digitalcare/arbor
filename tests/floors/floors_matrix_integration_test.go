//go:build integration

package floors_test

import (
	"testing"
	"time"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
)

// The floors matrix (floors_matrix_test.go) on the real stores: embedded
// Postgres for coordination (the catalog, the directory and the modules'
// stores follow it) and Redis (miniredis) for the ephemeral store. The
// same cells on every store tell a store difference from an edge bug.
func TestFloorsMatrixOnPostgres(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	coord := integtest.NewCoordinationStore(t, pgAdminURL)
	eph, _ := integtest.NewEphemeralStore(t, start)
	opts := append(floorsMatrixOptions(),
		arbortest.WithStart(start),
		arbortest.WithArborOptions(arbor.WithStores(coord, eph, memory.NewArtifactStore(), nil)))
	runFloorsMatrix(t, arbortest.New(t, opts...), false)
}
