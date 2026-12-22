//go:build integration

package arbor_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	memmod "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// postgresRestartStores is one Postgres database, a fresh store on its
// pool for every node.
func postgresRestartStores(t *testing.T) restartStores {
	pool := integtest.NewPool(t, pgAdminURL)
	return restartStores{open: func(t *testing.T) (domain.CoordinationStore, memmod.Store) {
		s, err := postgres.NewCoordinationStore(context.Background(), pool)
		require.NoError(t, err)
		notes, err := arbor.MemoryStore(context.Background(), s)
		require.NoError(t, err)
		return s, notes
	}}
}

func TestAPurgeSurvivesARestartOnPostgres(t *testing.T) {
	runPurgeSurvivesARestart(t, postgresRestartStores(t))
}

func TestAForkSurvivesAFailureAndARestartOnPostgres(t *testing.T) {
	runForkSurvivesAFailureAndARestart(t, postgresRestartStores(t))
}
