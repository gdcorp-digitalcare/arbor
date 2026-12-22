package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/catalogtest"
	"github.com/loaapp/arbor/catalog/store/sqlite"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/tunablestest"
	kernel "github.com/loaapp/arbor/store/sqlite"
)

// openKernel opens the node's store on a fresh file (the kernel's ":memory:"
// is one shared cache, which would leak rows between scenarios).
func openKernel(t *testing.T) *kernel.Store {
	t.Helper()
	k, err := kernel.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = k.DB().Close() })
	return k
}

func newStore(t *testing.T) *sqlite.Store {
	t.Helper()
	s, err := sqlite.New(openKernel(t).DB())
	require.NoError(t, err)
	return s
}

func TestContract(t *testing.T) {
	catalogtest.Run(t, func(t *testing.T) catalog.Store { return newStore(t) })
}

func TestDown(t *testing.T) {
	catalogtest.RunDown(t, func(t *testing.T) (catalog.Store, func()) {
		db := openKernel(t).DB()
		s, err := sqlite.New(db)
		require.NoError(t, err)
		return s, func() { require.NoError(t, db.Close()) }
	})
}

func TestProgrammingError(t *testing.T) {
	catalogtest.RunProgrammingError(t, func(t *testing.T) (catalog.Store, func(t *testing.T)) {
		db := openKernel(t).DB()
		s, err := sqlite.New(db)
		require.NoError(t, err)
		return s, func(t *testing.T) {
			// SQLite keeps a text in an INTEGER column that is no number: the
			// store's Scan into an int64 fails in Go
			_, err := db.Exec(`UPDATE catalog_tunable SET updated_at = 'oops'`)
			require.NoError(t, err)
		}
	})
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
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	rev := catalogtest.Publish(t, s, "care", []byte(`{"app":"care"}`), []byte("js"))

	s, err = sqlite.New(db)
	require.NoError(t, err, "a second migration on one database")
	got, err := s.GetRevision(ctx, "care", rev.Number)
	require.NoError(t, err)
	assert.Equal(t, rev.ReleaseVersion, got.ReleaseVersion, "and it keeps what is there")
}
