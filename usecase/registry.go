package usecase

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The node's package registry (docs/2026-10-10-design-application.md §8): read-only,
// the subset npm needs. An app's package is every release whose package the
// name names (Release.Package.Name), dev prereleases included; its
// dist-tags are the app's labels (a label names a revision, its tag is that
// revision's release version); its tarballs are in the node's
// ArtifactStore. @arbor/client is the node's own, packed at boot from the
// client embedded in the binary.

// ClientPackageName is the client's package: the registry serves it from the
// node, and no app's package may take its name (PackageName).
const ClientPackageName = "@arbor/client"

// CodeClientNotBuilt is the registry's answer for @arbor/client when the
// binary was built without the client (make client).
const CodeClientNotBuilt = "unavailable.client_not_built"

// ServedPackage is a package the node serves from memory: @arbor/client,
// packed at boot. Built is false when the binary carries no built client.
type ServedPackage struct {
	Name, Version string
	Built         bool
	Tarball       []byte
	Integrity     string
	Manifest      json.RawMessage // its package.json
	CreatedAt     time.Time
}

// Packument is a package as npm reads it: its versions and dist-tags.
type Packument struct {
	Name     string
	DistTags map[string]string
	Versions []PackumentVersion // semver order
}

// PackumentVersion is one version: its manifest (the tarball's
// package.json), the tarball's integrity and sha1, when it was released.
type PackumentVersion struct {
	Version   string
	Manifest  json.RawMessage
	Integrity string
	Shasum    string
	CreatedAt time.Time
}

// RegistryCatalog is what the registry reads of the catalog.
type RegistryCatalog interface {
	ListReleases(ctx context.Context, app string) ([]catalog.Release, error)
	ListLabels(ctx context.Context, app string) ([]catalog.Label, error)
	GetRevision(ctx context.Context, app string, number int) (catalog.Revision, error)
}

// Registry answers the registry's reads.
type Registry struct {
	Catalog   RegistryCatalog
	Artifacts domain.ArtifactStore
	Client    ServedPackage
	// Manifests caches what a tarball says (its package.json and sha1) by
	// its ref: a tarball never changes. nil reads the tarball every time.
	Manifests *PackageManifests
}

// PackageManifests is the registry's cache of tarball manifests by ref.
type PackageManifests struct{ m sync.Map }

type tarballFacts struct {
	manifest json.RawMessage
	shasum   string
}

func notFoundPackage(name string) error { return domain.NotFound("package", name) }

func clientNotBuilt() error {
	return domain.New(CodeClientNotBuilt, "this node's binary was built without @arbor/client: build it with make client (make build does), then restart the node").
		WithRetryable(false)
}

// Packument is name's packument: not_found.package when the node has no
// such package.
func (r Registry) Packument(ctx context.Context, name string) (Packument, error) {
	if name == ClientPackageName {
		return r.clientPackument()
	}
	app, rels, err := r.releasesOf(ctx, name)
	if err != nil {
		return Packument{}, err
	}
	out := Packument{Name: name, DistTags: map[string]string{}, Versions: make([]PackumentVersion, 0, len(rels))}
	released := map[string]bool{}
	for _, rel := range rels {
		facts, err := r.facts(ctx, app, rel.Package)
		if err != nil {
			return Packument{}, err
		}
		released[rel.Version] = true
		out.Versions = append(out.Versions, PackumentVersion{Version: rel.Version, Manifest: facts.manifest,
			Integrity: rel.Package.Integrity, Shasum: facts.shasum, CreatedAt: rel.CreatedAt})
	}
	labels, err := r.Catalog.ListLabels(ctx, app)
	if err != nil {
		return Packument{}, err
	}
	for _, l := range labels {
		rev, err := r.Catalog.GetRevision(ctx, app, l.Revision)
		if domain.HasCode(err, "not_found") {
			continue
		}
		if err != nil {
			return Packument{}, err
		}
		if released[rev.ReleaseVersion] {
			out.DistTags[l.Label] = rev.ReleaseVersion
		}
	}
	return out, nil
}

