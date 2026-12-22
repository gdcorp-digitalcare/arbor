package catalog

import (
	"context"
	"fmt"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Publishing is a publish as one operation of the store (model.md §6
// "Builds, releases, revisions"): the writes a publish makes (a build row,
// a release, a revision, a label move) are decided and made together,
// on rows the operation reads itself, in one transaction on SQLite and
// Postgres and under one lock in memory, the way the kernel's CommitStep
// is. A failed operation leaves nothing it would have written; a retry
// reads again and reuses what a completed one made, so it never mints a
// duplicate, and two publishes racing for one app never both mint.
//
// The reuse rules, decided inside on the rows read in the operation:
//
//   - The release: the app's release under the given version
//     (BuildPublish.Version) when it tags this digest, nothing minted (a
//     restart that publishes unchanged code); conflict.version_taken when
//     it tags another (CheckReleaseVersion). Else a new release under that
//     version. The store never picks a version.
//   - The revision: a label it consults names a revision of (this
//     release, this settings version): that revision. Else a new one (changed
//     settings with unchanged code is a new revision of the same release).
//   - The label: Label moved to the revision; "" moves none.
//   - The latest ingress: a minted revision that is the app's first brings
//     it (catalog.LatestIngress, stamped with the revision's CreatedBy and
//     CreatedAt, with its log row), in the same operation, on every path;
//     it is the store's rule, not the caller's (docs/2026-10-23-design-ingress.md
//     §3.2, §5).
//
// What the use case decided before the operation and the operation
// re-checks at write time: the settings version it validated against
// (conflict.settings_moved when the app's settings record moved since),
// and for ReviseRelease, the release latest runs when the caller resolved
// the release from it (conflict.label_moved). Both are retryable: the use
// case reads again and retries.
type Publishing interface {
	// PublishBuild is the one-shot publish of a build: the build row when
	// the app has no such digest (stored as Build gives it), the release,
	// the revision with Settings, and the label, by the rules above.
	PublishBuild(ctx context.Context, p BuildPublish) (Published, error)
	// ReviseRelease publishes release Release with Settings as a revision
	// (latest's, or the target's, when it already is that pair) and moves
	// Label to it. not_found.release when the app has no such release.
	ReviseRelease(ctx context.Context, r Revise) (Published, error)
	// PublishDraft publishes the app's draft as one operation
	// (PlanDraftPublish decides it): the configuration as a new settings
	// version when it changed, a revision on the chosen release (the newest,
	// reused, when neither changed; a minted one carries cmd.Note) with
	// latest moved to a minted one, the draft's label moves, its ingresses written after the labels (one log
	// row each that changed; Draft.Ingresses), and the draft deleted. It
	// returns the revision.
	PublishDraft(ctx context.Context, cmd PublishDraftCmd) (Revision, error)
}

// BuildPublish is what PublishBuild takes: everything the use case built,
// checked and decided.
type BuildPublish struct {
	// Build is the row stored when (App, Digest) is new; its CreatedAt and
	// CreatedBy are also a minted release's and revision's.
	Build Build
	// Version is the release's version (semver, checked by the caller):
	// reused when the app released it with this digest, refused when with
	// another.
	Version string
	// Note is a minted release's note (a reused release keeps its own).
	Note string
	// Package is a minted release's package (a reused release keeps its own).
	Package PackageRef
	// Settings is the app's settings record the use case validated against
	// (Version 0 with App set: the app has none). A minted revision
	// snapshots it; the app's record must still be at Settings.Version.
	Settings domain.AppSettings
	// Requirements is what a minted revision records.
	Requirements []domain.Detail
	// Label is the label moved to the revision ("" moves none).
	Label string
}

// Revise is what ReviseRelease takes.
type Revise struct {
	App     string
	Release string // the version; must exist
	// LatestRuns, when set, is the release the caller read latest to run
	// (it resolved Release from it): latest must run it still.
	LatestRuns   string
	Settings     domain.AppSettings // as BuildPublish.Settings
	Requirements []domain.Detail
	Label        string // "" moves none
	Note         string // a minted revision's note (a reused revision keeps its own)
	CreatedAt    time.Time
	CreatedBy    string
}

// Published is what a publishing operation made and what it reused.
type Published struct {
	Build           Build // PublishBuild only; without Artifact, Source and SourceMap
	BuildCreated    bool
	Release         Release
	ReleaseCreated  bool
	Revision        Revision
	RevisionCreated bool
	Label           Label // the zero value when no label was given
	Moved           bool
}

// The internal writes of a publishing operation, in order: the names a
// store's stage hook is called with (OnStage) and the memory store's
// FailNext and FailWhen take as "<op>/<stage>" ("PublishBuild/release").
const (
	StageBuild    = "build"
	StageRelease  = "release"
	StageRevision = "revision"
	StageLabel    = "label"
)

// The publishing operations' write-time checks (retryable: read again).
const (
	CodeSettingsMoved = "conflict.settings_moved"
	CodeLabelMoved    = "conflict.label_moved"
)

// Labeled is a label's revision as a publishing operation reads it.
type Labeled struct {
	Label    string
	Revision Revision
}

// ConsultedLabels is the labels a publish to label consults, in order:
// label (when one is given), then latest.
func ConsultedLabels(label string) []string {
	if label == "" || label == LabelLatest {
		return []string{LabelLatest}
	}
	return []string{label, LabelLatest}
}

// ReusedRevision is the revision number the first of labeled running
// (release, settingsVersion) runs; ok false: mint one.
func ReusedRevision(labeled []Labeled, release string, settingsVersion int) (int, bool) {
	for _, p := range labeled {
		if p.Revision.ReleaseVersion == release && p.Revision.SettingsVersion == settingsVersion {
			return p.Revision.Number, true
		}
	}
	return 0, false
}

// CheckSettingsVersion is the write-time check of the settings version a
// publish validated against (want) against the app's record now (current;
// 0: none).
func CheckSettingsVersion(app string, want, current int) error {
	if want == current {
		return nil
	}
	return domain.Conflict(CodeSettingsMoved, fmt.Sprintf("app settings for %q moved from version %d to %d since the publish read them", app, want, current))
}

// CheckLatestRuns is ReviseRelease's write-time check of the release latest
// runs (want "": none asked; current "": latest is not set).
func CheckLatestRuns(app string, want, current string) error {
	if want == "" || want == current {
		return nil
	}
	return domain.Conflict(CodeLabelMoved, fmt.Sprintf("latest of %q moved from %s since the publish read it", app, want))
}
