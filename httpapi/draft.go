package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// The draft on the wire (docs/2026-10-05-design-rollout.md §3.2): an app's pending
// changes, read, staged whole, reviewed, published as one revision, or
// discarded. Operators only.

// GetDraft reads an app's draft.
type GetDraft interface {
	Do(ctx context.Context, app string) (catalog.Draft, error)
}

// StageDraft creates or replaces an app's draft.
type StageDraft interface {
	Do(ctx context.Context, cmd usecase.StageDraftCmd) (catalog.Draft, error)
}

// ReviewDraft reviews an app's draft.
type ReviewDraft interface {
	Do(ctx context.Context, app string) (usecase.DraftReview, error)
}

// PublishDraft publishes an app's draft as a revision.
type PublishDraft interface {
	Do(ctx context.Context, cmd usecase.PublishDraftCmd) (catalog.Revision, error)
}

// PatchDraft merges flat keys into an app's draft, creating it when the
// app has none (created: true).
type PatchDraft interface {
	Patch(ctx context.Context, cmd usecase.PatchDraftCmd) (catalog.Draft, bool, error)
}

// DiscardDraft deletes an app's draft.
type DiscardDraft interface {
	Do(ctx context.Context, app string) (bool, error)
}

// ---- wire shapes (snake_case) ---------------------------------------------------

// draftBodyJSON is what PUT …/draft takes: the draft whole.
type draftBodyJSON struct {
	BaseSettings int                `json:"base_settings"`
	BaseRevision int                `json:"base_revision"`
	Settings     domain.AppSettings `json:"settings"`
	Release      string             `json:"release"` // "": the newest revision's
	Labels       map[string]int     `json:"labels"`
	// Ingresses is each ingress the draft writes, by name: the ingress
	// whole (its app and name are the draft's and the key's), or null to
	// delete it (docs/2026-10-23-design-ingress.md §5)
	Ingresses map[string]*catalog.Ingress `json:"ingresses"`
	Note      string                      `json:"note"`
}

type draftJSON struct {
	App string `json:"app"`
	draftBodyJSON
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
	// Staged is who staged each key and when (catalog.Draft.Staged), the
	// store's: a PUT's is not read.
	Staged map[string]catalog.Staged `json:"staged"`
}

type draftReleaseJSON struct {
	From string          `json:"from"`
	To   string          `json:"to"`
	Diff releaseDiffJSON `json:"diff"`
}

type draftReviewJSON struct {
	App      string                `json:"app"`
	Changes  []catalog.DraftChange `json:"changes"`
	Blocks   []domain.Detail       `json:"blocks"`
	Warnings []domain.Detail       `json:"warnings"`
	Release  *draftReleaseJSON     `json:"release"` // null when the code release does not change
	// Staged is who staged each change, by its staged key
	// (catalog.StagedKey); absent when the draft says it of none.
	Staged map[string]catalog.Staged `json:"staged,omitempty"`
}

func toDraftJSON(d catalog.Draft) draftJSON {
	labels, ingresses, staged := d.Labels, d.Ingresses, d.Staged
	if staged == nil {
		staged = map[string]catalog.Staged{}
	}
	if labels == nil {
		labels = map[string]int{}
	}
	if ingresses == nil {
		ingresses = map[string]*catalog.Ingress{}
	}
	return draftJSON{App: d.App, draftBodyJSON: draftBodyJSON{BaseSettings: d.BaseSettings, BaseRevision: d.BaseRevision,
		Settings: d.Settings, Release: d.Release, Labels: labels, Ingresses: ingresses, Note: d.Note}, UpdatedBy: d.UpdatedBy, UpdatedAt: d.UpdatedAt, Staged: staged}
}

// ---- handlers ----------------------------------------------------------------

// getDraft answers GET /v1/admin/apps/{app}/draft.
func (s *Server) getDraft(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.GetDraft == nil {
		return domain.New("unavailable.drafts", "this node does not keep drafts")
	}
	d, err := s.deps.GetDraft.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, toDraftJSON(d))
	return nil
}

