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

	mem "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/memory/store/postgres"
	"github.com/loaapp/arbor/module/memory/storetest"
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
	storetest.Run(t, func(t *testing.T) mem.Store {
		s, err := postgres.New(context.Background(), newPool(t))
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(t *testing.T) (mem.Store, func()) {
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
	ref := mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "k"}
	_, err = s.Put(ctx, mem.Write{Ref: ref, Text: "kept", Call: mem.Call{App: "app", Session: "s1", By: "a1", ID: "c1", At: storetest.T0}})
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
	n, ok, err := s.Get(ctx, ref)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "kept", n.Text, "and it keeps what is there")
}

// Concurrent puts on one note each version it once; concurrent repeats of
// one call apply it once and all return its result.
func TestConcurrentPuts(t *testing.T) {
	ctx := context.Background()
	s, err := postgres.New(ctx, newPool(t))
	require.NoError(t, err)
	ref := mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "k"}

	const n = 16
	var wg sync.WaitGroup
	results := make([]mem.Result, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = s.Put(ctx, mem.Write{Ref: ref, Text: fmt.Sprint("text ", i),
				Call: mem.Call{App: "app", Session: "s1", By: "a1", ID: fmt.Sprint("c", i), At: storetest.T0}})
		}()
	}
	wg.Wait()
	seen := map[int64]bool{}
	for i := range n {
		require.NoError(t, errs[i])
		assert.False(t, seen[results[i].Version], "version %d twice", results[i].Version)
		seen[results[i].Version] = true
	}
	note, ok, err := s.Get(ctx, ref)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, int64(n), note.Version)

	same := mem.Call{App: "app", Session: "s1", By: "a1", ID: "once", At: storetest.T0}
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = s.Put(ctx, mem.Write{Ref: ref, Text: fmt.Sprint("once ", i), Call: same})
		}()
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, results[0], results[i], "every repeat returns the first result")
	}
	note, _, err = s.Get(ctx, ref)
	require.NoError(t, err)
	assert.Equal(t, int64(n+1), note.Version, "the call applied once")
}
