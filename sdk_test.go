package arbor

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	catmem "github.com/loaapp/arbor/catalog/store/memory"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The binary carries the SDK's sources: every file of sdk/src, unchanged.
func TestEmbeddedSDKIsTheRepositorysSDK(t *testing.T) {
	n := 0
	require.NoError(t, fs.WalkDir(EmbeddedSDK(), "src", func(p string, d fs.DirEntry, err error) error {
		require.NoError(t, err)
		if d.IsDir() {
			return nil
		}
		n++
		want, err := os.ReadFile(filepath.Join("sdk", filepath.FromSlash(p)))
		require.NoError(t, err)
		got, err := fs.ReadFile(EmbeddedSDK(), p)
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got), p)
		return nil
	}))
	assert.Positive(t, n)
}

// Outside a checkout (no --sdk, nothing found upward) a build resolves
// @arbor/sdk from the embedded copy, extracted once per content under the
// cache directory; a flag or a checkout's SDK still wins.
func TestResolveSDKFallsBackToTheEmbeddedCopy(t *testing.T) {
	cache := t.TempDir()
	assert.Equal(t, "/flag/sdk", resolveSDK("/flag/sdk", "/found/sdk/src/index.ts", cache))
	assert.Equal(t, "/found/sdk/src/index.ts", resolveSDK("", "/found/sdk/src/index.ts", cache))
	entry := resolveSDK("", "", cache)
	require.NotEmpty(t, entry)
	assert.Equal(t, "index.ts", filepath.Base(entry))
	assert.FileExists(t, entry)
	assert.FileExists(t, filepath.Join(filepath.Dir(entry), "modules", "host.ts"))
	again, err := ExtractSDK(cache)
	require.NoError(t, err)
	assert.Equal(t, entry, again, "the same contents are extracted once")
	dirs, err := os.ReadDir(cache)
	require.NoError(t, err)
	assert.Len(t, dirs, 1, "no temporary copy is left behind")

	// An app built against the extracted copy (as a binary run outside the
	// repository builds its own) publishes.
	clock := memory.NewClock(time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC))
	builder, err := newScriptBuilder(Config{SDK: entry}, clock, memory.NewIDGen("id"))
	require.NoError(t, err)
	coord := catmem.New() // the catalog
	build := usecase.Build{Builder: builder, Coord: coord, Clock: clock, TempDir: t.TempDir()}
	ctx := domain.WithIdentity(context.Background(), domain.ServiceIdentity("ci"))
	app := "import { agent, bundle } from '@arbor/sdk';\nconst front = agent('front', { instructions: 'Be brief.' }).wake('chat');\nexport default bundle({ app: 'embedded-sdk', roots: [front], session: { exposed: [front] } });\n"
	res, err := build.Do(ctx, usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": app}, Publish: true, Dev: true})
	require.NoError(t, err)
	require.True(t, res.OK, "diagnostics: %+v", res.Diagnostics)
	assert.Contains(t, string(res.Manifest), `"embedded-sdk"`)
}
