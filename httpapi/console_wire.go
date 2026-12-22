package httpapi

import (
	"bytes"
	"encoding/json"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The edge's wire shapes and scope rule for a caller that is not an HTTP
// request: the console module's tools (docs/2026-10-07-design-drafter.md §4.1) answer
// in the shapes the console reads and decide coarse access as the route
// table does, so a tool and its route cannot drift apart.

// ScopeAllowed reports whether id may attempt what scope guards, as the
// edge decides it: the scope itself, or admin:write for the admin-class
// scopes, sessions:read_all for sessions:read.
func ScopeAllowed(id domain.Identity, scope string) bool { return scopeAllowed(id, scope) }

// DraftWire is GET …/draft's body.
func DraftWire(d catalog.Draft) any { return toDraftJSON(d) }

// DraftReviewWire is GET …/draft/review's body.
func DraftReviewWire(r usecase.DraftReview) any { return toDraftReviewJSON(r) }

// RevisionViewWire is GET …/revisions/{r}'s body.
func RevisionViewWire(v usecase.RevisionView) any { return toRevisionViewJSON(v) }

// StatsWire is GET …/stats's body.
func StatsWire(res usecase.StatsResult) any { return toStatsJSON(res) }

// StageDraftCmdOf reads a draft in the draft wire (what DraftWire writes;
// app, updated_by and updated_at are not read) as PUT …/draft's command for
// app. Unlike the route it refuses a field the shape does not have (an
// agent's misspelt configuration field would otherwise vanish unseen).
func StageDraftCmdOf(app string, draft json.RawMessage) (usecase.StageDraftCmd, error) {
	var body draftJSON
	dec := json.NewDecoder(bytes.NewReader(draft))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return usecase.StageDraftCmd{}, domain.Invalid("the draft is not one the configuration can hold: "+err.Error(),
			domain.FieldDetail("draft", "format", err.Error()))
	}
	return usecase.StageDraftCmd{App: app, BaseSettings: body.BaseSettings, BaseRevision: body.BaseRevision, Settings: body.Settings,
		Release: body.Release, Labels: body.Labels, Ingresses: body.Ingresses, Note: body.Note}, nil
}
