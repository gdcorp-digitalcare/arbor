//go:build integration

package arbor_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
)

// A node on a real Postgres reads its store's account once it runs (its
// service's first read, never in the boot): a table of its schema with autovacuum disabled by storage parameter is
// store_autovacuum_off on the reflection and /healthz, named.
func TestStoreMaintenance_ARealPostgresOnItsFirstRead(t *testing.T) {
	ctx := context.Background()
	pool := integtest.NewPool(t, pgAdminURL)
	_, err := pool.Exec(ctx, `CREATE TABLE maint_kept (id int) WITH (autovacuum_enabled = false)`)
	require.NoError(t, err)
	coord, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	n := arbortest.New(t, arbortest.WithFakeTimers(), arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
	// the service's first read, made when the node runs: its next wait is
	// armed once the read is done
	require.True(t, n.Timers.Await(1, 20*time.Second))

	ws := storeWarnings(t, n)
	require.Len(t, ws, 1, "%v", ws)
	assert.Equal(t, domain.WarningStoreAutovacuumOff, ws[0].Code)
	assert.Contains(t, ws[0].Reason, "Autovacuum is disabled on 1 table by storage parameter: maint_kept.")
}
