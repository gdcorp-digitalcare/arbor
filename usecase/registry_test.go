package usecase_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The registry (docs/2026-10-10-design-application.md §8): every released version of
// an app whose package the name names, dist-tags from the labels (a label
// names a revision; its tag is that revision's release version), and the
// tarballs from the artifact store; @arbor/client from the node's own
// packed copy.

// tgzPackager packs a real (tiny) tarball whose package.json names the
// package, so the registry can read its manifest.
type tgzPackager struct{}

func (tgzPackager) Pack(m domain.Manifest, name, version string) ([]byte, error) {
	pkg, _ := json.Marshal(map[string]any{"name": name, "version": version, "peerDependencies": map[string]string{"@arbor/client": "^0.1.0"},
		"arbor": map[string]string{"app": m.App, "contract": "c"}})
	return tarOf(map[string][]byte{"package.json": pkg}), nil
}

func tarOf(files map[string][]byte) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for n, b := range files {
		_ = tw.WriteHeader(&tar.Header{Name: "package/" + n, Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(b)
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}

func registryEnv(t *testing.T) (*env, usecase.Registry, domain.ArtifactStore) {
	e := newEnv(t)
	arts := memory.NewArtifactStore()
	client := tarOf(map[string][]byte{"package.json": []byte(`{"name":"@arbor/client","version":"0.1.0"}`)})
	reg := usecase.Registry{Catalog: e.cat, Artifacts: arts, Client: usecase.ServedPackage{
		Name: "@arbor/client", Version: "0.1.0", Built: true, Tarball: client, Integrity: usecase.Integrity(client),
		Manifest: json.RawMessage(`{"name":"@arbor/client","version":"0.1.0"}`), CreatedAt: T0,
	}}
	return e, reg, arts
}

func releaseWithPackage(t *testing.T, e *env, arts domain.ArtifactStore, artifact string, cmd usecase.BuildCmd) usecase.BuildResult {
	t.Helper()
	b := usecase.Build{Builder: &fakeBuilder{out: usecase.BuilderOutput{Manifest: json.RawMessage(manifestJSON), Bundle: []byte(artifact)}},
		Coord: e.cat, Clock: e.clock, TempDir: t.TempDir(), Packager: tgzPackager{}, Artifacts: arts}
	cmd.Entry = "app.ts"
	cmd.Files = map[string]string{"app.ts": artifact}
	res, err := b.Do(as(employee), cmd)
	require.NoError(t, err)
	require.True(t, res.OK, "%v", res.Diagnostics)
	return res
}

func TestRegistry_Packument(t *testing.T) {
	e, reg, arts := registryEnv(t)
	ctx := context.Background()
	r1 := releaseWithPackage(t, e, arts, "js-1", usecase.BuildCmd{Publish: true, Version: "1.0.0"})
	releaseWithPackage(t, e, arts, "js-2", usecase.BuildCmd{Release: true, Version: "1.1.0"})
	releaseWithPackage(t, e, arts, "js-3", usecase.BuildCmd{Publish: true, Dev: true, Label: "beta"})

	p, err := reg.Packument(ctx, "@arbor/care")
	require.NoError(t, err)
	assert.Equal(t, "@arbor/care", p.Name)
	var versions []string
	for _, v := range p.Versions {
		versions = append(versions, v.Version)
	}
	assert.Equal(t, []string{"0.1.0-dev.1", "1.0.0", "1.1.0"}, versions, "every released version, dev prereleases included, in semver order")
	assert.Equal(t, map[string]string{"latest": "1.0.0", "beta": "0.1.0-dev.1"}, p.DistTags, "a label's tag is its revision's release")
	v1 := p.Versions[1]
	assert.Equal(t, r1.Release.Package.Integrity, v1.Integrity)
	var man map[string]any
	require.NoError(t, json.Unmarshal(v1.Manifest, &man))
	assert.Equal(t, "1.0.0", man["version"], "the version's manifest is its tarball's package.json")
	_, data, err := arts.Get(ctx, catalog.PackageHome("care"), r1.Release.Package.Ref)
	require.NoError(t, err)
	sum := sha1.Sum(data)
	assert.Equal(t, hex.EncodeToString(sum[:]), v1.Shasum)
	assert.False(t, v1.CreatedAt.IsZero())

	// the tarball by file name
	tgz, integrity, err := reg.Tarball(ctx, "@arbor/care", "care-1.0.0.tgz")
	require.NoError(t, err)
	assert.Equal(t, data, tgz)
	assert.Equal(t, r1.Release.Package.Integrity, integrity)
	for _, bad := range []string{"care-9.9.9.tgz", "other-1.0.0.tgz", "care-1.0.0.tar"} {
		_, _, err = reg.Tarball(ctx, "@arbor/care", bad)
		assert.True(t, domain.HasCode(err, "not_found.package"), "%s: %v", bad, err)
	}

	for _, unknown := range []string{"@arbor/nope", "@acme/care", "care", "@arbor/care/x"} {
		_, err = reg.Packument(ctx, unknown)
		assert.True(t, domain.HasCode(err, "not_found.package"), "%s: %v", unknown, err)
	}
}

func TestRegistry_AnotherScope(t *testing.T) {
	e, reg, arts := registryEnv(t)
	releaseWithPackage(t, e, arts, "js-1", usecase.BuildCmd{Publish: true, Version: "1.0.0", Scope: "@acme"})
	p, err := reg.Packument(context.Background(), "@acme/care")
	require.NoError(t, err)
	assert.Len(t, p.Versions, 1)
	_, err = reg.Packument(context.Background(), "@arbor/care")
	assert.True(t, domain.HasCode(err, "not_found.package"), "the package is the scope the release names: %v", err)
}

func TestRegistry_TheClient(t *testing.T) {
	_, reg, _ := registryEnv(t)
	p, err := reg.Packument(context.Background(), "@arbor/client")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"latest": "0.1.0"}, p.DistTags)
	require.Len(t, p.Versions, 1)
	assert.Equal(t, reg.Client.Integrity, p.Versions[0].Integrity)
	tgz, _, err := reg.Tarball(context.Background(), "@arbor/client", "client-0.1.0.tgz")
	require.NoError(t, err)
	assert.Equal(t, reg.Client.Tarball, tgz)

	reg.Client = usecase.ServedPackage{Name: "@arbor/client", Version: "0.1.0"}
	_, err = reg.Packument(context.Background(), "@arbor/client")
	require.True(t, domain.HasCode(err, "unavailable.client_not_built"), "%v", err)
	assert.Contains(t, domain.As(err).Reason, "make client")
	_, _, err = reg.Tarball(context.Background(), "@arbor/client", "client-0.1.0.tgz")
	assert.True(t, domain.HasCode(err, "unavailable.client_not_built"), "%v", err)
}

