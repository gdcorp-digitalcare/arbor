//go:build integration

package chaos_test

import (
	"testing"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/localfs"
	"github.com/loaapp/arbor/store/memory"
)

// The chaos decorator's contract (chaos_contract_test.go) on Postgres
// (embedded, a fresh database) and Redis (a miniredis): the same faults at
// the same calls as on the memory stores and SQLite, and the kernel's and
// the ephemeral store's suites unchanged through it.
func TestChaosContract_Postgres(t *testing.T) {
	runChaosContract(t, func(t *testing.T) arbor.Stores {
		eph, _ := integtest.NewEphemeralStore(t, chaosT0)
		a, err := localfs.NewArtifactStore(t.TempDir(), memory.NewIDGen("tmp"))
		if err != nil {
			t.Fatal(err)
		}
		return arbor.Stores{Coord: integtest.NewCoordinationStore(t, pgAdminURL), Ephemeral: eph, Artifacts: a}
	})
}

func TestChaosIsANoOpForOtherSessions_Postgres(t *testing.T) {
	coordtest.Run(t, func(t *testing.T) domain.CoordinationStore {
		return chaosOver(arbor.Stores{Coord: integtest.NewCoordinationStore(t, pgAdminURL)}).Coord
	})
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		eph, _ := integtest.NewEphemeralStore(t, ephemeraltest.T0())
		return chaosOver(arbor.Stores{Ephemeral: eph}).Ephemeral
	})
}
