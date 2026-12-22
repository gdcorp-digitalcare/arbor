package sqlite_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/secrets/store/sqlite"
	"github.com/loaapp/arbor/secrets/storetest"
	kernel "github.com/loaapp/arbor/store/sqlite"
)

func openKernel(t *testing.T) *kernel.Store {
	t.Helper()
	k, err := kernel.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = k.DB().Close() })
	return k
}

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) secrets.Store {
		s, err := sqlite.New(openKernel(t).DB())
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(t *testing.T) (secrets.Store, func()) {
		db := openKernel(t).DB()
		s, err := sqlite.New(db)
		require.NoError(t, err)
		return s, func() { require.NoError(t, db.Close()) }
	})
}

func TestProgrammingError(t *testing.T) {
	storetest.RunProgrammingError(t, func(t *testing.T) (secrets.Store, func(t *testing.T)) {
		db := openKernel(t).DB()
		s, err := sqlite.New(db)
		require.NoError(t, err)
		return s, func(t *testing.T) {
			// SQLite keeps a text in an INTEGER column that is no number: the
			// store's Scan into an int64 fails in Go
			_, err := db.Exec(`UPDATE secret_record SET created_at = 'oops'`)
			require.NoError(t, err)
		}
	})
}

func TestNew_Idempotent(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	require.NoError(t, s.Write(ctx, secrets.Record{Scope: domain.EnvScope(), Kind: secrets.KindSecret, Name: "a", Version: 1,
		Envelope: domain.Envelope{KeyID: "identity", Data: []byte("x")}, CreatedAt: storetest.T0()}, 0))
	s, err = sqlite.New(db)
	require.NoError(t, err, "a second migration on one database")
	got, err := s.Get(ctx, domain.EnvScope(), secrets.KindSecret, "a")
	require.NoError(t, err, "and it keeps what is there")
	assert.Equal(t, 1, got.Version)
}

// The row carries its scope's kind, key and app (docs/2026-11-07-design-placement.md:
// every row says its app and partition).
func TestTheRowCarriesItsScope(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	require.NoError(t, s.Write(ctx, secrets.Record{Scope: domain.PartitionScope("support", "acme"), Kind: secrets.KindSecret, Name: "hook", Version: 1,
		Envelope: domain.Envelope{KeyID: "k", Data: []byte("sealed")}, CreatedAt: storetest.T0()}, 0))
	var app, kind, key string
	require.NoError(t, db.QueryRow(`SELECT app, scope_kind, scope_key FROM secret_record`).Scan(&app, &kind, &key))
	assert.Equal(t, "support|partition|acme", strings.Join([]string{app, kind, key}, "|"))
}
