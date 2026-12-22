package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/store/sqlite"
	"github.com/loaapp/arbor/module/coding/storetest"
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
	storetest.Run(t, func(t *testing.T) coding.Store {
		s, err := sqlite.New(openKernel(t).DB())
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(t *testing.T) (coding.Store, func()) {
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
	_, _, err = s.Create(ctx, storetest.Sample("s1.a", "s1"))
	require.NoError(t, err)
	require.NoError(t, s.RememberApproval(ctx, "s1", "k", "ops", storetest.T0))
	require.NoError(t, s.AddWait(ctx, storetest.SampleWait("w1", "s1.a", "s1")))

	s, err = sqlite.New(db)
	require.NoError(t, err, "a second migration on one database")
	ws, err := s.List(ctx, "s1")
	require.NoError(t, err)
	assert.Len(t, ws, 1, "and it keeps what is there")
	_, ok, err := s.Approval(ctx, "s1", "k")
	require.NoError(t, err)
	assert.True(t, ok)
	waits, err := s.ListWaits(ctx, "s1.a")
	require.NoError(t, err)
	assert.Len(t, waits, 1)
}
