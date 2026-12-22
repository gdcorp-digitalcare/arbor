package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/catalogtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

func TestGetBundleSource_ReturnsWhatThePublishCarried(t *testing.T) {
	e := newEnv(t)
	query := usecase.GetBundleSource{Coord: e.cat}
	files := map[string]string{"app.ts": "export default 1;", "lib/util.ts": "export const x = 2;"}
	sm := []byte(`{"version":3,"sources":["app.ts"],"names":[],"mappings":"AAAA"}`)
	build := usecase.Build{Builder: &fakeBuilder{out: usecase.BuilderOutput{Manifest: json.RawMessage(manifestJSON), Bundle: []byte("js-1"), SourceMap: sm}},
		Coord: e.cat, Clock: e.clock, TempDir: t.TempDir()}
	pub, err := build.Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: files, Publish: true, Version: "1.0.0"})
	require.NoError(t, err)
	require.True(t, pub.OK)

	res, err := query.Do(as(employee), usecase.GetBundleSourceQuery{App: "care", Version: "1.0.0"})
	require.NoError(t, err)
	assert.Equal(t, "care", res.App)
	assert.Equal(t, "1.0.0", res.Version)
	assert.Equal(t, pub.Hash, res.Hash)
	assert.Equal(t, "app.ts", res.Source.Entry)
	assert.Equal(t, files, res.Source.Files)
	assert.Equal(t, sm, res.SourceMap)
}

func TestGetBundleSource_NotFound(t *testing.T) {
	e := newEnv(t)
	query := usecase.GetBundleSource{Coord: e.cat}
	// v1 stored without sources (every publish carries them, so this one
	// is seeded straight into the store)
	rev := catalogtest.Publish(t, e.cat, "care", json.RawMessage(manifestJSON), []byte("js"))
	require.NoError(t, e.cat.PutLabel(context.Background(), catalog.Label{App: "care", Label: "latest", Revision: rev.Number + 1, UpdatedAt: T0}), "latest names nothing")

	_, err := query.Do(as(employee), usecase.GetBundleSourceQuery{App: "care", Version: "2.0.0"})
	assert.Equal(t, "not_found.release", domain.CodeOf(err), "the version is missing")
	_, err = query.Do(as(employee), usecase.GetBundleSourceQuery{App: "sales", Version: "1.0.0"})
	assert.Equal(t, "not_found.release", domain.CodeOf(err))

	_, err = query.Do(as(employee), usecase.GetBundleSourceQuery{App: "care", Version: "1.0.0"})
	assert.Equal(t, "not_found.source", domain.CodeOf(err), "the version exists but carried no sources")
	assert.Contains(t, domain.As(err).Reason, "without sources")

	_, err = query.Do(as(employee), usecase.GetBundleSourceQuery{App: "care"})
	assert.True(t, domain.HasCode(err, "not_found"), "no version reads the latest label, and this app has none: %v", err)
	_, err = query.Do(as(employee), usecase.GetBundleSourceQuery{App: "care", Version: "v1"})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a version that is not semver is a request error, %v", err)
	_, err = query.Do(as(employee), usecase.GetBundleSourceQuery{Version: "1.0.0"})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "app is required, %v", err)
}

// Version 0 reads whatever the latest label names, as the manifest route does.
func TestGetBundleSource_LatestLabel(t *testing.T) {
	e := newEnv(t)
	src := &catalog.Source{Entry: "app.ts", Files: map[string]string{"app.ts": "export default 1;"}}
	m := json.RawMessage(`{"app":"care","roots":[], "session": {"exposed": []},"agents":{}}`)
	catalogtest.Publish(t, e.cat, "care", m, []byte("js"))
	_, _, err := e.cat.PutBuild(context.Background(), catalog.Build{App: "care", Digest: domain.BundleHash(m, []byte("js2")), Manifest: m, Artifact: []byte("js2"), Source: src})
	require.NoError(t, err, "v2 carries its sources")
	catalogtest.Publish(t, e.cat, "care", m, []byte("js2")) // latest: r2 over v2
	res, err := usecase.GetBundleSource{Coord: e.cat}.Do(as(employee), usecase.GetBundleSourceQuery{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", res.Version)
	assert.Equal(t, "app.ts", res.Source.Entry)
}
