package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// PutLabel puts a label of an app on one of its revisions.
type PutLabel interface {
	Do(ctx context.Context, cmd usecase.PutLabelCmd) (catalog.Label, error)
}

// DeleteLabel removes a label of an app.
type DeleteLabel interface {
	Do(ctx context.Context, app, label string) error
}

// ListLabels is an app's labels.
type ListLabels interface {
	Do(ctx context.Context, app string) ([]catalog.Label, error)
}

// labelJSON is a label on the wire (docs/2026-10-05-design-rollout.md, the rollout
// tasks' contract): a movable name on a revision.
type labelJSON struct {
	Label     string    `json:"label"`
	Revision  int       `json:"revision"` // rN
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by,omitempty"` // who moved it last
}

func toLabelJSON(l catalog.Label) labelJSON {
	return labelJSON{Label: l.Label, Revision: l.Revision, UpdatedAt: l.UpdatedAt, UpdatedBy: l.By}
}

// revisionPath reads the {revision} segment: a positive integer.
func revisionPath(r *http.Request) (int, error) {
	raw := r.PathValue("revision")
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, domain.Invalid("a revision is a positive integer", domain.FieldDetail("revision", "format", raw))
	}
	return n, nil
}

// listLabels answers GET /v1/admin/apps/{app}/labels.
func (s *Server) listLabels(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ListLabels == nil {
		return domain.New("unavailable.labels", "this node cannot read labels")
	}
	labels, err := s.deps.ListLabels.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, LabelsView(labels))
	return nil
}

// putLabel answers PUT /v1/admin/apps/{app}/revisions/{revision}/labels/{label}:
// the label is created on the revision, or moved to it. No body.
func (s *Server) putLabel(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.PutLabel == nil {
		return domain.New("unavailable.labels", "this node cannot move labels")
	}
	n, err := revisionPath(r)
	if err != nil {
		return err
	}
	l, err := s.deps.PutLabel.Do(r.Context(), usecase.PutLabelCmd{App: r.PathValue("app"), Label: r.PathValue("label"), Revision: n})
	if err != nil {
		return err
	}
	trace.SpanFromContext(r.Context()).SetAttributes(telemetry.Facets{BundleApp: l.App, BundleRevision: l.Revision}.Attributes()...)
	writeJSON(w, http.StatusOK, toLabelJSON(l))
	return nil
}

// deleteLabel answers DELETE /v1/admin/apps/{app}/revisions/{revision}/labels/{label}:
// the label is removed when it names that revision (a label that names
// another is conflict.label_moved: the caller read a stale list).
func (s *Server) deleteLabel(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.DeleteLabel == nil || s.deps.ListLabels == nil {
		return domain.New("unavailable.labels", "this node cannot move labels")
	}
	n, err := revisionPath(r)
	if err != nil {
		return err
	}
	app, label := r.PathValue("app"), r.PathValue("label")
	labels, err := s.deps.ListLabels.Do(r.Context(), app)
	if err != nil {
		return err
	}
	for _, l := range labels {
		if l.Label == label && l.Revision != n {
			return domain.Conflict(catalog.CodeLabelMoved, "label "+strconv.Quote(label)+" names "+catalog.RevisionName(l.Revision)+", not "+catalog.RevisionName(n)).WithRetryable(false)
		}
	}
	if err := s.deps.DeleteLabel.Do(r.Context(), app, label); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
