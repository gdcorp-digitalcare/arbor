package arbor

import (
	"context"
	"encoding/json"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	qualitymod "github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// Promote stages a variant's overlay into app's draft (quality.Host.Promote;
// docs/2026-10-23-design-overlay.md §3.2, §5), acting as the caller in ctx (the
// operator, whose settings:write the route asked for), over the draft use
// cases the draft routes run, and publishes nothing: publishing is the
// operator's, in the review. From latest, usecase.PatchDraft merges the
// overlay's keys verbatim into the draft (creating one over the live
// configuration and the newest revision when none) and appends the note;
// from tested, the variant's base revision's document with the overlay
// over it (domain.Overlay.Effective) is staged over the newest revision on
// the base's release (usecase.StageDraft), and a draft pending then is
// refused (CodePromoteDraft: staging would replace it), unless again says
// an earlier attempt of this promote may have staged it before its record
// failed: then the draft pending is answered as it stands. Nothing else is
// written: no prompt version, no tag. The answer is the draft as the draft
// route reads it (httpapi.DraftView) and catalog.DiffConfiguration of the
// tested base revision's document against the draft's base revision's, by
// key. The tested base is the variant's revision, or its label's; the
// newest revision for none.
func (h *qualityHost) Promote(ctx context.Context, app string, base qualitymod.Base, overlay domain.Overlay, from, note string, again bool) (qualitymod.PromoteResult, error) {
	h.mu.RLock()
	a := h.a
	h.mu.RUnlock()
	if a == nil {
		return qualitymod.PromoteResult{}, domain.Unavailable("quality: the node is not wired yet", nil)
	}
	c := a.Stores.Catalog
	tested, err := h.testedRevision(ctx, c, app, base)
	if err != nil {
		return qualitymod.PromoteResult{}, err
	}
	newest, err := h.newestRevision(ctx, c, app)
	if err != nil {
		return qualitymod.PromoteResult{}, err
	}
	var d catalog.Draft
	pending, err := a.GetDraft.Do(ctx, app)
	hasDraft := err == nil
	if err != nil && !domain.HasCode(err, "not_found") {
		return qualitymod.PromoteResult{}, err
	}
	// again: an earlier attempt of this promote, recorded as begun
	// (qualitymod.Candidate.Promoting), may have staged the draft before its
	// record failed: the draft pending is its own, answered as it stands,
	// neither refused nor merged again
	own := again && hasDraft
	switch {
	case own:
		d = pending
	case from == qualitymod.PromoteFromTested:
		if hasDraft {
			return qualitymod.PromoteResult{}, domain.Conflict(qualitymod.CodePromoteDraft, "app "+app+" has a draft pending: publish or discard it before promoting a variant from its tested base (staging the variant's would replace it), or promote from latest to merge into it").WithRetryable(false)
		}
		live, err := a.GetAppSettings.Do(ctx, app)
		switch {
		case domain.HasCode(err, "not_found"):
			live = domain.AppSettings{App: app}
		case err != nil:
			return qualitymod.PromoteResult{}, err
		}
		doc, err := h.revisionDocument(ctx, a, app, tested)
		if err != nil {
			return qualitymod.PromoteResult{}, err
		}
		staged, err := overlay.Effective(doc)
		if err != nil {
			return qualitymod.PromoteResult{}, err
		}
		if d, err = a.StageDraft.Do(ctx, usecase.StageDraftCmd{App: app, BaseSettings: live.Version, BaseRevision: newest.Number, Settings: staged,
			Release: tested.ReleaseVersion, Note: note, By: QualityIdentity().Subject}); err != nil {
			return qualitymod.PromoteResult{}, err
		}
	default:
		if d, err = a.PatchDraft.Do(ctx, usecase.PatchDraftCmd{App: app, Overlay: overlay, Note: note, By: QualityIdentity().Subject}); err != nil {
			return qualitymod.PromoteResult{}, err
		}
	}
	draftBase := newest
	if d.BaseRevision > 0 && d.BaseRevision != newest.Number {
		if draftBase, err = c.GetRevision(ctx, app, d.BaseRevision); err != nil {
			return qualitymod.PromoteResult{}, err
		}
	}
	testedDoc, err := h.revisionDocument(ctx, a, app, tested)
	if err != nil {
		return qualitymod.PromoteResult{}, err
	}
	latestDoc, err := h.revisionDocument(ctx, a, app, draftBase)
	if err != nil {
		return qualitymod.PromoteResult{}, err
	}
	out := qualitymod.PromoteResult{Tested: tested.Number, Latest: draftBase.Number}
	for _, ch := range catalog.DiffConfiguration(a.Settings, testedDoc, latestDoc) {
		out.BaseDiff = append(out.BaseDiff, qualitymod.BaseDiff{Key: ch.Path, Tested: jsonOf(ch.From), Latest: jsonOf(ch.To)})
	}
	if out.Draft, err = json.Marshal(httpapi.DraftView(d)); err != nil {
		return qualitymod.PromoteResult{}, domain.Internal("encode the draft", err)
	}
	return out, nil
}

// testedRevision is the revision a variant was tried on: its base's
// revision, or the one its label names now; the newest for none.
func (h *qualityHost) testedRevision(ctx context.Context, c catalog.Store, app string, base qualitymod.Base) (catalog.Revision, error) {
	switch {
	case base.Revision > 0:
		return c.GetRevision(ctx, app, base.Revision)
	case base.Label != "":
		l, err := c.GetLabel(ctx, app, base.Label)
		if err != nil {
			return catalog.Revision{}, err
		}
		return c.GetRevision(ctx, app, l.Revision)
	}
	return h.newestRevision(ctx, c, app)
}

// newestRevision is app's newest revision (not_found.app for an app with
// none).
func (h *qualityHost) newestRevision(ctx context.Context, c catalog.Store, app string) (catalog.Revision, error) {
	revs, err := c.ListRevisions(ctx, app)
	if err != nil {
		return catalog.Revision{}, err
	}
	var newest *catalog.Revision
	for i := range revs {
		if newest == nil || revs[i].Number > newest.Number {
			newest = &revs[i]
		}
	}
	if newest == nil {
		return catalog.Revision{}, domain.NotFound("app", app)
	}
	return *newest, nil
}

// revisionDocument is the configuration document revision rev runs: its
// snapshot, or the defaults of its bundle when it took none.
func (h *qualityHost) revisionDocument(ctx context.Context, a *App, app string, rev catalog.Revision) (domain.AppSettings, error) {
	if rev.HasSettings() {
		return rev.Settings, nil
	}
	m, err := h.revisionManifest(ctx, a, app, rev.Number)
	if err != nil {
		return domain.AppSettings{}, err
	}
	return catalog.DefaultSettings(app, m), nil
}

// jsonOf is v as JSON (null for nil).
func jsonOf(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`null`)
	}
	return raw
}
