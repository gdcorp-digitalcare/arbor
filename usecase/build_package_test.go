package usecase_test

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A release carries its package (docs/2026-10-10-design-application.md §8): the build
// use case generates it from the release's manifest, writes the tarball
// into the node's ArtifactStore under the catalog's home for the app, and
// records its name, ref, integrity and size on the release. A reused
// release writes nothing.

type fakePackager struct {
	calls []string // name@version
}

func (p *fakePackager) Pack(m domain.Manifest, name, version string) ([]byte, error) {
	p.calls = append(p.calls, name+"@"+version)
	return []byte("tgz:" + m.App + ":" + name + ":" + version), nil
}

func packageBuild(t *testing.T, e *env, p *fakePackager, arts domain.ArtifactStore, artifact string, cmd usecase.BuildCmd) (usecase.BuildResult, error) {
	t.Helper()
	b := usecase.Build{Builder: &fakeBuilder{out: usecase.BuilderOutput{Manifest: json.RawMessage(manifestJSON), Bundle: []byte(artifact)}},
		Coord: e.cat, Clock: e.clock, TempDir: t.TempDir(), Artifacts: arts}
	if p != nil {
		b.Packager = p
	}
	cmd.Entry = "app.ts"
	if cmd.Files == nil {
		cmd.Files = map[string]string{}
	}
	cmd.Files["app.ts"] = artifact
	return b.Do(as(employee), cmd)
}

