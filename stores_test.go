package arbor_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// The local profile: --store sqlite under a data dir, artifacts beside it,
// the ephemeral store in memory, and the record surviving a reopen.
func TestOpenStoresLocalProfile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	stores, err := arbor.OpenStores(ctx, arbor.Config{Store: "sqlite", DataDir: dir})
	require.NoError(t, err)
	_, isSQLite := stores.Coord.(*sqlite.Store)
	assert.True(t, isSQLite, "sqlite coordination")
	_, isMemory := stores.Ephemeral.(*memory.EphemeralStore)
	assert.True(t, isMemory, "ephemeral in memory")
	at := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	require.NoError(t, stores.Coord.CreateSession(ctx, domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0", Params: []byte(`{}`)}, Status: domain.SessionRunning, CreatedAt: at},
		[]domain.Agent{{ID: "a1", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentInitializing, State: []byte(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}}, nil, nil))
	require.NoError(t, stores.Close(ctx))
	assert.FileExists(t, filepath.Join(dir, "arbor.db"))

	again, err := arbor.OpenStores(ctx, arbor.Config{Store: "sqlite:" + filepath.Join(dir, "arbor.db"), Ephemeral: "memory", DataDir: dir})
	require.NoError(t, err)
	defer again.Close(ctx)
	ses, err := again.Coord.GetSession(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, "care", ses.App)

	_, err = arbor.OpenStores(ctx, arbor.Config{Store: "carrier-pigeon"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	_, err = arbor.OpenStores(ctx, arbor.Config{Store: "memory", Ephemeral: "smoke-signals"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

func TestInMemoryIsTheMemoryPair(t *testing.T) {
	stores, err := arbor.OpenStores(context.Background(), arbor.Config{InMemory: true, PostgresURL: "postgres://nowhere"})
	require.NoError(t, err)
	_, ok := stores.Coord.(*memory.CoordinationStore)
	assert.True(t, ok)
}
