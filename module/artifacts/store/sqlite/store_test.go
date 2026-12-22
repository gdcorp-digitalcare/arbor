package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/artifacts/store/sqlite"
	"github.com/loaapp/arbor/module/artifacts/storetest"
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
	storetest.Run(t, func(t *testing.T) artifacts.Store {
		s, err := sqlite.New(openKernel(t).DB())
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(t *testing.T) (artifacts.Store, func()) {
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
	id := artifacts.ID{App: "rpg", Scope: "app", Kind: "rulebook", Name: "core"}
	_, _, err = s.Put(ctx, artifacts.Version{ID: id, Ref: "kept", CreatedBy: "a1", CreatedAt: storetest.T0}, nil)
	require.NoError(t, err)

	s, err = sqlite.New(db)
	require.NoError(t, err, "a second migration on one database")
	v, err := s.Get(ctx, id, 0)
	require.NoError(t, err)
	assert.Equal(t, "kept", v.Ref, "and it keeps what is there")
}

// A session's versions carry its placement, derived from the session their
// scope names (docs/2026-11-07-design-placement.md §6); the app's carry the default.
func TestVersionsCarryTheirSessionsPlacement(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	for _, scope := range []string{"session:care.s1", "session:care.s1/agent:a1", "app", "partition:acme", "session:s2"} {
		_, _, err := s.Put(ctx, artifacts.Version{ID: artifacts.ID{App: "care", Scope: scope, Kind: "doc", Name: "n"}, Version: 1,
			CreatedBy: "a1", SessionID: "rpg.elsewhere", CreatedAt: storetest.T0}, nil)
		require.NoError(t, err)
	}
	rows, err := db.QueryContext(ctx, `SELECT scope, placement FROM artifacts_version`)
	require.NoError(t, err)
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var scope, p string
		require.NoError(t, rows.Scan(&scope, &p))
		got[scope] = p
	}
	assert.Equal(t, map[string]string{"session:care.s1": "care", "session:care.s1/agent:a1": "care", "app": "", "partition:acme": "", "session:s2": ""}, got,
		"the scope's session, never the writer's")
}
