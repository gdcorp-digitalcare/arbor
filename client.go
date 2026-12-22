package arbor

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/tsgen"
	"github.com/loaapp/arbor/usecase"
)

// clientFiles is @arbor/client as the registry serves it
// (docs/2026-10-10-design-application.md §8): the built dist (make client; only
// dist/README.md is committed, so the pattern always matches), its
// package.json and its README. The node packs it once at boot.
//
//go:embed client/dist client/package.json client/README.md
var clientFiles embed.FS

// clientPlaceholder is the committed file in client/dist, not part of the
// package.
const clientPlaceholder = "README.md"

// ClientVersion is the version of the @arbor/client this binary carries
// (client/package.json): the generated packages' peer is its caret range.
func ClientVersion() string {
	v, _ := clientManifest(clientFiles)
	return v.Version
}

// clientRange is the generated packages' range on the client.
func clientRange() string { return "^" + ClientVersion() }

type clientPackageJSON struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func clientManifest(fsys fs.FS) (clientPackageJSON, error) {
	raw, err := fs.ReadFile(fsys, "client/package.json")
	if err != nil {
		return clientPackageJSON{}, err
	}
	var pkg clientPackageJSON
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return clientPackageJSON{}, fmt.Errorf("client/package.json: %w", err)
	}
	return pkg, nil
}

// packClient packs the client in fsys (rooted above client/) as an npm
// tarball, deterministically: package.json, README.md and every file of
// dist but its placeholder. Built is false when dist holds nothing else.
func packClient(fsys fs.FS) (usecase.ServedPackage, error) {
	pkg, err := clientManifest(fsys)
	if err != nil {
		return usecase.ServedPackage{}, err
	}
	out := usecase.ServedPackage{Name: pkg.Name, Version: pkg.Version}
	files := map[string][]byte{}
	err = fs.WalkDir(fsys, "client/dist", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(p, "client/")
		if rel == path.Join("dist", clientPlaceholder) {
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		files[rel] = data
		return nil
	})
	if err != nil {
		return usecase.ServedPackage{}, err
	}
	if len(files) == 0 {
		return out, nil
	}
	for _, name := range []string{"package.json", "README.md"} {
		data, err := fs.ReadFile(fsys, "client/"+name)
		if err != nil {
			return usecase.ServedPackage{}, err
		}
		files[name] = data
	}
	tgz, err := tsgen.Tarball(files)
	if err != nil {
		return usecase.ServedPackage{}, err
	}
	out.Built, out.Tarball, out.Integrity, out.Manifest = true, tgz, usecase.Integrity(tgz), json.RawMessage(files["package.json"])
	return out, nil
}

// servedClient is the embedded client packed, at the node's boot time.
func servedClient(now time.Time) (usecase.ServedPackage, error) {
	pkg, err := packClient(clientFiles)
	if err != nil {
		return usecase.ServedPackage{}, err
	}
	pkg.CreatedAt = now
	return pkg, nil
}

// tsgenPackager is the build's Packager: script/tsgen's generator and
// tarball, bound to the client this binary serves.
type tsgenPackager struct{ clientRange string }

func (p tsgenPackager) Pack(m domain.Manifest, name, version string) ([]byte, error) {
	files, err := tsgen.Package(tsgen.PackageInput{Manifest: m, Name: name, Version: version, ClientRange: p.clientRange})
	if err != nil {
		return nil, err
	}
	return tsgen.Tarball(files)
}
