//go:build integration

package auth_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/loaapp/arbor/auth/authtest"
	dirpg "github.com/loaapp/arbor/directory/store/postgres"
	dirsqlite "github.com/loaapp/arbor/directory/store/sqlite"
	"github.com/loaapp/arbor/store/integtest"
	kernel "github.com/loaapp/arbor/store/sqlite"
)

var adminURL string

// TestMain boots one Postgres for the package on a free port (an embedded
// Postgres 17, or the server ARBOR_TEST_POSTGRES_URL names).
func TestMain(m *testing.M) {
	integtest.RunWithPostgres(m, func(url string) { adminURL = url })
}

// The users authenticator keeps the contract on the directory's real
// stores too: a behavior difference from the memory store is a bug in the
// abstraction.
func TestUsersKeepsTheContractOnTheDirectorysStores(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		authtest.Run(t, func(t *testing.T) authtest.Harness {
			k, err := kernel.Open(filepath.Join(t.TempDir(), "arbor.db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = k.DB().Close() })
			s, err := dirsqlite.New(k.DB())
			require.NoError(t, err)
			return usersHarness(t, s, func(t *testing.T) { require.NoError(t, k.DB().Close()) })
		})
	})
	t.Run("postgres", func(t *testing.T) {
		authtest.Run(t, func(t *testing.T) authtest.Harness {
			pool := integtest.NewPool(t, adminURL)
			s, err := dirpg.New(ctx, pool)
			require.NoError(t, err)
			return usersHarness(t, s, func(*testing.T) { pool.Close() })
		})
	})
}
