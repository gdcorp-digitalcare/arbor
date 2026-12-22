//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/artifacts/store/postgres"
	"github.com/loaapp/arbor/module/artifacts/storetest"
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
	storetest.Run(t, func(t *testing.T) artifacts.Store {
		s, err := postgres.New(context.Background(), newPool(t))
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(t *testing.T) (artifacts.Store, func()) {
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
	id := artifacts.ID{App: "rpg", Scope: "app", Kind: "rulebook", Name: "core"}
	_, _, err = s.Put(ctx, artifacts.Version{ID: id, Ref: "kept", CreatedBy: "a1", CreatedAt: storetest.T0}, nil)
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
	v, err := s.Get(ctx, id, 0)
	require.NoError(t, err)
	assert.Equal(t, "kept", v.Ref, "and it keeps what is there")
}

// Many writers of one instance, each with its own call id, take distinct
// consecutive versions: the per-instance lock, not luck.
func TestConcurrentCalls(t *testing.T) {
	ctx := context.Background()
	s, err := postgres.New(ctx, newPool(t))
	require.NoError(t, err)
	id := artifacts.ID{App: "rpg", Scope: "session:s1", Kind: "sheet", Name: "ana"}
	const n = 16
	var wg sync.WaitGroup
	got := make([]int, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, _, err := s.Put(ctx, artifacts.Version{ID: id, Ref: fmt.Sprint("r", i), CreatedBy: "a1", CallID: fmt.Sprint("c", i), CreatedAt: storetest.T0}, nil)
			got[i], errs[i] = v.Version, err
		}()
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
	}
	assert.ElementsMatch(t, func() []int {
		want := make([]int, n)
		for i := range want {
			want[i] = i + 1
		}
		return want
	}(), got)
}
