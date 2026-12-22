package usecase

import (
	"context"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// PutLabelCmd puts a label of an app on one of its revisions.
type PutLabelCmd struct {
	App      string
	Label    string
	Revision int // rN
}

// PutLabel puts a label ("stable", "canary", or latest itself) on a
// revision the app already has, creating or moving it, without
// re-uploading anything (docs/2026-10-05-design-rollout.md §2, §4): moving latest
// back is a rollback, restoring that revision's settings with its code.
// Only new sessions follow it: a session is pinned to its revision for
// life (model.md §2, §6). Only operators (the route table's operators)
// put labels.
type PutLabel struct {
	Coord catalog.Store
	Clock domain.Clock
}

// Do runs the use case.
func (u PutLabel) Do(ctx context.Context, cmd PutLabelCmd) (catalog.Label, error) {
	var details []domain.Detail
	if cmd.App == "" {
		details = append(details, domain.FieldDetail("app", "required", "app is required"))
	}
	if d := catalog.LabelDetail("label", cmd.Label); d != nil {
		details = append(details, *d)
	}
	if cmd.Revision <= 0 {
		details = append(details, domain.FieldDetail("revision", "range", "revision is a positive integer"))
	}
	if len(details) > 0 {
		return catalog.Label{}, domain.Invalid("invalid label", details...)
	}
	// The revision must exist for that app; the store's not_found.revision
	// is the answer when it does not.
	if _, err := u.Coord.GetRevision(ctx, cmd.App, cmd.Revision); err != nil {
		return catalog.Label{}, err
	}
	l := catalog.Label{App: cmd.App, Label: cmd.Label, Revision: cmd.Revision, UpdatedAt: u.Clock.Now(), By: domain.IdentityFrom(ctx).Subject}
	if err := u.Coord.PutLabel(ctx, l); err != nil {
		return catalog.Label{}, err
	}
	return l, nil
}

// DeleteLabel removes a label from an app. latest is kept by the system
// (a follow route's default; every publish moves it) and is never removed:
// move it instead. A label the app does not have is not_found.label.
type DeleteLabel struct {
	Coord catalog.Store
}

// Do runs the use case.
func (u DeleteLabel) Do(ctx context.Context, app, label string) error {
	if err := requireApp(app); err != nil {
		return err
	}
	if d := catalog.LabelDetail("label", label); d != nil {
		return domain.Invalid("invalid label", *d)
	}
	if label == catalog.LabelLatest {
		return domain.Invalid("latest is kept by the system", domain.FieldDetail("label", "reserved",
			"latest names the newest published revision; move it to another revision instead of removing it"))
	}
	deleted, err := u.Coord.DeleteLabel(ctx, app, label)
	if err != nil {
		return err
	}
	if !deleted {
		return domain.NotFound("label", app+"/"+label)
	}
	return nil
}

// ListLabels is an app's labels by name.
type ListLabels struct {
	Coord catalog.Store
}

// Do runs the query.
func (u ListLabels) Do(ctx context.Context, app string) ([]catalog.Label, error) {
	if err := requireApp(app); err != nil {
		return nil, err
	}
	return u.Coord.ListLabels(ctx, app)
}
