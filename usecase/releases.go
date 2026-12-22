package usecase

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The reads behind the editor's builds rail and the app page's "Releases &
// revisions" (model.md §6 "Builds, releases, revisions"). Builds and
// sources are code and revisions carry settings: only operators
// (the route table's operators) read them. Every list is newest first.

// BuildRow is one build of an app and the releases that tag it.
type BuildRow struct {
	catalog.Build          // without Artifact, Source and SourceMap
	Releases      []string // ascending, by semver
}

// ListBuilds lists an app's builds, newest first.
type ListBuilds struct {
	Coord catalog.Store
}

// Do runs the query.
func (u ListBuilds) Do(ctx context.Context, app string) ([]BuildRow, error) {
	if err := requireApp(app); err != nil {
		return nil, err
	}
	builds, err := u.Coord.ListBuilds(ctx, app)
	if err != nil {
		return nil, err
	}
	rels, err := u.Coord.ListReleases(ctx, app)
	if err != nil {
		return nil, err
	}
	tags := map[string][]string{}
	for _, r := range rels {
		tags[r.Digest] = append(tags[r.Digest], r.Version)
	}
	out := make([]BuildRow, 0, len(builds))
	for i := len(builds) - 1; i >= 0; i-- {
		b := builds[i]
		out = append(out, BuildRow{Build: b, Releases: orStrings(tags[b.Digest])})
	}
	return out, nil
}

// ReleaseRow is one release with what uses it: the revisions of it, the
// labels on those revisions, and, when computed, how it stands
// against the current settings.
type ReleaseRow struct {
	catalog.Release
	Revisions []int    // ascending
	Labels    []string // sorted
	Check     *CheckCounts
}

// CheckCounts is a RevisionCheck in numbers: what would block a revision
// of the release with the current settings, and what would warn.
type CheckCounts struct {
	Blocking int `json:"blocking"`
	Warnings int `json:"warnings"`
}

// ReleasesChecked is how many of the newest releases ListReleases checks
// against the current settings (each check reads the release's build).
const ReleasesChecked = 20

// ListReleases lists an app's releases, highest version first; the highest
// ReleasesChecked carry their check against the current settings.
type ListReleases struct {
	// Settings is the configuration's walk, the components' sections
	// composed in (nil: the kernel's alone).
	Settings *domain.SettingsWalk
	Coord    catalog.Store
	// Capabilities lists the node's host modules and resource modules by
	// name (the requirements check's absent capabilities); nil: unknown,
	// none absent.
	Capabilities func() []string
	// Efforts is what the node knows of the reasoning levels a model
	// accepts (the price sheet's efforts): an agent whose reasoning its
	// model lacks is warned of (catalog.ReasoningWarnings). Nil: unknown,
	// no warning.
	Efforts catalog.EffortsFunc
}

// Do runs the query.
func (u ListReleases) Do(ctx context.Context, app string) ([]ReleaseRow, error) {
	if err := requireApp(app); err != nil {
		return nil, err
	}
	rels, err := u.Coord.ListReleases(ctx, app)
	if err != nil {
		return nil, err
	}
	idx, err := loadAppIndex(ctx, u.Coord, app)
	if err != nil {
		return nil, err
	}
	settings, err := currentSettings(ctx, u.Coord, app)
	if err != nil {
		return nil, err
	}
	prompts, err := appPrompts(ctx, u.Coord, app)
	if err != nil {
		return nil, err
	}
	out := make([]ReleaseRow, 0, len(rels))
	for i := len(rels) - 1; i >= 0; i-- {
		row := idx.releaseRow(rels[i])
		if len(out) < ReleasesChecked {
			m, err := buildManifest(ctx, u.Coord, app, rels[i].Digest)
			if err != nil {
				return nil, err
			}
			c, err := checkRevision(ctx, u.Coord, u.Settings, m, settings, prompts, capabilitiesOf(u.Capabilities), u.Efforts)
			if err != nil {
				return nil, err
			}
			row.Check = &CheckCounts{Blocking: len(c.Blocking), Warnings: len(c.Warnings)}
		}
		out = append(out, row)
	}
	return out, nil
}

// ReleaseDetail is one release with its manifest and how it stands against
// the current settings: the Needs panel's requirements and the publish
// check.
type ReleaseDetail struct {
	ReleaseRow
	Manifest        json.RawMessage
	SettingsVersion int // the current settings' version; 0 = none
	Requirements    catalog.AppRequirements
	Check           catalog.RevisionCheck
}

