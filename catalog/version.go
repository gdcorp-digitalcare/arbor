package catalog

import (
	"fmt"
	"sort"

	"github.com/loaapp/arbor/domain"
)

// The version rules' codes (docs/2026-10-10-design-application.md §4).
const (
	// CodeVersionTaken: the app already released this version with another
	// build. Not retryable; the publisher bumps the version.
	CodeVersionTaken = "conflict.version_taken"
	// CodeContractChanged: the build's contract differs from the latest
	// release of the version's line; the version must start a new line.
	CodeContractChanged = "conflict.contract_changed"
)

// VersionTaken is the refusal of a release under a version the app already
// released with another build: details name the version, the released
// digest and the given one.
func VersionTaken(app, version, released, given string) error {
	return domain.Conflict(CodeVersionTaken,
		fmt.Sprintf("%s %s is already released with another build: bump the version (a release never changes)", app, version)).
		WithRetryable(false).
		WithDetails(
			domain.Detail{Field: "version", Code: "taken", Message: "the version is released", Value: version},
			domain.Detail{Field: "released_digest", Message: "the build released under it", Value: released},
			domain.Detail{Field: "digest", Message: "the build given", Value: given},
		)
}

// CheckVersion is every store's check of the version a release is created
// under: semver (domain.ParseVersion), else req.invalid.params on version.
// The store picks none, so an empty one is refused rather than stored.
func CheckVersion(v string) error { return domain.ParseVersion(v) }

// CheckReleaseVersion is a release's check against the release the app
// already has under its version (ok false: none): the same digest reuses it
// (reused true), another is VersionTaken.
func CheckReleaseVersion(existing Release, ok bool, digest string) (reused bool, err error) {
	if !ok {
		return false, nil
	}
	if existing.Digest == digest {
		return true, nil
	}
	return false, VersionTaken(existing.App, existing.Version, existing.Digest, digest)
}

// SortReleases orders releases by app, then version by semver precedence,
// the order every store lists them in.
func SortReleases(rels []Release) {
	sort.SliceStable(rels, func(i, j int) bool {
		if rels[i].App != rels[j].App {
			return rels[i].App < rels[j].App
		}
		if c := domain.CompareVersions(rels[i].Version, rels[j].Version); c != 0 {
			return c < 0
		}
		return rels[i].Version < rels[j].Version
	})
}
