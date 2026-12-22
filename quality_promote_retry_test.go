package arbor_test

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	evalmem "github.com/loaapp/arbor/module/quality/store/memory"
)

// failingConclusion is the quality module's store refusing, once armed,
// the update that records a conclusion: the promote's draft is staged by
// then (the catalog's write), and its record (the module's) fails.
type failingConclusion struct {
	*evalmem.Store
	armed atomic.Bool
}

func (s *failingConclusion) UpdateExperiment(ctx context.Context, e quality.Experiment) error {
	if e.Status == quality.ExperimentConcluded && s.armed.CompareAndSwap(true, false) {
		return domain.Unavailable("the conclusion's record is lost", nil)
	}
	return s.Store.UpdateExperiment(ctx, e)
}

// A promote from tested whose record failed after it staged the draft is
// retried as it was asked (docs/2026-11-08-report-refactor-review.md §3.2): the promote was
// recorded as begun on the candidate before the draft was staged, so the
// retry knows the draft pending is the first attempt's, whatever its note
// says (here a run ranked in between changed what a note would say), and
// the host answers it as it stands, where it refuses any other pending
// draft (CodePromoteDraft); the retry records the conclusion and the draft
// is the first attempt's, staged once.
func TestAPromoteFromTestedWhoseRecordFailedIsRetried(t *testing.T) {
	store := &failingConclusion{Store: evalmem.New()}
	n, app, sid, at, ops := qualityNode(t, arbortest.WithArborOptions(arbor.WithQualityStore(store)))
	shipsEval(t, n, app, ops)
	caseID := cutCase(t, n, app, ops, "where", sid, at)
	pub := n.Identity("pub", domain.AudienceEmployee, domain.ScopeSessionsReadAll, domain.ScopeAdminRead, domain.ScopeSettingsWrite)
	code, x := qualityCall(t, n, app, http.MethodPost, "/experiments", ops.Token, map[string]any{"question": "better?",
		"evals": []any{"ships"}, "cases": []any{caseID}, "candidates": []any{map[string]any{"overlay": map[string]any{"prompt.style": map[string]any{"text": "Be brief."}}}}})
	require.Equal(t, http.StatusCreated, code, "%v", x)
	xid := x["id"].(string)
	code, run := qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/runs", ops.Token, nil)
	require.Equal(t, http.StatusAccepted, code, "%v", run)
	arbortest.WaitRun(t, n, run["id"].(string))
	before := arbortest.LatestOf(t, n, app)

	store.armed.Store(true)
	body := map[string]any{"promote": "c1", "from": "tested", "note": "the brief one"}
	code, out := qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/conclude", pub.Token, body)
	require.Equal(t, http.StatusServiceUnavailable, code, "the record failed: %v", out)
	staged, err := n.App.GetDraft.Do(n.Ctx, app)
	require.NoError(t, err, "the draft was staged before the record failed")
	code, x = qualityCall(t, n, app, http.MethodGet, "/experiments/"+xid, ops.Token, nil)
	require.Equal(t, http.StatusOK, code, "%v", x)
	begun := x["candidates"].([]any)[0].(map[string]any)
	assert.Equal(t, "tested", begun["promoting"].(map[string]any)["from"], "the promote is recorded as begun")

	// a run lands between the attempts: what the experiment says has moved
	code, run = qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/runs", ops.Token, nil)
	require.Equal(t, http.StatusAccepted, code, "%v", run)
	arbortest.WaitRun(t, n, run["id"].(string))

	code, out = qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/conclude", pub.Token, body)
	require.Equal(t, http.StatusOK, code, "the retry finishes the promote: %v", out)
	x = out["experiment"].(map[string]any)
	assert.Equal(t, "concluded", x["status"])
	c1 := x["candidates"].([]any)[0].(map[string]any)
	assert.Equal(t, "promoted", c1["status"])
	assert.Equal(t, "tested", c1["promoted"].(map[string]any)["from"])
	assert.Nil(t, c1["promoting"], "begun no more")
	d, err := n.App.GetDraft.Do(n.Ctx, app)
	require.NoError(t, err)
	assert.Equal(t, staged.Note, d.Note, "the first attempt's draft, as it was staged")
	assert.Equal(t, staged.Settings, d.Settings)
	assert.Equal(t, before, arbortest.LatestOf(t, n, app), "nothing is published")

	// another pending draft is still refused from tested
	other := map[string]any{"overlay": map[string]any{"prompt.style": map[string]any{"text": "Be warm."}}}
	code, x = qualityCall(t, n, app, http.MethodPost, "/experiments", ops.Token, map[string]any{"question": "warmer?",
		"evals": []any{"ships"}, "cases": []any{caseID}, "candidates": []any{other}})
	require.Equal(t, http.StatusCreated, code, "%v", x)
	warm := x["id"].(string)
	code, run = qualityCall(t, n, app, http.MethodPost, "/experiments/"+warm+"/runs", ops.Token, nil)
	require.Equal(t, http.StatusAccepted, code, "%v", run)
	arbortest.WaitRun(t, n, run["id"].(string))
	code, out = qualityCall(t, n, app, http.MethodPost, "/experiments/"+warm+"/conclude", pub.Token, map[string]any{"promote": "c1", "from": "tested"})
	assert.Equal(t, http.StatusConflict, code, "%v", out)
	assert.Equal(t, quality.CodePromoteDraft, out["code"])
}
