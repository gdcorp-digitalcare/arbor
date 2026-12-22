package arbortest_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"

	"github.com/loaapp/arbor/tooltest"
)

// A node with a coding home leaves no runtime root once its test has
// cleaned up, even one a workspace's directory was made under.
func TestAHarnessNodeLeavesNoRuntimeRoot(t *testing.T) {
	tooltest.Path(t, tooltest.Git) // without git the node has no coding module, so no runtime root
	home := t.TempDir()
	var root string
	t.Run("node", func(t *testing.T) {
		n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.CodingHome = home }))
		root = n.App.Coding.RuntimeRoot()
		require.NotEmpty(t, root)
		// as a workspace's engine would have made it, with a spill file
		require.NoError(t, os.MkdirAll(filepath.Join(root, "0123456789ab", "out"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, "0123456789ab", "out", "cmd-1.log"), []byte("x"), 0o600))
	})
	_, err := os.Lstat(root)
	assert.True(t, os.IsNotExist(err), "the root is gone after the test's cleanup: %v", err)
	assert.NotContains(t, arbortest.RuntimeRootsLeft(), root)
}

// The check names a root that outlived its test: a deliberate leak, made
// and removed here, is caught by the check's function.
func TestTheRuntimeRootCheckCatchesALeak(t *testing.T) {
	leak := filepath.Join(t.TempDir(), "arbor-cw-leak")
	require.NoError(t, os.Mkdir(leak, 0o700))
	gone := filepath.Join(t.TempDir(), "arbor-cw-gone")
	assert.Equal(t, []string{leak}, arbortest.LeftRoots([]string{gone, leak}))
	require.NoError(t, os.Remove(leak))
	assert.Empty(t, arbortest.LeftRoots([]string{gone, leak}))
}

// Two harness nodes in one test process, each on a coding home of its own,
// start and run together: the lock refuses only a shared coding home.
func TestTwoHarnessNodesHoldTheirOwnCodingHomes(t *testing.T) {
	tooltest.Path(t, tooltest.Git) // without git the node has no coding home to hold
	a := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.CodingHome = t.TempDir() }))
	b := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.CodingHome = t.TempDir() }))
	assert.True(t, a.App.Coding.Holds())
	assert.True(t, b.App.Coding.Holds())
	assert.NotEqual(t, a.App.Coding.Git().Home(), b.App.Coding.Git().Home())
}
