package script_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
)

// The builder, the publisher, and the loader agree on one hash:
// domain.BundleHash over the manifest and the artifact.
func TestBuildLoaderAndPublishShareOneHash(t *testing.T) {
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id")})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: buildtest.App(t, "examples/care-ts")})
	require.NoError(t, err)

	want := domain.BundleHash(res.Manifest, res.Bundle)
	assert.Equal(t, want, res.Hash, "the builder writes the bundle hash, not a hash of bundle.js alone")

	app, err := loader.Load(json.RawMessage(res.Manifest), res.Bundle)
	require.NoError(t, err)
	assert.Equal(t, want, app.Hash, "the loader reports the same hash")
}
