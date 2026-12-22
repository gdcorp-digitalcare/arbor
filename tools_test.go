package arbor_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
)

func TestReadToolsFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tools.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`
mcp:
  - name: fs
    command: [npx, -y, "@modelcontextprotocol/server-filesystem", "/tmp"]
    env: {A: b}
  - name: docs
    url: https://mcp.example.com/mcp
    headers: {Authorization: "Bearer x"}
`), 0o600))
	f, err := arbor.ReadToolsFile(path)
	require.NoError(t, err)
	require.Len(t, f.MCP, 2)
	assert.Equal(t, "fs", f.MCP[0].Name)
	assert.Equal(t, []string{"npx", "-y", "@modelcontextprotocol/server-filesystem", "/tmp"}, f.MCP[0].Command)
	assert.Equal(t, "b", f.MCP[0].Env["A"])
	assert.Equal(t, "https://mcp.example.com/mcp", f.MCP[1].URL)

	bad := filepath.Join(dir, "bad.yaml")
	require.NoError(t, os.WriteFile(bad, []byte("mcp:\n  - name: no.dots\n    url: http://x\n"), 0o600))
	_, err = arbor.ReadToolsFile(bad)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	_, err = arbor.ReadToolsFile(filepath.Join(dir, "missing.yaml"))
	require.Error(t, err)

	example, err := arbor.ReadToolsFile("examples/tools.yaml")
	require.NoError(t, err, "the example validates")
	assert.NotEmpty(t, example.MCP)
}
