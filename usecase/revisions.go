package usecase

import (
	"context"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// labeledRevision is the revision a label of app names (model.md §6
// "Builds, releases, revisions"); ok is false when the app has no such
// label. A label naming a revision that does not exist is the store's
// not_found.revision.
func labeledRevision(ctx context.Context, coord interface {
	catalog.Labels
	catalog.Revisions
}, app, label string) (catalog.Revision, bool, error) {
	p, err := coord.GetLabel(ctx, app, label)
	if err != nil {
		if domain.HasCode(err, "not_found") {
			return catalog.Revision{}, false, nil
		}
		return catalog.Revision{}, false, err
	}
	rev, err := coord.GetRevision(ctx, app, p.Revision)
	if err != nil {
		return catalog.Revision{}, false, err
	}
	return rev, true, nil
}

// latestRelease is the release the app's latest label runs (its
// revision's); ok is false when the app has no latest label.
func latestRelease(ctx context.Context, coord catalog.Store, app string) (string, bool, error) {
	rev, ok, err := labeledRevision(ctx, coord, app, catalog.LabelLatest)
	if err != nil || !ok {
		return "", ok, err
	}
	return rev.ReleaseVersion, true, nil
}

// revisionTerms is what a revision of manifest with the app's settings as
// they are now is published with: the settings read (the zero value with
// App set when the app has none) and the requirements it records. The
// checks a publish makes before its store operation run here. Every module
// the bundle declares must be the node's and accept the declaration
// (docs/2026-10-04-design-resource.md §1), strict or not. Not strict (the one-shot
// publish, boot, `arbor run`), what the settings leave unsatisfied against
// manifest is recorded and never blocks. Strict (the operator's "Publish
// revision"), catalog.CheckRevision runs: anything missing refuses the
// publish (req.invalid.settings), and its warnings (not admitted, unused)
// are what the revision records. The store operation re-checks at write
// time that the settings are still at the version read
// (catalog.CodeSettingsMoved); the prompts the checks read are not
// re-checked (a revision does not snapshot them).
func revisionTerms(ctx context.Context, coord catalog.Store, modules domain.ModuleCatalog, w *domain.SettingsWalk, caps []string, efforts catalog.EffortsFunc, app string, manifest domain.Manifest, strict bool) (domain.AppSettings, []domain.Detail, error) {
	if _, err := acceptUses(modules, manifest); err != nil {
		return domain.AppSettings{}, nil, err
	}
	settings, err := currentSettings(ctx, coord, app)
	if err != nil {
		return domain.AppSettings{}, nil, err
	}
	var requirements []domain.Detail
	if strict || settings.Version > 0 {
		prompts, err := appPrompts(ctx, coord, app)
		if err != nil {
			return domain.AppSettings{}, nil, err
		}
		if strict {
			check, err := checkRevision(ctx, coord, w, manifest, settings, prompts, caps, efforts)
			if err != nil {
				return domain.AppSettings{}, nil, err
			}
			if err := check.Err(); err != nil {
				return domain.AppSettings{}, nil, err
			}
			requirements = check.Warnings
		} else {
			requirements = catalog.RequirementWarnings(catalog.RequirementsOf(w, manifest, settings, prompts, caps))
			requirements = append(requirements, catalog.ReasoningWarnings(manifest, settings, efforts)...)
			// a provider the settings name and the fleet lacks is recorded
			// too: a session of this revision is refused until it exists
			blocking, warnings, err := checkProviders(ctx, coord, settings)
			if err != nil {
				return domain.AppSettings{}, nil, err
			}
			requirements = append(append(requirements, blocking...), warnings...)
			// and a connection whose recipe the environment lacks
			blocking, warnings, err = checkConnections(ctx, coord, manifest)
			if err != nil {
				return domain.AppSettings{}, nil, err
			}
			requirements = append(append(requirements, blocking...), warnings...)
		}
	}
	return settings, requirements, nil
}

// publishAttempts bounds how often a publish reads again and retries when
// its store operation found what it read moved (readsMoved).
const publishAttempts = 5

// readsMoved reports a publishing operation's write-time refusal: the
// settings or latest moved since the use case read them.
func readsMoved(err error) bool {
	return domain.HasCode(err, catalog.CodeSettingsMoved) || domain.HasCode(err, catalog.CodeLabelMoved)
}

// currentSettings is the app's settings record, or the zero value with App
// set when it has none.
func currentSettings(ctx context.Context, coord catalog.Store, app string) (domain.AppSettings, error) {
	cur, err := coord.GetAppSettings(ctx, app)
	switch {
	case err == nil:
		return cur, nil
	case domain.HasCode(err, "not_found"):
		return domain.AppSettings{App: app}, nil
	default:
		return domain.AppSettings{}, err
	}
}

// appPrompts is the app's stored prompts; none is an empty list.
func appPrompts(ctx context.Context, coord catalog.Store, app string) ([]catalog.PromptSummary, error) {
	prompts, err := coord.ListPrompts(ctx, app)
	if err != nil && !domain.HasCode(err, "not_found") {
		return nil, err
	}
	return prompts, nil
}

// PublishRevisionCmd publishes a release with the app's current settings
// as a revision and points a label at it.
type PublishRevisionCmd struct {
	App     string
	Release string // the version; "" = the release latest runs
	Label   string // "" = latest (unless NoLabel)
	// NoLabel publishes the revision without moving any label (the
	// route's `label: ""`).
	NoLabel bool
	// Strict is the operator's publish (POST /v1/admin/apps/{app}/revisions,
	// model.md §6 "Publish-time validation"): what the release needs and
	// the settings do not give refuses it (req.invalid.settings, one detail
	// per item); unused settings come back as warnings. Not strict (boot,
	// `arbor run`), nothing blocks and the gaps are recorded.
	Strict bool
	// Note is the publisher's note, recorded on a minted revision (a
	// reused one keeps its own).
	Note string
}

// PublishRevisionResult is the revision (new, or latest's own when it
// already was this release with these settings: Reused) and the label.
type PublishRevisionResult struct {
	Revision catalog.Revision
	Label    catalog.Label // the zero value when NoLabel
	Moved    bool          // a label was moved
	Reused   bool
	// Warnings is what the publish found and did not block on (Strict:
	// catalog.CheckRevision's warnings; else the requirement warnings).
	Warnings []domain.Detail
}

// PublishRevision is how settings reach new sessions (model.md §6
// "Builds, releases, revisions"): a session pins a revision — a release and
// a settings snapshot — never the live settings row, so a settings put
// changes nothing until a revision of it is published. Stage i has no
// is the app page's "Publish revision" (POST /v1/admin/apps/{app}/revisions,
// Strict); the boot path publishes one after putting --settings files, and
// a one-shot publish through Build makes one too. Only operators
// (the route table's operators) may publish.
type PublishRevision struct {
	// Settings is the configuration's walk, the components' sections
	// composed in (nil: the kernel's alone).
	Settings *domain.SettingsWalk
	Coord    catalog.Store
	Clock    domain.Clock
	// Modules is the node's resource modules: a release declaring one the
	// node lacks, or a declaration its module refuses, is not published.
	// Nil: the node has none.
	Modules domain.ModuleCatalog
	// Capabilities lists the node's host modules and resource modules by
	// name (the requirements check's absent capabilities); nil: unknown,
	// none absent.
	Capabilities func() []string
	// Efforts is what the node knows of the reasoning levels a model
	// accepts (the price sheet's efforts): an agent whose reasoning its
	// model lacks is warned of (catalog.ReasoningWarnings). Nil: unknown,
	// no warning.
	Efforts catalog.EffortsFunc
	// Admits is each ingress kind's admission (catalog.IngressKindAdmits):
	// a label an ingress follows moves only onto a revision its kind
	// admits. Nil admits every app.
	Admits catalog.IngressKindAdmits
}

// Do runs the use case.
func (u PublishRevision) Do(ctx context.Context, cmd PublishRevisionCmd) (PublishRevisionResult, error) {
	var details []domain.Detail
	if cmd.App == "" {
		details = append(details, domain.FieldDetail("app", "required", "app is required"))
	}
	if cmd.Label == "" && !cmd.NoLabel {
		cmd.Label = catalog.LabelLatest
	}
	if !cmd.NoLabel {
		if d := catalog.LabelDetail("label", cmd.Label); d != nil {
			details = append(details, *d)
		}
	}
	if cmd.Release != "" && !domain.IsValidVersion(cmd.Release) {
		details = append(details, domain.FieldDetail("release", "format.semver", "release is a release version, or empty for latest's"))
	}
	if len(details) > 0 {
		return PublishRevisionResult{}, domain.Invalid("invalid revision publish", details...)
	}
	label := cmd.Label
	if cmd.NoLabel {
		label = ""
	}
	for attempt := 1; ; attempt++ {
		res, err := u.attempt(ctx, cmd, label)
		if readsMoved(err) && attempt < publishAttempts {
			continue
		}
		return res, err
	}
}

// attempt reads, checks and publishes once (catalog.Publishing
// ReviseRelease: the revision, reused when latest or the label already
// runs this pair, and the label, as one operation).
func (u PublishRevision) attempt(ctx context.Context, cmd PublishRevisionCmd, label string) (PublishRevisionResult, error) {
	release, latestRuns := cmd.Release, ""
	if release == "" {
		v, ok, err := latestRelease(ctx, u.Coord, cmd.App)
		if err != nil {
			return PublishRevisionResult{}, err
		}
		if !ok {
			return PublishRevisionResult{}, domain.NotFound("app", cmd.App)
		}
		release, latestRuns = v, v
	}
	_, bundle, err := releaseBuild(ctx, u.Coord, cmd.App, release)
	if err != nil {
		return PublishRevisionResult{}, err
	}
	manifest, err := domain.ParseManifest(bundle.Manifest)
	if err != nil {
		return PublishRevisionResult{}, err
	}
	settings, warnings, err := revisionTerms(ctx, u.Coord, u.Modules, u.Settings, capabilitiesOf(u.Capabilities), u.Efforts, cmd.App, manifest, cmd.Strict)
	if err != nil {
		return PublishRevisionResult{}, err
	}
	if err := kindRefusal(ctx, u.Coord, u.Admits, cmd.App, label, manifest); err != nil {
		return PublishRevisionResult{}, err
	}
	pub, err := u.Coord.ReviseRelease(ctx, catalog.Revise{App: cmd.App, Release: release, LatestRuns: latestRuns,
		Settings: settings, Requirements: warnings, Label: label, Note: cmd.Note,
		CreatedAt: u.Clock.Now(), CreatedBy: domain.IdentityFrom(ctx).Subject})
	if err != nil {
		return PublishRevisionResult{}, err
	}
	return PublishRevisionResult{Revision: pub.Revision, Label: pub.Label, Moved: pub.Moved, Reused: !pub.RevisionCreated, Warnings: warnings}, nil
}

// releaseBuild is release version of the app and the build it tags: what a
// "version" is to the routes that name one (not_found.release or
// not_found.build when either is missing).
func releaseBuild(ctx context.Context, c interface {
	catalog.Releases
	catalog.Builds
}, app string, version string) (catalog.Release, catalog.Build, error) {
	r, err := c.GetRelease(ctx, app, version)
	if err != nil {
		return catalog.Release{}, catalog.Build{}, err
	}
	b, err := c.GetBuild(ctx, app, r.Digest)
	if err != nil {
		return catalog.Release{}, catalog.Build{}, err
	}
	return r, b, nil
}