// stageDraft answers PUT /v1/admin/apps/{app}/draft: the draft whole, on
// its base (base_settings, base_revision); a base that moved is
// conflict.draft_stale. The body is the draft wire (what GET …/draft
// answers; the console stages the draft it read): app, when given, must be
// the path's, and updated_by and updated_at are the store's, not read; a
// field the wire does not have is refused.
func (s *Server) stageDraft(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.StageDraft == nil {
		return domain.New("unavailable.drafts", "this node does not keep drafts")
	}
	var body draftJSON
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	if body.App != "" && body.App != r.PathValue("app") {
		return domain.Invalid("the draft names another app", domain.FieldDetail("app", "mismatch", body.App+" is not "+r.PathValue("app")))
	}
	d, err := s.deps.StageDraft.Do(r.Context(), usecase.StageDraftCmd{App: r.PathValue("app"), BaseSettings: body.BaseSettings,
		BaseRevision: body.BaseRevision, Settings: body.Settings, Release: body.Release, Labels: body.Labels, Ingresses: body.Ingresses, Note: body.Note})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, toDraftJSON(d))
	return nil
}

// draftPatchJSON is what PATCH …/draft takes (docs/2026-10-23-design-overlay.md §6):
// the configuration's keys, flat, each with its value (null removes the
// key), and a note appended to the draft's.
type draftPatchJSON struct {
	Overlay json.RawMessage `json:"overlay"`
	Note    string          `json:"note"`
}

// patchDraft answers PATCH /v1/admin/apps/{app}/draft {overlay, note?}:
// the keys merged into the draft (created over the live configuration and
// the newest revision when the app has none: 201; merged into the pending
// one: 200), answered as GET …/draft answers. The edge checks the shape
// only (overlay an object); what a key may be and what the release takes
// are the use case's (docs/2026-10-23-design-overlay.md §3.4).
func (s *Server) patchDraft(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.PatchDraft == nil {
		return domain.New("unavailable.drafts", "this node does not keep drafts")
	}
	var body draftPatchJSON
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	var overlay domain.Overlay
	if raw := bytes.TrimSpace(body.Overlay); len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &overlay) != nil {
		return domain.Invalid("the patch's overlay is an object of keys", domain.FieldDetail("overlay", "type",
			`an object of the configuration's flat keys, e.g. {"actor.front.model.model": "m2"}`))
	}
	d, created, err := s.deps.PatchDraft.Patch(r.Context(), usecase.PatchDraftCmd{App: r.PathValue("app"), Overlay: overlay, Note: body.Note})
	if err != nil {
		return err
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, toDraftJSON(d))
	return nil
}

// discardDraft answers DELETE /v1/admin/apps/{app}/draft; discarding none
// is no error ("discarded": false).
func (s *Server) discardDraft(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.DiscardDraft == nil {
		return domain.New("unavailable.drafts", "this node does not keep drafts")
	}
	gone, err := s.deps.DiscardDraft.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, DraftDiscardedView(r.PathValue("app"), gone))
	return nil
}

// reviewDraft answers GET /v1/admin/apps/{app}/draft/review.
func (s *Server) reviewDraft(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ReviewDraft == nil {
		return domain.New("unavailable.drafts", "this node does not keep drafts")
	}
	res, err := s.deps.ReviewDraft.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, toDraftReviewJSON(res))
	return nil
}

func toDraftReviewJSON(res usecase.DraftReview) draftReviewJSON {
	out := draftReviewJSON{App: res.App, Changes: orEmpty(res.Changes), Blocks: orEmpty(res.Blocks), Warnings: orEmpty(res.Warnings), Staged: res.Staged}
	if m := res.Release; m != nil {
		out.Release = &draftReleaseJSON{From: m.From, To: m.To,
			Diff: releaseDiffJSON{App: res.App, From: m.From, To: m.To, Empty: m.Diff.Empty(), DeclarationDiff: m.Diff}}
	}
	return out
}

// publishDraft answers POST /v1/admin/apps/{app}/draft/publish {note?}:
// the revision it published (201), conflict.draft_stale, or
// req.invalid.draft with the review's blocks. Under an Idempotency-Key a
// repeat answers the revision the key minted (201 again); the same key
// from another caller or with another note is conflict.idempotency_key.
func (s *Server) publishDraft(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.PublishDraft == nil {
		return domain.New("unavailable.drafts", "this node does not keep drafts")
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	var body struct {
		Note string `json:"note"`
	}
	if err := decodeJSON(w, r, &body, true); err != nil {
		return err
	}
	rev, err := s.deps.PublishDraft.Do(r.Context(), usecase.PublishDraftCmd{App: r.PathValue("app"), Note: body.Note, Key: key})
	if err != nil {
		return err
	}
	trace.SpanFromContext(r.Context()).SetAttributes(telemetry.Facets{BundleApp: rev.App, BundleRelease: rev.ReleaseVersion, BundleRevision: rev.Number}.Attributes()...)
	writeJSON(w, http.StatusCreated, DraftPublishedView(rev))
	return nil
}
