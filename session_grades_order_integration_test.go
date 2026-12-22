//go:build integration

package arbor_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	qpostgres "github.com/loaapp/arbor/module/quality/store/postgres"
	"github.com/loaapp/arbor/store/integtest"
)

// The order of a session's grades on Postgres (checkSessionGradesOrder).
func TestSessionGradesAreOrderedByTheirSetOnPostgres(t *testing.T) {
	st, err := qpostgres.New(context.Background(), integtest.NewPool(t, pgAdminURL))
	require.NoError(t, err)
	checkSessionGradesOrder(t, st)
}