func sri(b []byte) string {
	sum := sha512.Sum512(b)
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

func TestBuild_AReleaseCarriesItsPackage(t *testing.T) {
	e := newEnv(t)
	p := &fakePackager{}
	arts := memory.NewArtifactStore()

	res, err := packageBuild(t, e, p, arts, "js-1", usecase.BuildCmd{Publish: true, Version: "1.0.0"})
	require.NoError(t, err)
	require.True(t, res.OK, "%v", res.Diagnostics)
	want := []byte("tgz:care:@arbor/care:1.0.0")
	assert.Equal(t, []string{"@arbor/care@1.0.0"}, p.calls, "the package is @arbor/<app> by default, at the release's version")
	pkg := res.Release.Package
	assert.Equal(t, "@arbor/care", pkg.Name)
	assert.Equal(t, sri(want), pkg.Integrity)
	assert.EqualValues(t, len(want), pkg.Size)
	require.NotEmpty(t, pkg.Ref)
	art, data, err := arts.Get(context.Background(), catalog.PackageHome("care"), pkg.Ref)
	require.NoError(t, err, "the tarball is in the artifact store under the catalog's home")
	assert.Equal(t, want, data)
	assert.Equal(t, "application/gzip", art.Mime)
	rel, err := e.cat.GetRelease(context.Background(), "care", "1.0.0")
	require.NoError(t, err)
	assert.Equal(t, pkg, rel.Package, "the release records it")

	// the same build under the same version: the release is reused, nothing is packed
	again, err := packageBuild(t, e, p, arts, "js-1", usecase.BuildCmd{Publish: true, Version: "1.0.0"})
	require.NoError(t, err)
	assert.True(t, again.Release.Reused)
	assert.Len(t, p.calls, 1, "a reused release writes nothing")
	assert.Equal(t, pkg, again.Release.Package, "and carries the package it has")

	// Release (no publish) packs too, under the project's scope
	rel2, err := packageBuild(t, e, p, arts, "js-2", usecase.BuildCmd{Release: true, Version: "1.1.0", Scope: "@acme"})
	require.NoError(t, err)
	assert.Equal(t, "@acme/care", rel2.Release.Package.Name)
	again2, err := packageBuild(t, e, p, arts, "js-2", usecase.BuildCmd{Release: true, Version: "1.1.0", Scope: "@acme"})
	require.NoError(t, err)
	assert.True(t, again2.Release.Reused)
	assert.Equal(t, rel2.Release.Package, again2.Release.Package)

	// a dev prerelease is a release: it has a package
	dev, err := packageBuild(t, e, p, arts, "js-3", usecase.BuildCmd{Publish: true, Dev: true})
	require.NoError(t, err)
	assert.Equal(t, "0.1.0-dev.1", dev.Release.Version)
	assert.Equal(t, "@acme/care", dev.Release.Package.Name, "no scope given: the app's newest release's")
	assert.Equal(t, []string{"@arbor/care@1.0.0", "@acme/care@1.1.0", "@acme/care@0.1.0-dev.1"}, p.calls)

	// a save packs nothing
	save, err := packageBuild(t, e, p, arts, "js-4", usecase.BuildCmd{})
	require.NoError(t, err)
	assert.Nil(t, save.Release)
	assert.Len(t, p.calls, 3)
}

func TestBuild_TheScopeIsAnNpmScope(t *testing.T) {
	e := newEnv(t)
	for _, bad := range []string{"acme", "@Acme", "@", "@a/b", "@.x", "@_x", "@a b"} {
		_, err := packageBuild(t, e, &fakePackager{}, memory.NewArtifactStore(), "js", usecase.BuildCmd{Publish: true, Version: "1.0.0", Scope: bad})
		require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%q: %v", bad, err)
		assert.Equal(t, "scope", domain.As(err).Details[0].Field, bad)
	}
	for _, ok := range []string{"@arbor", "@my-org", "@a.b_c~d", "@x1"} {
		res, err := packageBuild(t, e, &fakePackager{}, memory.NewArtifactStore(), "js-"+ok, usecase.BuildCmd{Release: true, Dev: true, Scope: ok})
		require.NoError(t, err, ok)
		assert.Equal(t, ok+"/care", res.Release.Package.Name)
	}
}

func TestBuild_WithoutAPackagerTheReleaseHasNoPackage(t *testing.T) {
	e := newEnv(t)
	res, err := packageBuild(t, e, nil, nil, "js", usecase.BuildCmd{Publish: true, Version: "1.0.0"})
	require.NoError(t, err)
	assert.True(t, res.Release.Package.IsZero())
}

// A release whose caller names no scope (the console's release, arbor run,
// anything that does not read arbor.yaml) takes the scope of the app's
// newest release's package, so it lands beside the project's packages
// rather than under @arbor (field report 2026-10-28, finding 3).
func TestBuild_NoScopeTakesTheAppsExistingScope(t *testing.T) {
	e := newEnv(t)
	p := &fakePackager{}
	arts := memory.NewArtifactStore()
	_, err := packageBuild(t, e, p, arts, "js-1", usecase.BuildCmd{Release: true, Version: "0.1.0", Scope: "@acme"})
	require.NoError(t, err)

	res, err := packageBuild(t, e, p, arts, "js-2", usecase.BuildCmd{Release: true, Version: "0.1.1"})
	require.NoError(t, err)
	assert.Equal(t, "@acme/care", res.Release.Package.Name, "the app's existing scope, not the default")
	dev, err := packageBuild(t, e, p, arts, "js-3", usecase.BuildCmd{Publish: true, Dev: true})
	require.NoError(t, err)
	assert.Equal(t, "@acme/care", dev.Release.Package.Name, "a dev build too")

	e.clock.Advance(time.Minute)
	_, err = packageBuild(t, e, p, arts, "js-4", usecase.BuildCmd{Release: true, Version: "0.1.2", Scope: "@other"})
	require.NoError(t, err)
	e.clock.Advance(time.Minute)
	res, err = packageBuild(t, e, p, arts, "js-5", usecase.BuildCmd{Release: true, Version: "0.1.3"})
	require.NoError(t, err)
	assert.Equal(t, "@other/care", res.Release.Package.Name, "the newest release's scope")

	fresh, err := packageBuild(t, newEnv(t), p, arts, "js-6", usecase.BuildCmd{Release: true, Version: "0.1.0"})
	require.NoError(t, err)
	assert.Equal(t, "@arbor/care", fresh.Release.Package.Name, "an app with no release takes the default")
}
