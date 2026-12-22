package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The version and contract rules a release obeys (docs/2026-10-10-design-application.md
// §4), for Release and Publish alike:
//
//  1. The same digest under a version the app already released reuses
//     that release.
//  2. Another digest under a released version is conflict.version_taken
//     (catalog.VersionTaken): a release never changes. No force. The
//     refusal names the lowest version the release could take instead (a
//     detail on version, code next): rule 4 run against the line's newest
//     release, the next patch of it when the contract is unchanged, else
//     the next line (with the declaration diff), and so on through the
//     lines already released, so one refusal says what the next deploy
//     must be.
//  3. The version is semver (domain.IsValidVersion), else req.invalid.params
//     on version.
//  4. The contract: skipped for a -dev.N prerelease. L is the highest
//     released version that is not a dev build in the new version's line (the
//     same major, below 1.0 the same major.minor); when L's build has another
//     contract hash, the release is conflict.contract_changed, its details
//     the lowest version that would be accepted (domain.NextVersionLine) and
//     the declaration diff from L (catalog.DiffDeclarations, as JSON). A new
//     line takes any contract.
//
// The store re-checks rule 2 at write time, so two publishes racing for one
// version never both land.

// PackageJSON is the file a build's version is read from when the command
// names none: package.json at the sources' root.
const PackageJSON = "package.json"

// DefaultDevBase is a dev build's base when neither the command nor
// package.json carries a version.
const DefaultDevBase = "0.1.0"

// packageVersion is the version package.json at the root of files carries
// ("" when there is no such file or it has no version). A file that is not
// JSON, or a version that is not a string, is req.invalid.params on version.
func packageVersion(files map[string]string) (string, error) {
	src, ok := files[PackageJSON]
	if !ok {
		return "", nil
	}
	var pkg struct {
		Version *json.RawMessage `json:"version"`
	}
	if err := json.Unmarshal([]byte(src), &pkg); err != nil {
		return "", domain.Invalid("invalid package.json", domain.FieldDetail("version", "format.json", "package.json is not JSON: "+err.Error()))
	}
	if pkg.Version == nil {
		return "", nil
	}
	var v string
	if err := json.Unmarshal(*pkg.Version, &v); err != nil {
		return "", domain.Invalid("invalid package.json", domain.FieldDetail("version", "format.semver", "package.json's version is not a string"))
	}
	return v, nil
}

// DevUnlessVersioned reports whether a publish of files that wants a real
// release when it can (arbor run, --app at boot, the console's release,
// arbortest) is a dev build: true unless the sources carry a package.json
// with a version.
func DevUnlessVersioned(files map[string]string) bool {
	v, err := packageVersion(files)
	return err != nil || v == ""
}

// versionDetails is the command's version checks that need no build: a
// release (Release or Publish) needs a version from the command, from
// package.json, or a dev build; a version given must be semver; a dev
// build's base must be a release (no prerelease).
func versionDetails(cmd BuildCmd) []domain.Detail {
	if !cmd.Release && !cmd.Publish {
		return nil
	}
	v := cmd.Version
	if v == "" {
		pv, err := packageVersion(cmd.Files)
		if err != nil {
			return domain.As(err).Details
		}
		v = pv
	}
	switch {
	case v == "" && !cmd.Dev:
		return []domain.Detail{domain.FieldDetail("version", "required", "a release carries the project's version: give one, or a package.json with a version, or publish a dev build")}
	case v == "":
		return nil
	case !domain.IsValidVersion(v):
		return domain.As(domain.ParseVersion(v)).Details
	case cmd.Dev && strings.Contains(v, "-"):
		return []domain.Detail{domain.FieldDetail("version", "format.semver", fmt.Sprintf("%q: a dev build's base is a release version with no prerelease", v))}
	}
	return nil
}

// releaseVersion decides the version a release of digest (manifest m) takes
// for cmd, and checks the rules against the app's releases: the version, and
// reused when the app already released it with this digest. Called after
// versionDetails passed.
func (u Build) releaseVersion(ctx context.Context, cmd BuildCmd, m domain.Manifest, digest string) (string, bool, error) {
	v := cmd.Version
	if v == "" {
		v, _ = packageVersion(cmd.Files)
	}
	rels, err := u.Coord.ListReleases(ctx, m.App)
	if err != nil {
		return "", false, err
	}
	if cmd.Dev {
		if v == "" {
			v = DefaultDevBase
		}
		top, topDigest := 0, ""
		for _, r := range rels {
			if base, n, ok := domain.IsDevVersion(r.Version); ok && base == v && n > top {
				top, topDigest = n, r.Digest
			}
		}
		if top > 0 && topDigest == digest {
			return domain.DevVersion(v, top), true, nil
		}
		return domain.DevVersion(v, top+1), false, nil
	}
	for _, r := range rels {
		if r.Version == v {
			reused, err := catalog.CheckReleaseVersion(r, true, digest)
			if err != nil && domain.HasCode(err, catalog.CodeVersionTaken) {
				err = u.nameNextVersion(ctx, err, rels, v, m)
			}
			return v, reused, err
		}
	}
	if err := u.checkContract(ctx, rels, v, m); err != nil {
		return "", false, err
	}
	return v, false, nil
}

// checkContract is rule 4 for a new release v of manifest m.
func (u Build) checkContract(ctx context.Context, rels []catalog.Release, v string, m domain.Manifest) error {
	if _, _, dev := domain.IsDevVersion(v); dev {
		return nil
	}
	line := newestOfLine(rels, v)
	if line == nil {
		return nil // a new line
	}
	prev, changed, err := u.contractChanged(ctx, m, *line)
	if err != nil || !changed {
		return err
	}
	next := domain.NextVersionLine(v)
	diff, err := declarationDiff(prev, m, line.Version)
	if err != nil {
		return err
	}
	return domain.Conflict(catalog.CodeContractChanged,
		fmt.Sprintf("%s %s changes the contract of %s: what clients bind to changed, so it starts a new line (%s or later)", m.App, v, line.Version, next)).
		WithRetryable(false).
		WithDetails(
			domain.Detail{Field: "version", Code: "contract_changed", Message: fmt.Sprintf("the contract changed since %s: release it as %s or later", line.Version, next), Value: next},
			diff,
		)
}

// nameNextVersion is rule 2's refusal (taken: conflict.version_taken for v)
// with the lowest version the release of m could take instead: from v's
// line, the next patch of the line's newest release when the contract is
// unchanged since it, else the next line, checked the same way when the app
// already released in it. The diff detail is the change from v's line.
func (u Build) nameNextVersion(ctx context.Context, taken error, rels []catalog.Release, v string, m domain.Manifest) error {
	var diff *domain.Detail
	cur, next := v, ""
	for range len(rels) + 1 {
		line := newestOfLine(rels, cur)
		if line == nil {
			next = cur // a line the app never released takes any contract
			break
		}
		prev, changed, err := u.contractChanged(ctx, m, *line)
		if err != nil {
			return err
		}
		if !changed {
			next = nextPatch(rels, line.Version)
			break
		}
		if diff == nil {
			d, err := declarationDiff(prev, m, line.Version)
			if err != nil {
				return err
			}
			diff = &d
		}
		cur = domain.NextVersionLine(line.Version)
	}
	if next == "" {
		next = cur
	}
	out := domain.Conflict(catalog.CodeVersionTaken,
		fmt.Sprintf("%s %s is already released with another build: release it as %s (a release never changes)", m.App, v, next)).
		WithRetryable(false).
		WithDetails(domain.As(taken).Details...).
		WithDetails(domain.Detail{Field: "version", Code: "next", Message: "the lowest version this build would be released under", Value: next})
	if diff != nil {
		out = out.WithDetails(*diff)
	}
	return out
}

// newestOfLine is the highest released version of v's line that is not a
// dev build (nil: the app never released in the line).
func newestOfLine(rels []catalog.Release, v string) *catalog.Release {
	var line *catalog.Release
	for i := range rels {
		r := rels[i]
		if _, _, dev := domain.IsDevVersion(r.Version); dev || !domain.IsValidVersion(r.Version) || !domain.SameVersionLine(r.Version, v) {
			continue
		}
		if line == nil || domain.CompareVersions(r.Version, line.Version) > 0 {
			line = &r
		}
	}
	return line
}

// nextPatch is the lowest release version above v the app has not
// released: v's own version for a prerelease ("1.0.0-rc.1" -> "1.0.0"),
// else the next patch.
func nextPatch(rels []catalog.Release, v string) string {
	released := map[string]bool{}
	for _, r := range rels {
		released[r.Version] = true
	}
	core, pre, _ := strings.Cut(v, "-")
	major, minor, patch := domain.VersionMajor(v), domain.VersionMinor(v), 0
	if parts := strings.SplitN(core, ".", 3); len(parts) == 3 {
		patch, _ = strconv.Atoi(parts[2])
	}
	if pre == "" {
		patch++
	}
	next := fmt.Sprintf("%d.%d.%d", major, minor, patch)
	for released[next] {
		patch++
		next = fmt.Sprintf("%d.%d.%d", major, minor, patch)
	}
	return next
}

// contractChanged reports whether m's contract differs from the build
// released as line, and that build's manifest.
func (u Build) contractChanged(ctx context.Context, m domain.Manifest, line catalog.Release) (domain.Manifest, bool, error) {
	b, err := u.Coord.GetBuild(ctx, m.App, line.Digest)
	if err != nil {
		return domain.Manifest{}, false, err
	}
	prev, err := decodeManifest(b.Manifest)
	if err != nil {
		return domain.Manifest{}, false, err
	}
	was := b.Contract
	if was == "" {
		was = domain.ContractOf(prev).Hash()
	}
	return prev, was != domain.ContractOf(m).Hash(), nil
}

// declarationDiff is the diff detail of a contract change from the release
// version (whose manifest is prev).
func declarationDiff(prev, m domain.Manifest, version string) (domain.Detail, error) {
	diff, err := json.Marshal(catalog.DiffDeclarations(prev, m))
	if err != nil {
		return domain.Detail{}, domain.Internal("encode declaration diff", err)
	}
	return domain.Detail{Field: "diff", Code: "declaration_diff", Message: "what the declarations changed, from " + version, Value: string(diff)}, nil
}