// An app named client under the default scope would be @arbor/client: the
// client's name. Such an app, or one whose name is not an npm name, is
// refused at release (req.invalid.params on app), never released without
// a package; under another scope the name is free.
func TestBuild_AnAppThatCannotBeAPackageIsRefused(t *testing.T) {
	_, ok := usecase.PackageName("", "client")
	assert.False(t, ok)
	name, ok := usecase.PackageName("@acme", "client")
	assert.True(t, ok)
	assert.Equal(t, "@acme/client", name)
	_, ok = usecase.PackageName("", "Care App")
	assert.False(t, ok, "not an npm name")

	e, _, arts := registryEnv(t)
	manifest := strings.Replace(manifestJSON, `"app": "care"`, `"app": "client"`, 1)
	b := usecase.Build{Builder: &fakeBuilder{out: usecase.BuilderOutput{Manifest: json.RawMessage(manifest), Bundle: []byte("js-c")}},
		Coord: e.cat, Clock: e.clock, TempDir: t.TempDir(), Packager: tgzPackager{}, Artifacts: arts}
	_, err := b.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "js-c"}, Release: true, Version: "1.0.0"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid.params"), "%v", err)
	assert.Equal(t, "app", domain.As(err).Details[0].Field)
	assert.Equal(t, "package_name", domain.As(err).Details[0].Code)
	_, err = e.cat.GetRelease(context.Background(), "client", "1.0.0")
	assert.True(t, domain.HasCode(err, "not_found"), "nothing was released: %v", err)

	res, err := b.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "js-c"}, Release: true, Version: "1.0.0", Scope: "@acme"})
	require.NoError(t, err)
	require.True(t, res.OK)
	assert.Equal(t, "@acme/client", res.Release.Package.Name)
}
