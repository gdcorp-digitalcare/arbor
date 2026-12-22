package catalog

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Label is a movable name on one of an app's revisions (docs/2026-10-05-design-rollout.md
// §2, §4): "latest", "stable", "canary", anything. A label is a git tag over
// the revisions; it decides nothing on its own. An ingress reads it
// (a label target, or a split share that names a label). latest is kept by the publishing operations on the revision they
// mint or reuse when they are asked to move it (the one-shot publish and
// ReviseRelease move latest by default).
type Label struct {
	App       string
	Label     string
	Revision  int // the revision number (rN) the label names
	UpdatedAt time.Time
	// By is who moved it last (a publish's move: the publisher); "" when
	// no one is named.
	By string
}

// LabelLatest is the label new sessions follow when nothing else says.
const LabelLatest = "latest"

// LabelPattern bounds labels: they are path segments on the wire, header
// values and telemetry values, so they stay short and lower-case.
const LabelPattern = `^[a-z0-9_-]{1,32}$`

var (
	labelPattern = regexp.MustCompile(LabelPattern)
	revisionLike = regexp.MustCompile(`^r[0-9]+$`)
)

// ValidLabel reports whether s matches LabelPattern (LabelDetail also
// refuses the reserved names).
func ValidLabel(s string) bool { return labelPattern.MatchString(s) }

// LabelDetail is the validation detail for a malformed label at field, or
// nil when it is well formed.
func LabelDetail(field, s string) *domain.Detail {
	switch {
	case s == "":
		d := domain.FieldDetail(field, "required", "a label is required")
		return &d
	case !ValidLabel(s):
		d := domain.FieldDetail(field, "pattern", fmt.Sprintf("%q: labels are 1 to 32 of [a-z0-9_-]", s))
		return &d
	case reservedLabel(s):
		d := domain.FieldDetail(field, "reserved", fmt.Sprintf(`%q: "rN" names a revision, so it is not a label`, s))
		return &d
	}
	return nil
}

// reservedLabel is a name a label may not take because a target reads it
// otherwise: "rN" (a revision; an ingress's split names one so).
func reservedLabel(s string) bool { return revisionLike.MatchString(s) }

// Labels name revisions. The store does not check that the revision exists
// (the use case that moves one does). UpdatedAt and By are stored as given.
//
//   - PutLabel creates the label or moves it.
//   - DeleteLabel removes it and reports whether it was set.
//   - GetLabel is not_found.label.
//   - ListLabels is ordered by app then label; an empty app means every app.
type Labels interface {
	PutLabel(ctx context.Context, l Label) error
	DeleteLabel(ctx context.Context, app, label string) (bool, error)
	GetLabel(ctx context.Context, app, label string) (Label, error)
	ListLabels(ctx context.Context, app string) ([]Label, error)
}
