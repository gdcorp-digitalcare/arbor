package usecase

import (
	"context"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The catalog's aggregates, one read each, that the console's catalog
// views (catalog_views.go) compose: a revision with its pinned settings,
// the revision before one, the revision a label names, a release with its
// manifest, the release before one, and the live configuration. Settings
// come back as stored, credentials and all: a view that composes them
// compares the raw values (a changed credential is a change) and redacts
// what it answers (domain.RedactSettings, catalog.DiffConfiguration).
// Nothing reaches the wire from here but through a view.

// ReadRevisionRecord reads one revision with its pinned settings.
type ReadRevisionRecord struct {
	Catalog catalog.Revisions
}

// Do runs the query; not_found.revision when the app has no revision n.
func (u ReadRevisionRecord) Do(ctx context.Context, app string, n int) (catalog.Revision, error) {
	if err := requireApp(app); err != nil {
		return catalog.Revision{}, err
	}
	if n <= 0 {
		return catalog.Revision{}, domain.Invalid("invalid revision", domain.FieldDetail("revision", "range", "a revision is a positive integer"))
	}
	rev, err := u.Catalog.GetRevision(ctx, app, n)
	if err != nil {
		return catalog.Revision{}, err
	}
	return rev, nil
}

// ReadPreviousRevision reads the revision before revision n: the app's
// highest numbered below n; ok is false when there is none.
type ReadPreviousRevision struct {
	Catalog catalog.Revisions
}

// Do runs the query.
func (u ReadPreviousRevision) Do(ctx context.Context, app string, n int) (catalog.Revision, bool, error) {
	revs, err := u.Catalog.ListRevisions(ctx, app)
	if err != nil {
		return catalog.Revision{}, false, err
	}
	var prev catalog.Revision
	found := false
	for _, r := range revs {
		if r.Number < n && (!found || r.Number > prev.Number) {
			prev, found = r, true
		}
	}
	if !found {
		return catalog.Revision{}, false, nil
	}
	return prev, true, nil
}

// ReadLabeledRevision reads the revision a label names; ok is false when
// the app has no such label.
type ReadLabeledRevision struct {
	Catalog interface {
		catalog.Labels
		catalog.Revisions
	}
}

// Do runs the query.
func (u ReadLabeledRevision) Do(ctx context.Context, app, label string) (catalog.Revision, bool, error) {
	if err := requireApp(app); err != nil {
		return catalog.Revision{}, false, err
	}
	rev, ok, err := labeledRevision(ctx, u.Catalog, app, label)
	if err != nil || !ok {
		return catalog.Revision{}, ok, err
	}
	return rev, true, nil
}

// ReadReleaseManifest reads a release and its manifest; version "" is the
// release the latest label's revision runs (not_found.label when the app
// has no latest).
type ReadReleaseManifest struct {
	Catalog catalog.Store
}

// Do runs the query.
func (u ReadReleaseManifest) Do(ctx context.Context, app, version string) (catalog.Release, domain.Manifest, error) {
	if err := requireApp(app); err != nil {
		return catalog.Release{}, domain.Manifest{}, err
	}
	version, err := resolveRelease(ctx, u.Catalog, app, version)
	if err != nil {
		return catalog.Release{}, domain.Manifest{}, err
	}
	rel, b, err := releaseBuild(ctx, u.Catalog, app, version)
	if err != nil {
		return catalog.Release{}, domain.Manifest{}, err
	}
	m, err := decodeManifest(b.Manifest)
	if err != nil {
		return catalog.Release{}, domain.Manifest{}, err
	}
	return rel, m, nil
}

// ReadPreviousRelease reads the release before version: the app's highest
// version below it by semver precedence; ok is false when there is none.
type ReadPreviousRelease struct {
	Catalog catalog.Releases
}

// Do runs the query.
func (u ReadPreviousRelease) Do(ctx context.Context, app, version string) (string, bool, error) {
	rels, err := u.Catalog.ListReleases(ctx, app)
	if err != nil {
		return "", false, err
	}
	best := ""
	for _, r := range rels {
		if domain.CompareVersions(r.Version, version) < 0 && (best == "" || domain.CompareVersions(r.Version, best) > 0) {
			best = r.Version
		}
	}
	return best, best != "", nil
}

// ReadLiveSettings reads the app's live configuration: its three
// documents merged, what the next revision snapshots; the zero value with
// App set when the app has none.
type ReadLiveSettings struct {
	Catalog catalog.Settings
}

// Do runs the query.
func (u ReadLiveSettings) Do(ctx context.Context, app string) (domain.AppSettings, error) {
	if err := requireApp(app); err != nil {
		return domain.AppSettings{}, err
	}
	s, err := u.Catalog.GetAppSettings(ctx, app)
	switch {
	case err == nil:
		return s, nil
	case domain.HasCode(err, "not_found"):
		return domain.AppSettings{App: app}, nil
	default:
		return domain.AppSettings{}, err
	}
}

// ReadDraftRecord reads the app's draft as stored (GetDraft is its
// redacted read); not_found.draft when it has none.
type ReadDraftRecord struct {
	Catalog catalog.Drafts
}

// Do runs the query.
func (u ReadDraftRecord) Do(ctx context.Context, app string) (catalog.Draft, error) {
	if err := requireApp(app); err != nil {
		return catalog.Draft{}, err
	}
	return u.Catalog.GetDraft(ctx, app)
}
