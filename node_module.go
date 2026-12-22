package arbor

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/jsonmerge"
	"github.com/loaapp/arbor/nodemod"
	"github.com/loaapp/arbor/usecase"
)

// arbor:node (docs/2026-10-11-design-node.md): the module's Node over this node's use
// cases, each answer shaped by httpapi's view of its route, so actor code
// and the console read one shape. The identity in ctx is the module's (a
// service identity of the app with its policy's scopes); a session's call
// resolves its caller from it as the edge does, and asks it what the route
// asks (a participant route's actions).

// appNode is nodemod.Node over an App's use cases, read at call time (the
// module is built before the last of them is wired).
type appNode struct{ a *App }

var _ nodemod.Node = appNode{}

// sessionCaller is the caller in ctx resolved against the session, refused
// unless it may do one of the route's actions (the edge's participant
// check, httpapi's admit).
func (n appNode) sessionCaller(ctx context.Context, id string, action domain.Action) (domain.Caller, error) {
	c, err := n.a.Callers.Session(ctx, id)
	if err != nil {
		return domain.Caller{}, err
	}
	if !c.May(action) {
		return domain.Caller{}, c.Refuse("no " + strings.TrimPrefix(string(action), "session.") + " grant on this session")
	}
	return c, nil
}

func (n appNode) SessionApp(ctx context.Context, id string) (string, error) {
	c, err := n.a.Callers.Session(ctx, id)
	if err != nil {
		return "", err
	}
	return c.Session.App, nil
}

func (n appNode) Capabilities(ctx context.Context, app string) (map[string]domain.CapabilityPolicy, error) {
	s, err := n.a.GetAppSettings.Do(ctx, app)
	if domain.HasCode(err, "not_found") {
		return nil, nil
	}
	return s.Capabilities, err
}

func (n appNode) Stats(ctx context.Context, q usecase.StatsQuery) (any, error) {
	res, err := n.a.AppStats.Do(ctx, q)
	if err != nil {
		return nil, err
	}
	return httpapi.StatsView(res), nil
}

func (n appNode) FindSessions(ctx context.Context, f domain.SessionFilter) (any, error) {
	rows, err := n.a.FindSessions.List(ctx, usecase.FindSessionsQuery{SessionFilter: f})
	if err != nil {
		return nil, err
	}
	parked, err := n.a.ParkedRoots.Listed(ctx, rows)
	if err != nil {
		return nil, err
	}
	return httpapi.SessionsView(rows, parked, httpapi.NextSessions(rows, f.Limit)), nil
}

func (n appNode) GetSession(ctx context.Context, id string) (any, error) {
	c, err := n.sessionCaller(ctx, id, domain.ActionRead)
	if err != nil {
		return nil, err
	}
	res, err := n.a.GetSession.Do(ctx, c)
	if err != nil {
		return nil, err
	}
	return httpapi.SessionView(res, c, n.a.Clock.Now()), nil
}

func (n appNode) SessionCosts(ctx context.Context, id string) (any, error) {
	c, err := n.sessionCaller(ctx, id, domain.ActionLedgerRead)
	if err != nil {
		return nil, err
	}
	res, err := n.a.ReadCosts.Do(ctx, c)
	if err != nil {
		return nil, err
	}
	return httpapi.CostsView(res), nil
}

func (n appNode) SessionLedger(ctx context.Context, id string, q usecase.ReadLedgerQuery) (any, error) {
	c, err := n.sessionCaller(ctx, id, domain.ActionLedgerRead)
	if err != nil {
		return nil, err
	}
	res, err := n.a.ReadLedger.Do(ctx, c, q)
	if err != nil {
		return nil, err
	}
	return httpapi.LedgerView(res, q, c, n.a.Clock.Now()), nil
}

func (n appNode) TerminateSession(ctx context.Context, id string) (any, error) {
	c, err := n.sessionCaller(ctx, id, domain.ActionTerminate)
	if err != nil {
		return nil, err
	}
	res, err := n.a.TerminateSession.Do(ctx, c)
	if err != nil {
		return nil, err
	}
	return httpapi.TerminatedView(res), nil
}

func (n appNode) GetSettings(ctx context.Context, app, kind string) (any, error) {
	if kind == "effective" {
		return n.a.GetAppSettings.Do(ctx, app)
	}
	k, err := catalog.ParseSettingsKind(kind)
	if err != nil {
		return nil, err
	}
	return n.a.GetAppSettingsDoc.Do(ctx, app, k)
}

// PutSettings merges the patch into the document as it is read (redacted:
// a redacted credential put back keeps what is stored, PutAppSettings),
// stores it on the version read, and publishes a revision of the release
// latest runs, strict as the operator's publish. The answer is the put's
// body and the publish's ({settings, revision}; revision null when not
// published).
func (n appNode) PutSettings(ctx context.Context, cmd nodemod.SettingsPut) (any, error) {
	doc, version := json.RawMessage(`{}`), 0
	d, err := n.a.GetAppSettingsDoc.Do(ctx, cmd.App, cmd.Kind)
	switch {
	case err == nil:
		doc, version = d.Doc, d.Version
	case !domain.HasCode(err, "not_found"):
		return nil, err
	}
	merged, err := jsonmerge.Apply(doc, cmd.Patch)
	if err != nil {
		return nil, domain.Invalid("the patch does not merge", domain.FieldDetail("patch", "format.json", err.Error()))
	}
	put, err := n.a.PutAppSettings.Do(ctx, usecase.PutAppSettingsCmd{App: cmd.App, Kind: cmd.Kind, Doc: merged, Version: version})
	if err != nil {
		return nil, err
	}
	out := struct {
		Settings any `json:"settings"`
		Revision any `json:"revision"`
	}{Settings: httpapi.SettingsPutView(put)}
	if cmd.Publish {
		rev, err := n.a.PublishRevision.Do(ctx, usecase.PublishRevisionCmd{App: cmd.App, Strict: true, Note: cmd.Note})
		if err != nil {
			return nil, err
		}
		out.Revision = httpapi.PublishRevisionView(rev)
	}
	return out, nil
}

