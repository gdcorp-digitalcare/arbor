package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/outbound"
	"github.com/loaapp/arbor/module/outbound/store/sqlite"
	"github.com/loaapp/arbor/module/outbound/storetest"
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
	storetest.Run(t, func(t *testing.T) outbound.Store {
		s, err := sqlite.New(openKernel(t).DB())
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(t *testing.T) (outbound.Store, func()) {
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
	require.NoError(t, s.Open(ctx, storetest.Cursor("s1", "g1")))

	s, err = sqlite.New(db)
	require.NoError(t, err, "a second migration on one database")
	cs, err := s.Cursors(ctx, outbound.CursorQuery{Session: "s1"})
	require.NoError(t, err)
	assert.Len(t, cs, 1, "and it keeps what is there")
}

// A session's cursors and attempts carry its placement, derived from the
// session id (docs/2026-11-07-design-placement.md §6).
func TestRowsCarryTheirSessionsPlacement(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	require.NoError(t, s.Open(ctx, outbound.Cursor{Session: "care.s1", Ingress: "hook", App: "care"}))
	require.NoError(t, s.Open(ctx, outbound.Cursor{Session: "s2", Ingress: "hook", App: "care"}))
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "care.s1", Ingress: "hook", Pos: 1, At: time.Unix(1, 0), Error: "x"}, time.Unix(2, 0)))
	for _, table := range []string{"outbound_cursor", "outbound_attempt"} {
		rows, err := db.QueryContext(ctx, `SELECT session_id, placement FROM `+table)
		require.NoError(t, err)
		for rows.Next() {
			var id, p string
			require.NoError(t, rows.Scan(&id, &p))
			assert.Equal(t, map[string]string{"care.s1": "care", "s2": ""}[id], p, "%s row of %s", table, id)
		}
		require.NoError(t, rows.Close())
	}
}
