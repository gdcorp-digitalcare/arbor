package httpapi

import (
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The API's answers as values (docs/2026-10-11-design-node.md §2): what a route
// writes as its body, built from what its use case returned. The handlers
// write these, and an in-process caller that answers as the API does
// (arbor:node, through the root's wiring) builds the same, so the console
// and actor code read one shape. Each is JSON-ready.

// StatsView is GET …/stats's body.
func StatsView(res usecase.StatsResult) any { return toStatsJSON(res) }

// SessionsView is GET /v1/sessions's body: each row as the caller reads it,
// with its parked root when it has one (parked may be nil).
func SessionsView(rows []usecase.ListedSession, parked map[string]usecase.ParkedRoot, next string) any {
	out := make([]sessionJSON, 0, len(rows))
	for _, row := range rows {
		// each row as the caller reads it, and whether it reads its spend:
		// the use case's verdict (FindSessions.List)
		ses := row.Session
		j := toSessionJSON(ses, row.Spend)
		if p, ok := parked[ses.ID]; ok {
			j.Parked = &parkedRootJSON{AgentID: p.AgentID, parkJSON: toParkJSON(p.Park)}
		}
		out = append(out, j)
	}
	return struct {
		Sessions []sessionJSON `json:"sessions"`
		// Next is the after of the next page, "" when this one was not
		// full (GET /v1/sessions).
		Next string `json:"next"`
	}{out, next}
}

// SessionView is GET /v1/apps/{app}/sessions/{id}'s body, as c reads it at now.
func SessionView(res usecase.GetSessionResult, c domain.Caller, now time.Time) any {
	spend := c.ReadsLedger()
	relays := relayDefinitions(res.Session)
	agents := make([]agentJSON, 0, len(res.Agents))
	for _, a := range res.Agents {
		j := toAgentJSON(a, res.Stuck, now, spend)
		j.Relay = relays[a.Template()]
		agents = append(agents, j)
	}
	sj := toSessionJSON(res.Session, spend)
	if sj.ForkedFrom != nil {
		sj.ForkedFrom.Step = res.ForkStep
	}
	if o := res.Outcome; o != nil {
		sj.Outcome = &outcomeJSON{Status: o.Status, EndReason: o.EndReason, Summary: o.Summary, Artifacts: o.Artifacts}
	}
	sj.Me = toCallerViewJSON(res.Me)
	sj.Roles = toRolesJSON(res.Roles)
	sj.Roots, sj.Instances = res.Roots, toInstancesJSON(res.Instances)
	return struct {
		Session sessionJSON `json:"session"`
		Agents  []agentJSON `json:"agents"`
	}{sj, agents}
}

// CostsView is GET /v1/apps/{app}/sessions/{id}/costs's body.
func CostsView(res usecase.ReadCostsResult) any {
	type agentCostJSON struct {
		ID            string       `json:"id"`
		ParentID      string       `json:"parent_id,omitempty"`
		DefinitionURN string       `json:"definition_urn"`
		Definition    string       `json:"definition,omitempty"` // the definition's name
		Share         float64      `json:"share"`                // its own spend's part of the session's (0..1)
		Own           spendJSON    `json:"own"`
		Inclusive     spendJSON    `json:"inclusive"`
		Meter         domain.Meter `json:"meter,omitempty"`   // its own sums, every counter
		Subtree       domain.Meter `json:"subtree,omitempty"` // its subtree's
		Caps          []domain.Cap `json:"caps,omitempty"`
	}
	agents := make([]agentCostJSON, 0, len(res.Agents))
	for _, a := range res.Agents {
		agents = append(agents, agentCostJSON{ID: a.AgentID, ParentID: a.ParentID, DefinitionURN: a.DefinitionURN, Definition: a.Definition, Share: a.Share,
			Own: toSpendJSON(a.Own), Inclusive: toSpendJSON(a.Inclusive), Meter: a.Meter, Subtree: a.Subtree, Caps: a.Caps})
	}
	// unpriced_calls > 0 says spent_micros is a lower bound: calls nothing
	// priced are in it as nothing, which is not the same as free.
	return struct {
		SessionID     string            `json:"session_id"`
		SpentMicros   int64             `json:"spent_micros"`
		UnpricedCalls int               `json:"unpriced_calls"`
		BudgetMicros  int64             `json:"budget_micros,omitempty"`
		Mode          domain.BudgetMode `json:"mode"`
		OnExhausted   string            `json:"on_exhausted"`    // what an exhausted session does with a new user message: finish | refuse
		Meter         domain.Meter      `json:"meter,omitempty"` // the session's sums, every counter
		Caps          []domain.Cap      `json:"caps,omitempty"`  // the session's caps
		// CapLines is every cap of the session and its actors read
		// against its counter, its lines named (domain.CapLine)
		CapLines []domain.CapLine `json:"cap_lines"`
		Agents   []agentCostJSON  `json:"agents"`
	}{res.SessionID, res.SpentMicros, res.UnpricedCalls, res.BudgetMicros, res.Mode, usecase.OnExhaustedOf(domain.BudgetConfig{OnExhausted: res.OnExhausted}), res.Meter, res.Caps, orEmpty(res.CapLines), agents}
}

// LedgerView is GET /v1/apps/{app}/sessions/{id}/ledger's body (not following): the
// rows q read, as c reads them at now, and the cursor of the next read.
func LedgerView(res usecase.ReadLedgerResult, q usecase.ReadLedgerQuery, c domain.Caller, now time.Time) any {
	cursor := ledgerCursor{After: q.AfterPos}
	cursor.advance(res)
	spend := c.ReadsLedger()
	relays := relayDefinitions(res.Session)
	agents := make([]agentJSON, 0, len(res.Agents))
	for _, a := range res.Agents {
		j := toAgentJSON(a, res.Stuck, now, spend)
		j.Relay = relays[a.Template()]
		agents = append(agents, j)
	}
	entries := make([]ledgerEntryJSON, 0, len(res.Entries))
	for _, e := range res.Entries {
		entries = append(entries, toLedgerEntryJSON(e))
	}
	steps := make([]stepJSON, 0, len(res.Steps))
	for _, st := range res.Steps {
		steps = append(steps, toStepJSON(st))
	}
	return struct {
		Session sessionJSON       `json:"session"`
		Agents  []agentJSON       `json:"agents"`
		Entries []ledgerEntryJSON `json:"entries"`
		Steps   []stepJSON        `json:"steps"`
		Next    ledgerCursor      `json:"next"`
	}{toSessionJSON(seenBy(c, res.Session), spend), agents, entries, steps, cursor}
}

// TerminatedView is DELETE /v1/apps/{app}/sessions/{id}'s body.
func TerminatedView(res usecase.TerminateSessionResult) any {
	return struct {
		Terminated int `json:"terminated"`
	}{res.Terminated}
}

// SettingsPutView is PUT …/settings/{kind}'s body: the document as stored
// and the effective settings, credentials redacted, and the warnings.
func SettingsPutView(res usecase.PutAppSettingsResult) any {
	warnings := res.Warnings
	if warnings == nil {
		warnings = []domain.Detail{}
	}
	stored := res.Doc
	stored.Doc = catalog.RedactSettingsDoc(stored.Doc)
	return struct {
		catalog.SettingsDoc
		Settings domain.AppSettings `json:"settings"`
		Warnings []domain.Detail    `json:"warnings"`
	}{stored, domain.RedactSettings(res.AppSettings), warnings}
}

// PromptsView is GET …/prompts's body.
func PromptsView(list []catalog.PromptSummary) any {
	out := struct {
		Prompts []promptSummaryJSON `json:"prompts"`
	}{Prompts: []promptSummaryJSON{}}
	for _, p := range list {
		out.Prompts = append(out.Prompts, toPromptSummaryJSON(p))
	}
	return out
}

// PromptView is GET …/prompts/{id}'s body: the summary and every version,
// newest first.
func PromptView(d usecase.PromptDetail) any {
	out := promptDetailJSON{promptSummaryJSON: toPromptSummaryJSON(d.PromptSummary), Versions: []promptVersionJSON{}}
	for _, v := range d.Versions {
		out.Versions = append(out.Versions, promptVersionJSON{Version: v.Version, Text: v.Text, By: v.By, CreatedAt: v.CreatedAt.UTC()})
	}
	return out
}

// PromptPutView is PUT …/prompts/{id}'s body.
func PromptPutView(res usecase.PutPromptResult) any {
	return struct {
		Version int  `json:"version"`
		Reused  bool `json:"reused"`
	}{res.Prompt.Version, res.Reused}
}

// PromptSummaryView is a prompt's summary as a tag's put answers it.
func PromptSummaryView(s catalog.PromptSummary) any { return toPromptSummaryJSON(s) }

// PublishRevisionView is POST …/revisions's body.
func PublishRevisionView(res usecase.PublishRevisionResult) any {
	out := publishRevisionJSON{Revision: toRevisionJSON(usecase.RevisionRow{Revision: res.Revision}), Reused: res.Reused, Warnings: orEmpty(res.Warnings)}
	if res.Moved {
		l := toLabelJSON(res.Label)
		out.Label = &l
		out.Revision.Labels = append(out.Revision.Labels, l.Label)
	}
	return out
}

// RevisionsView is GET …/revisions's body.
func RevisionsView(app string, rows []usecase.RevisionRow) any {
	out := make([]revisionJSON, 0, len(rows))
	for _, rev := range rows {
		out = append(out, toRevisionJSON(rev))
	}
	return struct {
		App       string         `json:"app"`
		Revisions []revisionJSON `json:"revisions"`
	}{app, out}
}

// ReleasesView is GET …/releases's body.
func ReleasesView(app string, rows []usecase.ReleaseRow) any {
	out := make([]releaseRowJSON, 0, len(rows))
	for _, rel := range rows {
		out = append(out, toReleaseRowJSON(rel))
	}
	return struct {
		App      string           `json:"app"`
		Releases []releaseRowJSON `json:"releases"`
	}{app, out}
}

// LabelsView is GET …/labels's body.
func LabelsView(labels []catalog.Label) any {
	out := make([]labelJSON, 0, len(labels))
	for _, l := range labels {
		out = append(out, toLabelJSON(l))
	}
	return struct {
		Labels []labelJSON `json:"labels"`
	}{out}
}

// LabelView is a label as PUT …/labels/{label} answers it.
func LabelView(l catalog.Label) any { return toLabelJSON(l) }

// DraftView is a draft as GET and PUT …/draft answer it.
func DraftView(d catalog.Draft) any { return toDraftJSON(d) }

// DraftReviewView is GET …/draft/review's body.
func DraftReviewView(res usecase.DraftReview) any { return toDraftReviewJSON(res) }

// DraftPublishedView is POST …/draft/publish's body.
func DraftPublishedView(rev catalog.Revision) any {
	return struct {
		Revision revisionJSON `json:"revision"`
	}{toRevisionJSON(usecase.RevisionRow{Revision: rev})}
}

// DraftDiscardedView is DELETE …/draft's body.
func DraftDiscardedView(app string, discarded bool) any {
	return struct {
		App       string `json:"app"`
		Discarded bool   `json:"discarded"`
	}{app, discarded}
}

// AppsView is GET /v1/admin/apps's body.
func AppsView(apps []usecase.AppSummary) any {
	out := make([]appJSON, 0, len(apps))
	for _, a := range apps {
		out = append(out, toAppJSON(a))
	}
	return struct {
		Apps []appJSON `json:"apps"`
	}{out}
}

// NodesView is GET /v1/admin/nodes's body: the listing stays light (the
// views read the metrics).
func NodesView(nodes []usecase.NodeStatus) any {
	out := make([]nodeJSON, 0, len(nodes))
	for _, n := range nodes {
		n.Residents = orEmpty(n.Residents)
		n.Metrics = nil // the views read it (GET /v1/admin/views/{view}?scope=fleet); the listing stays light
		out = append(out, nodeJSON{NodeReflection: n.NodeReflection, Stale: n.Stale, Storage: orEmpty(n.Storage)})
	}
	return struct {
		Nodes []nodeJSON `json:"nodes"`
	}{out}
}

// SheetView is GET …/sheet's body.
func SheetView(sheet usecase.Sheet) any { return toSheetJSON(sheet) }
