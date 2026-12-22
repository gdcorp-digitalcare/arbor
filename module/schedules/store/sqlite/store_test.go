package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/schedules"
	"github.com/loaapp/arbor/module/schedules/store/sqlite"
	"github.com/loaapp/arbor/module/schedules/storetest"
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

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) schedules.Store {
		s, err := sqlite.New(openKernel(t).DB())
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(t *testing.T) (schedules.Store, func()) {
		db := openKernel(t).DB()
		s, err := sqlite.New(db)
		require.NoError(t, err)
		return s, func() { require.NoError(t, db.Close()) }
	})
}

func TestNew_Idempotent(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	_, err = s.Arm(ctx, "brief", "morning", "every 5m", storetest.T0, storetest.T0)
	require.NoError(t, err)

	s, err = sqlite.New(db)
	require.NoError(t, err, "a second migration on one database")
	rs, err := s.Runs(ctx, "brief")
	require.NoError(t, err)
	assert.Len(t, rs, 1, "and it keeps what is there")
}
