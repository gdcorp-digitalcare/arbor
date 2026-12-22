package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mem "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/memory/store/sqlite"
	"github.com/loaapp/arbor/module/memory/storetest"
	kernel "github.com/loaapp/arbor/store/sqlite"
)

// openKernel opens the node's store on a fresh file (the kernel's ":memory:"
// is one shared cache, which would leak notes between scenarios).
func openKernel(t *testing.T) *kernel.Store {
	t.Helper()
	k, err := kernel.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = k.DB().Close() })
	return k
}

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) mem.Store {
		s, err := sqlite.New(openKernel(t).DB())
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(t *testing.T) (mem.Store, func()) {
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
	ref := mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "k"}
	_, err = s.Put(ctx, mem.Write{Ref: ref, Text: "kept", Call: mem.Call{App: "app", Session: "s1", By: "a1", ID: "c1", At: storetest.T0}})
	require.NoError(t, err)

	s, err = sqlite.New(db)
	require.NoError(t, err, "a second migration on one database")
	n, ok, err := s.Get(ctx, ref)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "kept", n.Text, "and it keeps what is there")
}

// A session's rows carry its placement, derived from the session id
// (docs/2026-11-07-design-placement.md §6); a partition's and an app's notes are no
// session's and carry the default placement.
func TestRowsCarryTheirSessionsPlacement(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	at := storetest.T0
	_, err = s.Put(ctx, mem.Write{Ref: mem.Ref{App: "care", Session: "care.s1", Among: mem.AmongAll, Key: "k"}, Text: "x",
		Call: mem.Call{App: "care", Session: "care.s1", By: "a1", ID: "c1", At: at}})
	require.NoError(t, err)
	_, err = s.Put(ctx, mem.Write{Ref: mem.Ref{App: "care", Partition: "acme", Among: mem.AmongAll, Key: "k"}, Text: "y",
		Call: mem.Call{App: "care", Session: "care.s1", By: "a1", ID: "c2", At: at}})
	require.NoError(t, err)
	placements := func(table string) map[string]string {
		rows, err := db.QueryContext(ctx, `SELECT session_id, placement FROM `+table)
		require.NoError(t, err)
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var id, p string
			require.NoError(t, rows.Scan(&id, &p))
			out[id] = p
		}
		return out
	}
	assert.Equal(t, map[string]string{"care.s1": "care", "": ""}, placements("memory_note"))
	assert.Equal(t, map[string]string{"care.s1": "care"}, placements("memory_note_revision"))
	assert.Equal(t, map[string]string{"care.s1": "care"}, placements("memory_call"))
}
