package arbor_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/module/memory"
)

// The memory module is every node's, and keeps its notes in the node's own
// database (its memory_ tables beside the kernel's): on the local profile
// a note outlives the process, read back through the same file.
func TestTheMemoryModuleLivesInTheNodesDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := arbor.Config{Store: "sqlite", DataDir: dir, Secret: "test-secret", NodeID: "node-mem", LeaseTTL: 5 * time.Second, Behavior: "echo"}
	a, err := arbor.Build(ctx, cfg)
	require.NoError(t, err)
	require.NotNil(t, a.Memory, "registered by default")
	_, ok := a.Modules.Get(memory.Name)
	require.True(t, ok)
	op := memory.Viewer{App: "rpg", Partition: "ashfall", Operator: true, By: "operator:house"}
	_, err = a.Memory.Write(ctx, op, memory.Decl{Scopes: []string{"partition/all"}}, "k1", memory.Op{Key: "title", Text: "Ashfall", Scope: "partition/all"})
	require.NoError(t, err)
	require.NoError(t, a.Stores.Close(ctx))

	k := arbortest.OpenSQLite(t, filepath.Join(dir, "arbor.db"))
	defer k.Close()
	store, err := arbor.MemoryStore(ctx, k)
	require.NoError(t, err)
	ns, err := memory.New(store, nil).List(ctx, op, memory.Decl{}, "", "")
	require.NoError(t, err)
	require.Len(t, ns, 1)
	assert.Equal(t, "Ashfall", ns[0].Text)
	assert.Equal(t, "operator:house", ns[0].By)
}
