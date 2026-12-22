package arbor_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/apps"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/script/build/buildtest"
)

// The grader and the simulated user (docs/2026-11-08-design-eval-v2.md §4) are an app Arbor ships, embedded in
// the binary and published at boot like any --app: its first boot
// builds and publishes it with the defaults its arbor.yaml carries (the
// operators' and the platform's, a budget), a restart mints nothing.
func TestQualityAppBootPublishIsIdempotent(t *testing.T) {
	ctx := context.Background()
	cfg := arbor.Config{SDK: buildtest.SDK(t), Store: "sqlite", Ephemeral: "memory", DataDir: t.TempDir(), Secret: "test-secret", NodeID: "boot-judge", Behavior: "echo",
		AppSources: []arbor.AppSource{apps.Quality()}}
	svc := domain.WithIdentity(ctx, domain.ServiceIdentity("ci"))
	var first []int
	for boot := 1; boot <= 2; boot++ {
		a := arbortest.BootApp(t, cfg)
		require.NoError(t, a.Boot(ctx), "boot %d", boot)
		revs, err := a.ListRevisions.Do(svc, apps.QualityApp)
		require.NoError(t, err)
		require.Len(t, revs, 1, "boot %d: one revision, the build's with its defaults", boot)
		assert.Equal(t, "0.3.40", revs[0].ReleaseVersion, "package.json's version")
		var numbers []int
		for _, r := range revs {
			numbers = append(numbers, r.Number)
		}
		if boot == 1 {
			first = numbers
		} else {
			assert.Equal(t, first, numbers, "a restart mints no revision")
		}
		s, err := a.GetAppSettings.Do(svc, apps.QualityApp)
		require.NoError(t, err)
		require.NotNil(t, s.Budget)
		assert.Equal(t, int64(500000), s.Budget.SessionMicros, "$0.50 a judge's replay")
		assert.Equal(t, []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)}, s.Roles["user"], "operators and the platform only")
		require.NoError(t, a.Stores.Close(ctx))
	}
}

// A run judged on a node end to end: the shipped grader published, an
// eval whose judge is it, an experiment of the base and a brief candidate:
// each replay graded by the grader's score call (its named grade score and
// a measure), the summary's means and the judges' cost; the judges'
// sessions are let go as each grade is taken; the probe answers its
// replay's grade.
func TestARunIsJudgedEndToEnd(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t, arbortest.WithResponder(gradedModel), arbortest.WithArborOptions(arbor.WithAppSource(apps.Quality())))
	require.NoError(t, n.App.Boot(n.Ctx), "the test asks for the grader at boot")
	code, e := qualityCall(t, n, app, http.MethodPut, "/evals/says-when", ops.Token, map[string]any{
		"matcher": map[string]any{"when": map[string]any{"message_arrived": map[string]any{"kind": "user_msg", "root": "front"}}},
		"judge":   map[string]any{"rubric": "Says when the order ships.", "score": "ships"}})
	require.Equal(t, http.StatusOK, code, "%v", e)
	caseID := cutCase(t, n, app, ops, "where is my order", sid, at)
	code, x := qualityCall(t, n, app, http.MethodPost, "/experiments", ops.Token, map[string]any{"question": "does brief say when?",
		"evals": []any{"says-when"}, "cases": []any{caseID}, "candidates": []any{map[string]any{"overlay": map[string]any{"prompt.style": map[string]any{"text": "Be brief."}}}}})
	require.Equal(t, http.StatusCreated, code, "%v", x)
	xid := x["id"].(string)
	code, run := qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/runs", ops.Token, nil)
	require.Equal(t, http.StatusAccepted, code, "%v", run)
	runID := run["id"].(string)
	arbortest.WaitRun(t, n, runID)
	code, done := qualityCall(t, n, app, http.MethodGet, "/experiments/"+xid+"/runs/"+runID, ops.Token, nil)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "done", done["status"], "%v", done)
	replays, err := n.App.Quality.Replays(n.Ctx, app, runID)
	require.NoError(t, err)
	require.Len(t, replays, 2)
	for _, res := range replays {
		g := gradeIn(t, res, "says-when")
		require.NotNil(t, g.Judge, "%+v", g)
		assert.Equal(t, quality.Grader, g.Judge.Agent)
		assert.Equal(t, apps.QualityApp, g.Judge.App)
		assert.Empty(t, g.Judge.Error, "%+v", g.Judge)
		assert.Equal(t, "it says when", g.Judge.Reason)
		assert.Empty(t, g.Judge.Session, "the judge's session let go")
		assert.Equal(t, map[string]float64{"tone": 0.5}, g.Measures)
		require.NotNil(t, g.Value)
		if res.Arm == quality.BaseArm {
			assert.Equal(t, 1.0, *g.Value)
		} else {
			assert.Equal(t, 0.0, *g.Value)
		}
	}
	assert.Empty(t, arbortest.ReplaysOf(t, n, runID), "the cells' and the judges' sessions are purged")
	s := summaryOf(t, done)
	require.Len(t, s.Arms, 2)
	assert.Equal(t, 1.0, s.Arms[0].Evals[0].Mean)
	assert.Equal(t, 0.0, s.Arms[1].Evals[0].Mean)
	assert.Equal(t, quality.Measure{Count: 1, Mean: 0.5}, s.Arms[0].Evals[0].Measures["tone"])
	assert.Equal(t, []string{quality.BaseArm, "c1"}, s.Ranked)

	// the probe, judged
	code, probe := qualityCall(t, n, app, http.MethodPost, "/probes", ops.Token, map[string]any{"session": sid, "at": at})
	require.Equal(t, http.StatusOK, code, "%v", probe)
	grade := probe["replay"].(map[string]any)["grades"].([]any)[0].(map[string]any)
	assert.Equal(t, 1.0, grade["value"], "%v", grade)
	assert.Equal(t, map[string]any{"kind": "probe", "probe": probe["probe"].(map[string]any)["id"]}, grade["source"])
}
