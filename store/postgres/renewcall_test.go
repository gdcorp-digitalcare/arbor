//go:build integration

package postgres_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/postgres"
)

// renew_leases is a procedure that COMMITs after each row (K-88): it runs
// only as a top-level CALL outside a transaction block. A path that wrapped
// it (a transaction, a batch inside one) fails loudly with SQLSTATE 2D000
// (invalid_transaction_termination), never silently renews and never
// retries: storeerr/pgerr gives it the Driver class and the store maps it to
// internal.store (TestMapErr_InvalidTransactionTerminationIsInternal).
func TestRenewLeases_InATransactionFailsLoudly(t *testing.T) {
	k := newAgentKit(t, "ses-call")

	tx, err := k.pool.Begin(k.ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(k.ctx) }()
	_, err = tx.Exec(k.ctx, `CALL renew_leases($1, $2, $3, $4, $5)`, blobNode, []string{k.root}, postgres.TTLArg(blobTTL), k.t0, []string{})
	var pe *pgconn.PgError
	require.True(t, errors.As(err, &pe), "%v", err)
	require.Equal(t, "2D000", pe.Code, "%v", err)

	// and on the pool, as the store calls it: no transaction block
	got, err := k.s.RenewLeases(k.ctx, blobNode, []string{k.root, k.child}, blobTTL, k.t0.Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, []string{k.root, k.child}, got)
}
