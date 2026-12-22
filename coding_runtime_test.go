package arbor_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/gitws"

	"github.com/loaapp/arbor/tooltest"
)

// The node's runtime directory leaves a workspace's Unix sockets room
// however long the coding home is: the engine refuses a workspace whose
// directory does not (engine.SocketRoom), and a workspace's own directory
// is the node's plus twelve characters of its actor's key.
func TestTheNodesRuntimeDirectoryLeavesSocketsRoom(t *testing.T) {
	bin := tooltest.Path(t, tooltest.Git)
	home := filepath.Join(t.TempDir(), strings.Repeat("a-long-coding-home/", 6))
	require.NoError(t, os.MkdirAll(home, 0o755))
	g, err := gitws.New(gitws.Options{Runner: gitws.Exec{Path: bin}, Home: home, Clock: memory.NewClock(time.Unix(1700000000, 0))})
	require.NoError(t, err)
	dir := filepath.Join(arbor.CodingRuntime(g), strings.Repeat("0", 12))
	require.NoError(t, os.MkdirAll(dir, 0o700))
	t.Cleanup(func() { os.RemoveAll(arbor.CodingRuntime(g)) })
	assert.Zero(t, engine.SocketRoom(dir), dir)
}
