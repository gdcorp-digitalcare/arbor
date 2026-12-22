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

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/directory/directorytest"
	"github.com/loaapp/arbor/directory/store/postgres"
	"github.com/loaapp/arbor/domain"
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
	directorytest.Run(t, func(t *testing.T) directory.Store {
		s, err := postgres.New(context.Background(), newPool(t))
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	directorytest.RunDown(t, func(t *testing.T) (directory.Store, func()) {
		pool := newPool(t)
		s, err := postgres.New(context.Background(), pool)
		require.NoError(t, err)
		return s, pool.Close
	})
}

func TestProgrammingError(t *testing.T) {
	directorytest.RunProgrammingError(t, func(t *testing.T) (directory.Store, func(t *testing.T)) {
		pool := newPool(t)
		s, err := postgres.New(context.Background(), pool)
		require.NoError(t, err)
		return s, func(t *testing.T) {
			// infinity is a timestamptz the store's Scan into time.Time refuses
			_, err := pool.Exec(context.Background(), `UPDATE directory_identity SET created_at = 'infinity'`)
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
	_, err = s.ListIdentities(ctx)
	require.NoError(t, err)
	admin, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	require.NoError(t, err)
	defer admin.Close(ctx)
	_, err = admin.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`)
	require.NoError(t, err)

	_, err = s.ListIdentities(ctx)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
}

func TestNew_Idempotent(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	t0 := directorytest.T0
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "c", Subject: "u_a", Name: "A", Audience: domain.AudienceCustomer, CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}, t0))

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
	m, err := s.RedeemInvite(ctx, "c", "", t0.Add(time.Minute))
	require.NoError(t, err, "and it keeps what is there")
	assert.Equal(t, "A", m.Name)
}

// The invite table keeps the code's hash and never the code.
func TestInviteCodeIsKeptHashed(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	t0 := directorytest.T0
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "clear-code-xyz", Subject: "u_a", Audience: domain.AudienceCustomer, CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}, t0))

	var text string
	require.NoError(t, pool.QueryRow(ctx, `SELECT string_agg(i::text, '|') FROM directory_invite i`).Scan(&text))
	assert.Contains(t, text, directory.HashInviteCode("clear-code-xyz"))
	assert.NotContains(t, text, "clear-code-xyz")
	var cols []string
	require.NoError(t, pool.QueryRow(ctx, `SELECT array_agg(column_name::text) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'directory_invite'`).Scan(&cols))
	assert.Contains(t, cols, "code_hash")
	assert.NotContains(t, cols, "code")
}
