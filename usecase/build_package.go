package usecase

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// A release's package (docs/2026-10-10-design-application.md §8): at release the build
// generates the app's npm package from the release's manifest (its contract
// as types over @arbor/client), packs it deterministically, writes the
// tarball into the node's ArtifactStore under the catalog's home for the
// app (catalog.PackageHome), and records it on the release
// (catalog.Release.Package). A reused release writes nothing: it has its
// package.

// Packager generates an app's package and packs it as an npm tarball:
// script/tsgen (Package and Tarball), wired by the root with the range of
// @arbor/client the node serves. The same input gives the same bytes.
type Packager interface {
	Pack(m domain.Manifest, name, version string) ([]byte, error)
}

// DefaultPackageScope is a package's scope when the project names none
// (arbor.yaml's scope).
const DefaultPackageScope = "@arbor"

// PackageMime is a package tarball's media type in the ArtifactStore.
const PackageMime = "application/gzip"

// scopeRE is an npm scope: @ and a lowercase, URL-safe name that does not
// start with . or _.
var scopeRE = regexp.MustCompile(`^@[a-z0-9~-][a-z0-9._~-]*$`)

// maxPackageName is npm's bound on a package name.
const maxPackageName = 214

// ValidPackageScope reports an npm scope ("@arbor", "@my-org").
func ValidPackageScope(s string) bool { return scopeRE.MatchString(s) && len(s) < maxPackageName }

// PackageName is app's package under scope ("" = DefaultPackageScope); ok
// is false when app is not an app's name (domain.ValidAppName: every name
// the rule admits is an npm package name's part, so the rule is the whole
// check of the part), when the scope makes the name longer than npm's
// bound, and for the client's own name (an app named client under @arbor),
// which the registry serves.
func PackageName(scope, app string) (string, bool) {
	if scope == "" {
		scope = DefaultPackageScope
	}
	name := scope + "/" + app
	return name, domain.ValidAppName(app) && len(name) <= maxPackageName && name != ClientPackageName
}

// scopeDetails is the command's scope check.
func scopeDetails(cmd BuildCmd) []domain.Detail {
	if cmd.Scope == "" || ValidPackageScope(cmd.Scope) {
		return nil
	}
	return []domain.Detail{domain.FieldDetail("scope", "format.npm_scope",
		fmt.Sprintf("%q is not an npm scope: @ and a lowercase name of letters, digits, -, ., _ and ~, not starting with . or _", cmd.Scope))}
}

// Integrity is data's subresource integrity as npm writes it:
// sha512-<base64>.
func Integrity(data []byte) string {
	sum := sha512.Sum512(data)
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

// pack generates and stores the package of a release of m at version: the
// zero PackageRef when the node packs none (no Packager or no
// ArtifactStore); an app whose name cannot be a package's is refused
// (req.invalid.params on app), never released without one.
func (u Build) pack(ctx context.Context, m domain.Manifest, scope, version string) (catalog.PackageRef, error) {
	if u.Packager == nil || u.Artifacts == nil {
		return catalog.PackageRef{}, nil
	}
	if scope == "" {
		var err error
		if scope, err = u.existingScope(ctx, m.App); err != nil {
			return catalog.PackageRef{}, err
		}
	}
	name, ok := PackageName(scope, m.App)
	if !ok {
		return catalog.PackageRef{}, domain.Invalid("the app cannot be released: its package would not be an npm package",
			domain.FieldDetail("app", "package_name", fmt.Sprintf("%q under %s would be %s: a package's name is at most %d characters and not the client's (%s)", m.App, scopeOr(scope), name, maxPackageName, ClientPackageName)))
	}
	tgz, err := u.Packager.Pack(m, name, version)
	if err != nil {
		return catalog.PackageRef{}, domain.Internal("generate the package", err)
	}
	art, err := u.Artifacts.Put(ctx, catalog.PackageHome(m.App), PackageMime, tgz, domain.IdentityFrom(ctx).Subject, u.Clock.Now())
	if err != nil {
		return catalog.PackageRef{}, err
	}
	return catalog.PackageRef{Name: name, Ref: art.Ref, Integrity: Integrity(tgz), Size: int64(len(tgz))}, nil
}

// existingScope is the scope of app's newest release's package ("" when
// no release has one): what a release whose caller names no scope takes.
func (u Build) existingScope(ctx context.Context, app string) (string, error) {
	rels, err := u.Coord.ListReleases(ctx, app)
	if err != nil {
		return "", err
	}
	var newest *catalog.Release
	for i := range rels {
		if rels[i].Package.IsZero() {
			continue
		}
		if newest == nil || !rels[i].CreatedAt.Before(newest.CreatedAt) {
			newest = &rels[i]
		}
	}
	if newest == nil {
		return "", nil
	}
	scope, _, ok := strings.Cut(newest.Package.Name, "/")
	if !ok || !ValidPackageScope(scope) {
		return "", nil
	}
	return scope, nil
}

// scopeOr is scope, or the default when empty.
func scopeOr(scope string) string {
	if scope == "" {
		return DefaultPackageScope
	}
	return scope
}