// GetRelease reads one release; version "" is the release the latest
// label's revision runs.
type GetRelease struct {
	// Settings is the configuration's walk, the components' sections
	// composed in (nil: the kernel's alone).
	Settings *domain.SettingsWalk
	Coord    catalog.Store
	// Capabilities lists the node's host modules and resource modules by
	// name (the requirements check's absent capabilities); nil: unknown,
	// none absent.
	Capabilities func() []string
	// Efforts is what the node knows of the reasoning levels a model
	// accepts (the price sheet's efforts): an agent whose reasoning its
	// model lacks is warned of (catalog.ReasoningWarnings). Nil: unknown,
	// no warning.
	Efforts catalog.EffortsFunc
}

// Do runs the query.
func (u GetRelease) Do(ctx context.Context, app string, version string) (ReleaseDetail, error) {
	if err := requireApp(app); err != nil {
		return ReleaseDetail{}, err
	}
	version, err := resolveRelease(ctx, u.Coord, app, version)
	if err != nil {
		return ReleaseDetail{}, err
	}
	rel, err := u.Coord.GetRelease(ctx, app, version)
	if err != nil {
		return ReleaseDetail{}, err
	}
	b, err := u.Coord.GetBuild(ctx, app, rel.Digest)
	if err != nil {
		return ReleaseDetail{}, err
	}
	m, err := decodeManifest(b.Manifest)
	if err != nil {
		return ReleaseDetail{}, err
	}
	idx, err := loadAppIndex(ctx, u.Coord, app)
	if err != nil {
		return ReleaseDetail{}, err
	}
	settings, err := currentSettings(ctx, u.Coord, app)
	if err != nil {
		return ReleaseDetail{}, err
	}
	prompts, err := appPrompts(ctx, u.Coord, app)
	if err != nil {
		return ReleaseDetail{}, err
	}
	check, err := checkRevision(ctx, u.Coord, u.Settings, m, settings, prompts, capabilitiesOf(u.Capabilities), u.Efforts)
	if err != nil {
		return ReleaseDetail{}, err
	}
	out := ReleaseDetail{ReleaseRow: idx.releaseRow(rel), Manifest: b.Manifest, SettingsVersion: settings.Version,
		Requirements: catalog.RequirementsOf(u.Settings, m, settings, prompts, capabilitiesOf(u.Capabilities)), Check: check}
	out.ReleaseRow.Check = &CheckCounts{Blocking: len(out.Check.Blocking), Warnings: len(out.Check.Warnings)}
	return out, nil
}

// ReleaseDiff is the declaration diff from release From to release To (From
// "": nothing before, everything is added).
type ReleaseDiff struct {
	App  string
	From string
	To   string
	Diff catalog.DeclarationDiff
}

// DiffReleases is the operator's change list (model.md §6: "the hint is
// the declaration diff"): what release To declares that From did not, did
// differently, or no longer does. To "" is the release latest runs; From
// nil is the release latest runs ("" when the app has no latest), From ""
// is nothing.
type DiffReleases struct {
	Coord catalog.Store
}

// Do runs the query.
func (u DiffReleases) Do(ctx context.Context, app string, to string, from *string) (ReleaseDiff, error) {
	if err := requireApp(app); err != nil {
		return ReleaseDiff{}, err
	}
	if from != nil && *from != "" && !domain.IsValidVersion(*from) {
		return ReleaseDiff{}, domain.Invalid("invalid release diff", domain.FieldDetail("from", "format.semver", "from is a release version, or empty for nothing"))
	}
	to, err := resolveRelease(ctx, u.Coord, app, to)
	if err != nil {
		return ReleaseDiff{}, err
	}
	toM, err := releaseManifest(ctx, u.Coord, app, to)
	if err != nil {
		return ReleaseDiff{}, err
	}
	f := ""
	if from != nil {
		f = *from
	} else if v, ok, err := latestRelease(ctx, u.Coord, app); err != nil {
		return ReleaseDiff{}, err
	} else if ok {
		f = v
	}
	var fromM domain.Manifest
	if f != "" {
		if fromM, err = releaseManifest(ctx, u.Coord, app, f); err != nil {
			return ReleaseDiff{}, err
		}
	}
	return ReleaseDiff{App: app, From: f, To: to, Diff: catalog.DiffDeclarations(fromM, toM)}, nil
}