// Tarball is the bytes of file (<name>-<version>.tgz, name without its
// scope) of package name, with its integrity.
func (r Registry) Tarball(ctx context.Context, name, file string) ([]byte, string, error) {
	_, base, _ := strings.Cut(name, "/")
	version, ok := strings.CutPrefix(file, base+"-")
	if ok {
		version, ok = strings.CutSuffix(version, ".tgz")
	}
	if !ok || version == "" {
		return nil, "", notFoundPackage(name + "/-/" + file)
	}
	if name == ClientPackageName {
		if !r.Client.Built {
			return nil, "", clientNotBuilt()
		}
		if version != r.Client.Version {
			return nil, "", notFoundPackage(name + "@" + version)
		}
		return r.Client.Tarball, r.Client.Integrity, nil
	}
	app, rels, err := r.releasesOf(ctx, name)
	if err != nil {
		return nil, "", err
	}
	for _, rel := range rels {
		if rel.Version != version {
			continue
		}
		_, data, err := r.Artifacts.Get(ctx, catalog.PackageHome(app), rel.Package.Ref)
		if err != nil {
			return nil, "", err
		}
		return data, rel.Package.Integrity, nil
	}
	return nil, "", notFoundPackage(name + "@" + version)
}

func (r Registry) clientPackument() (Packument, error) {
	c := r.Client
	if !c.Built {
		return Packument{}, clientNotBuilt()
	}
	sum := sha1.Sum(c.Tarball)
	return Packument{Name: c.Name, DistTags: map[string]string{catalog.LabelLatest: c.Version},
		Versions: []PackumentVersion{{Version: c.Version, Manifest: c.Manifest, Integrity: c.Integrity,
			Shasum: hex.EncodeToString(sum[:]), CreatedAt: c.CreatedAt}}}, nil
}

// releasesOf is the app name names (@<scope>/<app>) and its releases whose
// package is name, in semver order; not_found.package when there are none.
func (r Registry) releasesOf(ctx context.Context, name string) (string, []catalog.Release, error) {
	scope, app, ok := strings.Cut(name, "/")
	if !ok || !strings.HasPrefix(scope, "@") || app == "" || strings.Contains(app, "/") {
		return "", nil, notFoundPackage(name)
	}
	all, err := r.Catalog.ListReleases(ctx, app)
	if err != nil {
		return "", nil, err
	}
	var rels []catalog.Release
	for _, rel := range all {
		if !rel.Package.IsZero() && rel.Package.Name == name {
			rels = append(rels, rel)
		}
	}
	if len(rels) == 0 {
		return "", nil, notFoundPackage(name)
	}
	sort.SliceStable(rels, func(i, j int) bool { return domain.CompareVersions(rels[i].Version, rels[j].Version) < 0 })
	return app, rels, nil
}

// facts is what pkg's tarball says: its package.json and its sha1.
func (r Registry) facts(ctx context.Context, app string, pkg catalog.PackageRef) (tarballFacts, error) {
	if r.Manifests != nil {
		if f, ok := r.Manifests.m.Load(pkg.Ref); ok {
			return f.(tarballFacts), nil
		}
	}
	_, data, err := r.Artifacts.Get(ctx, catalog.PackageHome(app), pkg.Ref)
	if err != nil {
		return tarballFacts{}, err
	}
	manifest, err := TarballManifest(data)
	if err != nil {
		return tarballFacts{}, domain.Internal("read the package's manifest", err)
	}
	sum := sha1.Sum(data)
	f := tarballFacts{manifest: manifest, shasum: hex.EncodeToString(sum[:])}
	if r.Manifests != nil {
		r.Manifests.m.Store(pkg.Ref, f)
	}
	return f, nil
}

// TarballManifest is package/package.json of an npm tarball.
func TarballManifest(tgz []byte) (json.RawMessage, error) {
	zr, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("no package/package.json in the tarball")
		}
		if err != nil {
			return nil, err
		}
		if h.Name != "package/package.json" {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(tr, 1<<20))
		if err != nil {
			return nil, err
		}
		if !json.Valid(raw) {
			return nil, errors.New("package.json is not JSON")
		}
		return raw, nil
	}
}
