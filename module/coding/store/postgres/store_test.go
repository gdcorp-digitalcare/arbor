//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/store/postgres"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/store/integtest"
)

var adminURL string

// TestMain boots one Postgres for the package on a free port (an embedded
// Postgres 17, or the server ARBOR_TEST_POSTGRES_URL names).
func TestMain(m *testing.M) {
	integtest.RunWithPostgres(m, func(url string) { adminURL = url })
}

func newPool(t *testing.T) *pgxpool.Pool { return integtest.NewPool(t, adminURL) }

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) coding.Store {
		s, err := postgres.New(context.Background(), newPool(t))
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(t *testing.T) (coding.Store, func()) {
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
	_, _, err = s.Create(ctx, storetest.Sample("s1.a", "s1"))
	require.NoError(t, err)
	require.NoError(t, s.RememberApproval(ctx, "s1", "k", "ops", storetest.T0))
	require.NoError(t, s.AddWait(ctx, storetest.SampleWait("w1", "s1.a", "s1")))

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
	ws, err := s.List(ctx, "s1")
	require.NoError(t, err)
	assert.Len(t, ws, 1, "and it keeps what is there")
	_, ok, err := s.Approval(ctx, "s1", "k")
	require.NoError(t, err)
	assert.True(t, ok)
	waits, err := s.ListWaits(ctx, "s1.a")
	require.NoError(t, err)
	assert.Len(t, waits, 1)
}