// RevisionRow is one revision with the labels on it and how many running
// sessions pinned it.
type RevisionRow struct {
	catalog.Revision
	Labels          []catalog.Label // by label
	SessionsRunning int
}

// ListRevisions lists an app's revisions, newest first.
type ListRevisions struct {
	Coord   domain.Sessions // the sessions running each revision
	Catalog catalog.Store
}

// Do runs the query.
func (u ListRevisions) Do(ctx context.Context, app string) ([]RevisionRow, error) {
	if err := requireApp(app); err != nil {
		return nil, err
	}
	idx, err := loadAppIndex(ctx, u.Catalog, app)
	if err != nil {
		return nil, err
	}
	running, err := runningByRevision(ctx, u.Coord, app)
	if err != nil {
		return nil, err
	}
	out := make([]RevisionRow, 0, len(idx.revisions))
	for i := len(idx.revisions) - 1; i >= 0; i-- {
		r := idx.revisions[i]
		out = append(out, RevisionRow{Revision: r, Labels: idx.labelsOf(r.Number), SessionsRunning: running[r.Number]})
	}
	return out, nil
}

// ---- helpers ------------------------------------------------------------------

// resolveRelease is version, or for "" the release latest runs
// (not_found.label when the app has no latest).
func resolveRelease(ctx context.Context, coord catalog.Store, app string, version string) (string, error) {
	if version != "" {
		if err := domain.ParseVersion(version); err != nil {
			return "", err
		}
		return version, nil
	}
	v, ok, err := latestRelease(ctx, coord, app)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", domain.NotFound("label", app+"/"+catalog.LabelLatest)
	}
	return v, nil
}

func releaseManifest(ctx context.Context, coord interface {
	catalog.Releases
	catalog.Builds
}, app string, version string) (domain.Manifest, error) {
	rel, err := coord.GetRelease(ctx, app, version)
	if err != nil {
		return domain.Manifest{}, err
	}
	return buildManifest(ctx, coord, app, rel.Digest)
}

func buildManifest(ctx context.Context, coord catalog.Builds, app, digest string) (domain.Manifest, error) {
	b, err := coord.GetBuild(ctx, app, digest)
	if err != nil {
		return domain.Manifest{}, err
	}
	return decodeManifest(b.Manifest)
}

// decodeManifest reads a stored manifest without re-validating it: it was
// validated when built, and a rule that tightened later must not hide a
// release (as ListApps).
func decodeManifest(raw json.RawMessage) (domain.Manifest, error) {
	var m domain.Manifest
	if len(raw) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return domain.Manifest{}, domain.Internal("decode manifest", err)
	}
	return m, nil
}

// appIndex is an app's revisions and labels, for the rows above.
type appIndex struct {
	revisions []catalog.Revision // ascending
	labels    []catalog.Label
}

func loadAppIndex(ctx context.Context, coord catalog.Store, app string) (appIndex, error) {
	revs, err := coord.ListRevisions(ctx, app)
	if err != nil {
		return appIndex{}, err
	}
	ls, err := coord.ListLabels(ctx, app)
	if err != nil {
		return appIndex{}, err
	}
	return appIndex{revisions: revs, labels: ls}, nil
}

func (x appIndex) labelsOf(revision int) []catalog.Label {
	out := []catalog.Label{}
	for _, p := range x.labels {
		if p.Revision == revision {
			out = append(out, p)
		}
	}
	return out
}

func (x appIndex) releaseRow(r catalog.Release) ReleaseRow {
	row := ReleaseRow{Release: r, Revisions: []int{}, Labels: []string{}}
	for _, rev := range x.revisions {
		if rev.ReleaseVersion != r.Version {
			continue
		}
		row.Revisions = append(row.Revisions, rev.Number)
		for _, p := range x.labelsOf(rev.Number) {
			row.Labels = append(row.Labels, p.Label)
		}
	}
	sort.Strings(row.Labels)
	return row
}

// runningByRevision counts an app's running sessions by the revision they
// pinned.
func runningByRevision(ctx context.Context, coord domain.Sessions, app string) (map[int]int, error) {
	sessions, err := coord.FindSessions(ctx, domain.SessionFilter{App: app, Status: domain.SessionRunning, Limit: 1000})
	if err != nil {
		return nil, err
	}
	out := map[int]int{}
	for _, s := range sessions {
		out[s.Revision]++
	}
	return out, nil
}
