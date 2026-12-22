package sqlite_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections/store/sqlite"
)

// A programming error that reaches the helper is internal and not retryable:
// reported as unavailable it would be retried forever and read as an outage.
// The errors are real ones from database/sql over the driver.
func TestFailReadsAProgrammingErrorAsInternal(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.ExecContext(ctx, `CREATE TABLE t (n TEXT); INSERT INTO t VALUES ('x')`)
	require.NoError(t, err)

	internal := func(what string, err error) {
		t.Helper()
		require.Error(t, err, what)
		got := sqlite.Fail(ctx, "op", err)
		assert.True(t, domain.HasCode(got, "internal"), "%s: %v", what, got)
		assert.False(t, domain.IsRetryable(got), "%s is not retryable: %v", what, got)
	}
	var n int
	internal("a value that cannot be scanned", db.QueryRowContext(ctx, `SELECT n FROM t`).Scan(&n))
	var a, b string
	internal("a wrong number of destinations", db.QueryRowContext(ctx, `SELECT n FROM t`).Scan(&a, &b))
	_, err = db.ExecContext(ctx, `SELECT ?, ?`, 1)
	internal("a wrong number of arguments", err)
	_, err = db.ExecContext(ctx, `SELEKT 1`)
	internal("the driver's own answer", err)

	// and the same helper still answers a database that is gone as unavailable
	require.NoError(t, db.Close())
	_, err = db.ExecContext(ctx, `SELECT 1`)
	got := sqlite.Fail(ctx, "op", err)
	assert.True(t, domain.HasCode(got, "unavailable"), "%v", got)
	assert.True(t, domain.IsRetryable(got))
}
