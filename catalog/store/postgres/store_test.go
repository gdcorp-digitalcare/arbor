//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/catalogtest"
	"github.com/loaapp/arbor/catalog/store/postgres"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/tunablestest"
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

func newStore(t *testing.T) *postgres.Store {
	t.Helper()
	s, err := postgres.New(context.Background(), newPool(t))
	require.NoError(t, err)
	return s
}

func TestContract(t *testing.T) {
	catalogtest.Run(t, func(t *testing.T) catalog.Store { return newStore(t) })
}

func TestDown(t *testing.T) {
	catalogtest.RunDown(t, func(t *testing.T) (catalog.Store, func()) {
		pool := newPool(t)
		s, err := postgres.New(context.Background(), pool)
		require.NoError(t, err)
		return s, pool.Close
	})
}

func TestProgrammingError(t *testing.T) {
	catalogtest.RunProgrammingError(t, func(t *testing.T) (catalog.Store, func(t *testing.T)) {
		pool := newPool(t)
		s, err := postgres.New(context.Background(), pool)
		require.NoError(t, err)
		return s, func(t *testing.T) {
			// infinity is a timestamptz the store's Scan into time.Time refuses
			_, err := pool.Exec(context.Background(), `UPDATE catalog_tunable SET updated_at = 'infinity'`)
			require.NoError(t, err)
		}
	})
}

// A backend terminated under the pool (an administrator's shutdown, SQLSTATE
// 57P01) is the server going away: the call could not be carried, so it is
// unavailable and retryable (it was internal before storeerr).
func TestBackendTerminatedIsUnavailable(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	_, err = s.ListTunables(ctx)
	require.NoError(t, err)
	admin, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	require.NoError(t, err)
	defer admin.Close(ctx)
	_, err = admin.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`)
	require.NoError(t, err)

	_, err = s.ListTunables(ctx)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
}

type clock struct{ now time.Time }

func (c clock) Now() time.Time { return c.now }

func TestTunablesContract(t *testing.T) {
	tunablestest.Run(t, func(t *testing.T, seed map[string]string) domain.Tunables {
		s := newStore(t)
		for k, v := range seed {
			require.NoError(t, s.PutTunable(context.Background(), k, domain.TunableValue{Value: v, UpdatedAt: tunablestest.T0()}))
		}
		return catalog.Tunables(s, clock{tunablestest.T0()})
	})
}

func TestNew_Idempotent(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	rev := catalogtest.Publish(t, s, "care", []byte(`{"app":"care"}`), []byte("js"))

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
	got, err := s.GetRevision(ctx, "care", rev.Number)
	require.NoError(t, err)
	assert.Equal(t, rev.ReleaseVersion, got.ReleaseVersion, "and it keeps what is there")
}

// Concurrent puts of one app's settings take each version once.
func TestConcurrentSettingsAndPrompts(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	const n = 12
	var wg sync.WaitGroup
	versions := make([]int, n)
	pv := make([]int, n)
	errs := make([]error, 2*n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var set catalog.SettingsDoc
			set, errs[i] = s.PutAppSettingsDoc(ctx, catalog.SettingsDoc{App: "care", Kind: catalog.SettingsOverrides, Doc: []byte(`{}`), UpdatedAt: catalogtest.T0})
			versions[i] = set.Version
			var p catalog.Prompt
			p, _, errs[n+i] = s.PutPrompt(ctx, catalog.Prompt{App: "care", ID: "intro", Text: string(rune('a' + i)), CreatedAt: catalogtest.T0})
			pv[i] = p.Version
		}()
	}
	wg.Wait()
	seen, pseen := map[int]bool{}, map[int]bool{}
	for i := range n {
		require.NoError(t, errs[i])
		require.NoError(t, errs[n+i])
		assert.False(t, seen[versions[i]], "settings version %d twice", versions[i])
		assert.False(t, pseen[pv[i]], "prompt version %d twice", pv[i])
		seen[versions[i]], pseen[pv[i]] = true, true
	}
}
