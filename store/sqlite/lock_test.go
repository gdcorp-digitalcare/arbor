//go:build unix

package sqlite_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/sqlite"
)

// A node's open store holds the lock beside its file with its pid; an
// admin open beside it (OpenBeside) takes none; closing gives it back.
// Backup copies the database while it is held.
func TestRunningFollowsTheNodesLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	_, running := sqlite.Running(path)
	assert.False(t, running, "no file, nothing running")

	s, err := sqlite.Open(path)
	require.NoError(t, err)
	pid, running := sqlite.Running(path)
	assert.True(t, running)
	assert.Equal(t, os.Getpid(), pid)

	beside, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	require.NoError(t, beside.Close())
	_, running = sqlite.Running(path)
	assert.True(t, running, "closing an admin open beside the node leaves the node's lock")

	dst := filepath.Join(t.TempDir(), "copy.db")
	require.NoError(t, sqlite.Backup(context.Background(), path, dst))
	copied, err := sqlite.Open(dst)
	require.NoError(t, err)
	require.NoError(t, copied.Close())

	require.NoError(t, s.Close())
	_, running = sqlite.Running(path)
	assert.False(t, running, "a closed store holds no lock")
}
