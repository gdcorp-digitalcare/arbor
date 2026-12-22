package arbor

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
)

// The browser runtime reads its browsers directory before it starts the
// server: missing, or holding no Chromium, is CodeBrowsersMissing and
// nothing runs; a Chromium there lets the start go on.
func TestTheBrowserRuntimeChecksItsBrowsersBeforeTheStart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ms-playwright")
	t.Setenv("PLAYWRIGHT_BROWSERS_PATH", dir)
	b := codingBrowserOf(Config{CodingBrowser: "/bin/false"}, Deps{}, "")
	require.NotNil(t, b)
	marker := filepath.Join(t.TempDir(), "ran")
	try := func() error {
		_, err := b.Connect(context.Background(), exec.Command("/bin/sh", "-c", "touch '"+marker+"'; exit 1"))
		return err
	}
	assert.True(t, domain.HasCode(try(), codingmod.CodeBrowsersMissing), "missing")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "ffmpeg-1011"), 0o755))
	assert.True(t, domain.HasCode(try(), codingmod.CodeBrowsersMissing), "no Chromium")
	_, err := os.Stat(marker)
	assert.True(t, os.IsNotExist(err), "nothing ran")

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "chromium_headless_shell-1179"), 0o755))
	err = try()
	require.Error(t, err, "the stand-in never speaks MCP")
	assert.False(t, domain.HasCode(err, codingmod.CodeBrowsersMissing), "installed: the start went on")
}
