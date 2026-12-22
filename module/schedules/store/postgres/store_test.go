//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/schedules"
	"github.com/loaapp/arbor/module/schedules/store/postgres"
	"github.com/loaapp/arbor/module/schedules/storetest"
	"github.com/loaapp/arbor/store/integtest"
)

var adminURL string

// TestMain boots one Postgres for the package on a free port (an embedded
// Postgres 17, or the server ARBOR_TEST_POSTGRES_URL names).
func TestMain(m *testing.M) {
	integtest.RunWithPostgres(m, func(url string) { adminURL = url })
}

// newPool is a fresh database with the kernel's schema, as a node's would
// be, dropped when the test ends.
func newPool(t *testing.T) *pgxpool.Pool { return integtest.NewPool(t, adminURL) }

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) schedules.Store {
		s, err := postgres.New(context.Background(), newPool(t))
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(t *testing.T) (schedules.Store, func()) {
		pool := newPool(t)
		s, err := postgres.New(context.Background(), pool)
		require.NoError(t, err)
		return s, pool.Close
	})
}

func TestNew_Idempotent(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	_, err = s.Arm(ctx, "brief", "morning", "every 5m", storetest.T0, storetest.T0)
	require.NoError(t, err)

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = postgres.New(ctx, pool)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err, "migrating an already migrated database, concurrently")
	}
	rs, err := s.Runs(ctx, "brief")
	require.NoError(t, err)
	assert.Len(t, rs, 1, "and it keeps what is there")
}
