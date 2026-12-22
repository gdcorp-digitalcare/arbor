//go:build integration

package runtime

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// Level 2 of the stress test on Postgres (stress_test.go): two Nodes on
// one database, real NOTIFYs between them, the Redis ephemeral store on a
// miniredis. Postgres has no fault hooks: the faults are the nodes'
// (stopped mid-turn, failing and panicking behaviors, leases lapsing).
func TestStressTwoNodesPostgres(t *testing.T) {
	for i := 0; i < stressSeeds(2); i++ {
		seed := int64(i + 1)
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			coord, err := postgres.NewCoordinationStore(context.Background(), integtest.NewPool(t, pgAdminURL))
			require.NoError(t, err)
			eph, _ := integtest.NewEphemeralStore(t, t0)
			runNodeStress(t, coord, nil, eph, eph, seed, 100)
		})
	}
}
