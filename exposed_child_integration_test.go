//go:build integration

package arbor_test

import (
	"testing"
	"time"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
)

// An exposed child speaks to the clients (exposed_child_test.go) on the
// real stores: embedded Postgres for coordination and Redis (miniredis)
// for the Gateway's stream.
func TestAnExposedChildSpeaksToTheClientsOnPostgres(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	coord := integtest.NewCoordinationStore(t, pgAdminURL)
	eph, _ := integtest.NewEphemeralStore(t, start)
	runExposedChild(t, arbortest.New(t, arbortest.WithStart(start),
		arbortest.WithArborOptions(arbor.WithStores(coord, eph, memory.NewArtifactStore(), nil))))
}
