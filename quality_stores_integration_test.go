//go:build integration

package arbor_test

import (
	"testing"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/store/integtest"
)

// H16: a run end to end on Postgres (embedded, a fresh database) and Redis
// (a miniredis), the evals tables beside the kernel's.
func TestARunOnPostgres(t *testing.T) {
	coord := integtest.NewCoordinationStore(t, pgAdminURL)
	eph, _ := integtest.NewEphemeralStore(t, arbortest.Start)
	runARunOnItsStores(t, coord, eph, arbortest.WithStart(arbortest.Start))
}