func (n appNode) ListPrompts(ctx context.Context, app string) (any, error) {
	list, err := n.a.ListPrompts.Do(ctx, app)
	if err != nil {
		return nil, err
	}
	return httpapi.PromptsView(list), nil
}

func (n appNode) GetPrompt(ctx context.Context, app, id string) (any, error) {
	d, err := n.a.GetPrompt.Do(ctx, app, id)
	if err != nil {
		return nil, err
	}
	return httpapi.PromptView(d), nil
}

func (n appNode) PutPrompt(ctx context.Context, cmd usecase.PutPromptCmd) (any, error) {
	res, err := n.a.PutPrompt.Do(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return httpapi.PromptPutView(res), nil
}

func (n appNode) TagPrompt(ctx context.Context, cmd usecase.TagPromptCmd) (any, error) {
	s, err := n.a.TagPrompt.Do(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return httpapi.PromptSummaryView(s), nil
}

func (n appNode) PublishRevision(ctx context.Context, cmd usecase.PublishRevisionCmd) (any, error) {
	res, err := n.a.PublishRevision.Do(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return httpapi.PublishRevisionView(res), nil
}

func (n appNode) ListRevisions(ctx context.Context, app string) (any, error) {
	rows, err := n.a.ListRevisions.Do(ctx, app)
	if err != nil {
		return nil, err
	}
	return httpapi.RevisionsView(app, rows), nil
}

func (n appNode) ListReleases(ctx context.Context, app string) (any, error) {
	rows, err := n.a.ListReleases.Do(ctx, app)
	if err != nil {
		return nil, err
	}
	return httpapi.ReleasesView(app, rows), nil
}

func (n appNode) PutLabel(ctx context.Context, cmd usecase.PutLabelCmd) (any, error) {
	l, err := n.a.PutLabel.Do(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return httpapi.LabelView(l), nil
}

func (n appNode) ListLabels(ctx context.Context, app string) (any, error) {
	labels, err := n.a.ListLabels.Do(ctx, app)
	if err != nil {
		return nil, err
	}
	return httpapi.LabelsView(labels), nil
}

func (n appNode) GetDraft(ctx context.Context, app string) (any, error) {
	d, err := n.a.GetDraft.Do(ctx, app)
	if err != nil {
		return nil, err
	}
	return httpapi.DraftView(d), nil
}

// StageDraft reads the draft as PUT …/draft's body.
func (n appNode) StageDraft(ctx context.Context, app string, draft json.RawMessage) (any, error) {
	var body struct {
		BaseSettings int                         `json:"base_settings"`
		BaseRevision int                         `json:"base_revision"`
		Settings     domain.AppSettings          `json:"settings"`
		Release      string                      `json:"release"`
		Labels       map[string]int              `json:"labels"`
		Ingresses    map[string]*catalog.Ingress `json:"ingresses"`
		Note         string                      `json:"note"`
	}
	dec := json.NewDecoder(strings.NewReader(string(draft)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return nil, domain.Invalid("the draft is not what PUT …/draft takes", domain.FieldDetail("draft", "format.json", err.Error()))
	}
	d, err := n.a.StageDraft.Do(ctx, usecase.StageDraftCmd{App: app, BaseSettings: body.BaseSettings, BaseRevision: body.BaseRevision,
		Settings: body.Settings, Release: body.Release, Labels: body.Labels, Ingresses: body.Ingresses, Note: body.Note})
	if err != nil {
		return nil, err
	}
	return httpapi.DraftView(d), nil
}

func (n appNode) ReviewDraft(ctx context.Context, app string) (any, error) {
	res, err := n.a.ReviewDraft.Do(ctx, app)
	if err != nil {
		return nil, err
	}
	return httpapi.DraftReviewView(res), nil
}

func (n appNode) PublishDraft(ctx context.Context, cmd usecase.PublishDraftCmd) (any, error) {
	rev, err := n.a.PublishDraft.Do(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return httpapi.DraftPublishedView(rev), nil
}

func (n appNode) DiscardDraft(ctx context.Context, app string) (any, error) {
	gone, err := n.a.DiscardDraft.Do(ctx, app)
	if err != nil {
		return nil, err
	}
	return httpapi.DraftDiscardedView(app, gone), nil
}

func (n appNode) ListApps(ctx context.Context) (any, error) {
	apps, err := n.a.ListApps.Do(ctx)
	if err != nil {
		return nil, err
	}
	return httpapi.AppsView(apps), nil
}

func (n appNode) ListNodes(ctx context.Context) (any, error) {
	nodes, err := n.a.ListNodes.Do(ctx)
	if err != nil {
		return nil, err
	}
	return httpapi.NodesView(nodes), nil
}

func (n appNode) Sheet(ctx context.Context, app string) (any, error) {
	s, err := n.a.CapabilitySheet.Do(ctx, usecase.SheetQuery{App: app})
	if err != nil {
		return nil, err
	}
	return httpapi.SheetView(s), nil
}
