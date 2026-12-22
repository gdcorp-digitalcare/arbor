package arbor

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/usecase"
)

// @arbor/client is served from the node's registry (docs/2026-10-10-design-application.md
// §8): its built dist, its package.json and README are embedded like the
// console's dist, and the node packs them once at boot, deterministically.

func TestTheClientPackageVersionIsTheWorkspaces(t *testing.T) {
	raw, err := os.ReadFile("client/package.json")
	require.NoError(t, err)
	var pkg struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		Private bool   `json:"private"`
	}
	require.NoError(t, json.Unmarshal(raw, &pkg))
	assert.Equal(t, "@arbor/client", pkg.Name)
	assert.False(t, pkg.Private, "the registry serves it")
	assert.Equal(t, pkg.Version, ClientVersion(), "the embedded package.json is the workspace's")
	assert.Equal(t, "^"+pkg.Version, clientRange())
}

func TestTheClientPackageIsPackedFromItsFiles(t *testing.T) {
	built := fstest.MapFS{
		"client/package.json":      {Data: []byte(`{"name":"@arbor/client","version":"0.1.0"}`)},
		"client/README.md":         {Data: []byte("# client")},
		"client/dist/README.md":    {Data: []byte("placeholder")},
		"client/dist/index.js":     {Data: []byte("export {}")},
		"client/dist/index.d.ts":   {Data: []byte("export {}")},
		"client/dist/sub/x.js":     {Data: []byte("x")},
		"client/dist/sub/x.d.ts":   {Data: []byte("x")},
		"client/dist/index.js.map": {Data: []byte("{}")},
	}
	pkg, err := packClient(built)
	require.NoError(t, err)
	require.True(t, pkg.Built)
	assert.Equal(t, "@arbor/client", pkg.Name)
	assert.Equal(t, "0.1.0", pkg.Version)
	assert.Equal(t, usecase.Integrity(pkg.Tarball), pkg.Integrity)
	again, err := packClient(built)
	require.NoError(t, err)
	assert.Equal(t, pkg.Tarball, again.Tarball, "packed twice, byte-identical")

	zr, err := gzip.NewReader(bytes.NewReader(pkg.Tarball))
	require.NoError(t, err)
	tr := tar.NewReader(zr)
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		names = append(names, h.Name)
	}
	assert.Equal(t, []string{"package/README.md", "package/dist/index.d.ts", "package/dist/index.js", "package/dist/index.js.map",
		"package/dist/sub/x.d.ts", "package/dist/sub/x.js", "package/package.json"}, names, "dist without its placeholder README")

	unbuilt := fstest.MapFS{
		"client/package.json":   {Data: []byte(`{"name":"@arbor/client","version":"0.1.0"}`)},
		"client/README.md":      {Data: []byte("# client")},
		"client/dist/README.md": {Data: []byte("placeholder")},
	}
	pkg, err = packClient(unbuilt)
	require.NoError(t, err)
	assert.False(t, pkg.Built, "a dist with only its placeholder is not built")
	assert.Equal(t, "0.1.0", pkg.Version)
	assert.Nil(t, pkg.Tarball)
}
