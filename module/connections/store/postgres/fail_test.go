//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections/store/postgres"
)

// A programming error that reaches the helper is internal and not retryable:
// reported as unavailable it would be retried forever and read as an outage.
// The errors are real ones from pgx, but the server's 57P01, which is built.
func TestFailReadsAProgrammingErrorAsInternal(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)

	internal := func(what string, err error) {
		t.Helper()
		require.Error(t, err, what)
		got := postgres.Fail(ctx, "op", err)
		assert.True(t, domain.HasCode(got, "internal"), "%s: %v", what, got)
		assert.False(t, domain.IsRetryable(got), "%s is not retryable: %v", what, got)
	}
	var n int
	internal("a value that cannot be scanned", pool.QueryRow(ctx, `SELECT 'x'::text`).Scan(&n))
	var a, b string
	internal("a wrong number of destinations", pool.QueryRow(ctx, `SELECT 'x'::text`).Scan(&a, &b))
	_, err := pool.Exec(ctx, `SELECT $1::int, $2::int`, 1)
	internal("a wrong number of arguments", err)
	_, err = pool.Exec(ctx, `SELEKT 1`)
	internal("the server's own answer", err)

	// the server going away is unavailable, by its SQLSTATE
	gone := postgres.Fail(ctx, "op", &pgconn.PgError{Code: "57P01", Message: "terminating connection due to administrator command"})
	assert.True(t, domain.HasCode(gone, "unavailable"), "%v", gone)
	assert.True(t, domain.IsRetryable(gone))

	// and a pool that is closed is unavailable too
	pool.Close()
	_, err = pool.Exec(ctx, `SELECT 1`)
	got := postgres.Fail(ctx, "op", err)
	assert.True(t, domain.HasCode(got, "unavailable"), "%v", got)
	assert.True(t, domain.IsRetryable(got))
}
