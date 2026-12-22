package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A deadlock victim's or a serialization failure's transaction was rolled
// back by the server: retryable, under a code of its own.
func TestMapErr_DeadlockAndSerializationFailureAreRetryable(t *testing.T) {
	for _, code := range []string{"40P01", "40001"} {
		err := mapErr(context.Background(), &pgconn.PgError{Code: code, Message: "deadlock detected"})
		require.True(t, domain.HasCode(err, domain.CodeStoreRetry), "%s: %v", code, err)
		assert.True(t, domain.IsRetryable(err), code)
	}
	other := mapErr(context.Background(), &pgconn.PgError{Code: "XX000", Message: "boom"})
	assert.True(t, domain.HasCode(other, CodeStore))
	assert.False(t, domain.IsRetryable(other))
}

// A procedure's refusal carries its details in DETAIL as JSON; any other
// DETAIL is not a detail list.
func TestMapErr_RaisedDetailsAreTheErrorsDetails(t *testing.T) {
	err := mapErr(context.Background(), &pgconn.PgError{Code: "P0001", Message: "conflict.partition_running: partition \"acme\" has a running session",
		Detail: `[{"field": "session_id", "code": "running", "message": "the partition's running session", "value": "s1"}]`})
	require.True(t, domain.HasCode(err, domain.CodePartitionRunning), "%v", err)
	assert.Equal(t, "s1", domain.PartitionSessionOf(err))
	assert.False(t, domain.IsRetryable(err))

	plain := mapErr(context.Background(), &pgconn.PgError{Code: "P0001", Message: "not_found.session: nope", Detail: "Key (id)=(x) already exists."})
	assert.Empty(t, domain.As(plain).Details)
}

func storeRetryErr() error {
	return mapErr(context.Background(), &pgconn.PgError{Code: "40P01", Message: "deadlock detected"})
}

func TestRetry_RetriesAStoreRetryUntilItSucceeds(t *testing.T) {
	s := &CoordinationStore{attempts: 5, backoff: func(int) time.Duration { return 0 }}
	calls := 0
	err := s.retry(context.Background(), "commit", func() error {
		calls++
		if calls < 3 {
			return storeRetryErr()
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 3, calls)
}

func TestRetry_GivesUpAfterTheBoundAndSaysSo(t *testing.T) {
	s := &CoordinationStore{attempts: 4, backoff: func(int) time.Duration { return 0 }}
	calls := 0
	err := s.retry(context.Background(), "commit", func() error { calls++; return storeRetryErr() })
	require.Error(t, err)
	assert.Equal(t, 4, calls)
	assert.True(t, domain.HasCode(err, domain.CodeStoreRetry))
	assert.True(t, domain.IsRetryable(err))
	assert.Contains(t, err.Error(), "gave up after 4 attempts")
}

func TestRetry_NeverRetriesOtherFailures(t *testing.T) {
	s := &CoordinationStore{attempts: 5, backoff: func(int) time.Duration { return 0 }}
	calls := 0
	err := s.retry(context.Background(), "commit", func() error {
		calls++
		return domain.Conflict(domain.CodeStaleEpoch, "epoch 1 is stale")
	})
	require.True(t, domain.HasCode(err, domain.CodeStaleEpoch))
	assert.Equal(t, 1, calls, "a stale epoch is the caller's to handle, not a store retry")
}

func TestRetryBackoffIsJitteredUnderADoublingCeiling(t *testing.T) {
	for n := 1; n <= 10; n++ {
		ceiling := 4 * time.Millisecond << min(n-1, 6)
		for range 50 {
			d := retryBackoff(n)
			require.Positive(t, d)
			require.LessOrEqual(t, d, ceiling)
		}
	}
}

// The server going away or not ready (class 08, 57P01 admin_shutdown,
// 57P02 crash_shutdown, 57P03 cannot_connect_now, 53300
// too_many_connections) is a call that could not be carried: unavailable
// and retryable, never internal.store (storeerr/pgerr). 57P01 is staged for
// real in TestBackendTerminatedIsUnavailable.
func TestMapErr_TheServerGoingAwayIsUnavailable(t *testing.T) {
	for _, code := range []string{"08000", "08006", "57P01", "57P02", "57P03", "53300"} {
		err := mapErr(context.Background(), &pgconn.PgError{Code: code, Message: "gone"})
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", code, err)
		assert.True(t, domain.IsRetryable(err), code)
	}
}

// An unavailable store is the caller's to retry, never the store's own
// retry loop's (only conflict.store_retry is).
func TestRetry_NeverRetriesAnUnavailableStore(t *testing.T) {
	s := &CoordinationStore{attempts: 5, backoff: func(int) time.Duration { return 0 }}
	calls := 0
	err := s.retry(context.Background(), "commit", func() error {
		calls++
		return mapErr(context.Background(), &pgconn.PgError{Code: "57P01", Message: "terminating connection"})
	})
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.Equal(t, 1, calls)
}

// renew_leases CALLed inside a transaction block fails with 2D000: a bug in
// the caller, never unavailable and never the store's retry.
func TestMapErr_InvalidTransactionTerminationIsInternal(t *testing.T) {
	err := mapErr(context.Background(), &pgconn.PgError{Code: "2D000", Message: "invalid transaction termination"})
	assert.True(t, domain.HasCode(err, CodeStore), "%v", err)
	assert.False(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.False(t, domain.HasCode(err, domain.CodeStoreRetry), "%v", err)
	assert.False(t, domain.IsRetryable(err), "%v", err)
	s := &CoordinationStore{attempts: 5, backoff: func(int) time.Duration { return 0 }}
	calls := 0
	_ = s.retry(context.Background(), "renew leases", func() error {
		calls++
		return mapErr(context.Background(), &pgconn.PgError{Code: "2D000", Message: "invalid transaction termination"})
	})
	assert.Equal(t, 1, calls)
}
