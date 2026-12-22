package arbor_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// Promote end to end (docs/2026-11-08-design-eval-v2.md §3 "Candidate", §5;
// docs/2026-10-23-design-overlay.md §3.2, §5): an experiment whose candidate overlays
// the app's prompt and its agent's model, run once, is concluded on the
// candidate through the module's route; its keys are staged into the app's
// draft as they are (the text inline, no prompt version, no tag), the
// draft's note names the experiment and the candidate, nothing is
// published, and the experiment records the conclusion. Publishing the
// draft, the operator's, mints the revision a session then runs. A second
// conclusion, a candidate no run has tried and a caller without the
// draft's scope are refused; a tool overlay promotes like any key; a
// pending draft is merged into from latest and refused from tested.
func TestACandidateIsPromotedEndToEnd(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t)
	shipsEval(t, n, app, ops)
	caseID := cutCase(t, n, app, ops, "where", sid, at)
	pub := n.Identity("pub", domain.AudienceEmployee, domain.ScopeSessionsReadAll, domain.ScopeAdminRead, domain.ScopeSettingsWrite)
	// experiment is an experiment of the case with one candidate, overlay,
	// run once when ran.
	experiment := func(overlay map[string]any, ran bool) string {
		t.Helper()
		code, x := qualityCall(t, n, app, http.MethodPost, "/experiments", ops.Token, map[string]any{"question": "better?",
			"evals": []any{"ships"}, "cases": []any{caseID}, "candidates": []any{map[string]any{"overlay": overlay}}})
		require.Equal(t, http.StatusCreated, code, "%v", x)
		xid := x["id"].(string)
		if ran {
			code, run := qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/runs", ops.Token, nil)
			require.Equal(t, http.StatusAccepted, code, "%v", run)
			arbortest.WaitRun(t, n, run["id"].(string))
		}
		return xid
	}
	temp := 0.2
	xid := experiment(map[string]any{"prompt.style": map[string]any{"text": "Be brief."}, "actor.front.model.temperature": temp}, true)
	before := arbortest.LatestOf(t, n, app)

	// a caller holding the module's action but not the draft's scope
	viewer := n.Identity("viewer", domain.AudienceEmployee, domain.ScopeSessionsReadAll, domain.ScopeAdminRead)
	code, out := qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/conclude", viewer.Token, map[string]any{"promote": "c1"})
	assert.Equal(t, http.StatusForbidden, code, "%v", out)
	assert.Equal(t, "auth.forbidden", out["code"])

	// a candidate no run has tried
	untried := experiment(map[string]any{"prompt.style": map[string]any{"text": "Be terse."}}, false)
	code, out = qualityCall(t, n, app, http.MethodPost, "/experiments/"+untried+"/conclude", pub.Token, map[string]any{"promote": "c1"})
	assert.Equal(t, http.StatusConflict, code, "%v", out)
	assert.Equal(t, quality.CodeCandidateStatus, out["code"])

	// an operator who may stage a draft
	code, out = qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/conclude", pub.Token, map[string]any{"promote": "c1", "note": "the brief one wins"})
	require.Equal(t, http.StatusOK, code, "%v", out)
	x := out["experiment"].(map[string]any)
	assert.Equal(t, "concluded", x["status"])
	assert.Equal(t, map[string]any{"outcome": "promoted", "candidate": "c1", "note": "the brief one wins", "at": x["conclusion"].(map[string]any)["at"], "by": "pub"}, x["conclusion"])
	c1 := x["candidates"].([]any)[0].(map[string]any)
	assert.Equal(t, "promoted", c1["status"])
	assert.Equal(t, "latest", c1["promoted"].(map[string]any)["from"])
	assert.Empty(t, out["base_diff"], "tested on the newest revision")
	assert.Empty(t, out["warnings"])
	require.NotNil(t, out["draft"])
	assert.Equal(t, before, arbortest.LatestOf(t, n, app), "nothing is published")
	_, err := n.App.GetPrompt.Do(n.Ctx, app, "style")
	assert.True(t, domain.HasCode(err, "not_found"), "nothing is written to the prompt store: %v", err)

	d, err := n.App.GetDraft.Do(n.Ctx, app)
	require.NoError(t, err)
	assert.Equal(t, domain.InlinePrompt("Be brief."), d.Settings.Prompts["style"], "the text staged as it is")
	require.NotNil(t, d.Settings.Actors["front"].Model)
	assert.Equal(t, temp, *d.Settings.Actors["front"].Model.Temperature)
	assert.True(t, strings.HasPrefix(d.Note, "the brief one wins"), "%q", d.Note)
	assert.Contains(t, d.Note, "experiment "+xid+", candidate c1", "the note names the experiment and the candidate")
	assert.Equal(t, arbor.QualityIdentity().Subject, d.Staged["prompt.style"].By, "the keys a promote stages are the quality service's")

	// publishing is the operator's: the revision runs the candidate's keys
	rev, err := n.App.PublishDraft.Do(pub.Context(n.Ctx), usecase.PublishDraftCmd{App: app})
	require.NoError(t, err)
	assert.Contains(t, rev.Note, xid, "the revision's note is the draft's")
	assert.Equal(t, "pub", rev.CreatedBy)
	svc := arbortest.Caller{Identity: arbortest.Service}
	s := n.Open(app, nil).Session
	assert.Equal(t, rev.Number, s.Revision)
	assert.Equal(t, "Be brief.", stylePin(t, s).Text)
	front := n.Say(s.ID, "front", "where is my order?", svc)
	r := n.WaitLedger(s.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	assert.Equal(t, []string{"ok"}, arbortest.Replies(r, front), "the promoted prompt runs")

	code, out = qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/conclude", pub.Token, map[string]any{"promote": "c1"})
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, quality.CodeExperimentConcluded, out["code"])

	// a draft pending is merged into from latest, its note kept first
	live, err := n.App.GetAppSettings.Do(n.Ctx, app)
	require.NoError(t, err)
	_, err = n.App.StageDraft.Do(n.Ctx, usecase.StageDraftCmd{App: app, BaseSettings: live.Version, BaseRevision: rev.Number, Settings: live, Note: "mine"})
	require.NoError(t, err)
	tooled := experiment(map[string]any{"tool.lookup.description": "Finds it."}, true)
	code, out = qualityCall(t, n, app, http.MethodPost, "/experiments/"+tooled+"/conclude", pub.Token, map[string]any{"promote": "c1"})
	require.Equal(t, http.StatusOK, code, "a tool overlay promotes: %v", out)
	d, err = n.App.GetDraft.Do(n.Ctx, app)
	require.NoError(t, err)
	assert.Equal(t, "Finds it.", d.Settings.Tools["lookup"].Description)
	assert.True(t, strings.HasPrefix(d.Note, "mine\n"), "the operator's note first: %q", d.Note)
	assert.Contains(t, d.Note, tooled)

	// and refused from tested, which would replace it
	warm := experiment(map[string]any{"prompt.style": map[string]any{"text": "Be warm."}}, true)
	code, out = qualityCall(t, n, app, http.MethodPost, "/experiments/"+warm+"/conclude", pub.Token, map[string]any{"promote": "c1", "from": "tested"})
	assert.Equal(t, http.StatusConflict, code, "%v", out)
	assert.Equal(t, quality.CodePromoteDraft, out["code"])
	d, err = n.App.GetDraft.Do(n.Ctx, app)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(d.Note, "mine"), "the operator's draft stays")
	code, out = qualityCall(t, n, app, http.MethodPost, "/experiments/"+warm+"/conclude", pub.Token, map[string]any{"promote": "c1", "from": "nowhere"})
	assert.Equal(t, http.StatusBadRequest, code, "%v", out)
}
