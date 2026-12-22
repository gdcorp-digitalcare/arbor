package quality_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
)

// gradedShop is the live fixture after monitor web graded s1 whole on the
// match (refunds 1 then 0 on r3 through web; calm 1, 1), the eval refunds
// readable from one grade; monitor later (off) runs calm only, monitor
// clip is clipped; r3 and r4 are live, r3 through web, r4 through app.
func gradedShop(t *testing.T) *liveFixture {
	t.Helper()
	lf := newLiveFixture(t, "n1", nil)
	ctx := context.Background()
	_, err := lf.m.PutEval(ctx, "shop", "ops", "refunds", quality.EvalBody{Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"triage"}}}`),
		Checks: []json.RawMessage{json.RawMessage(`{"slot":"recorded","call":"refund"}`)}, Threshold: ptr(0.8), ReadableN: ptr(1)})
	require.NoError(t, err)
	_, err = lf.m.PutEval(ctx, "shop", "ops", "unused", quality.EvalBody{Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"nobody"}}}`)})
	require.NoError(t, err)
	lf.monitor(t, "web", quality.MonitorBody{Evals: []string{"refunds", "calm"}, Filter: quality.MonitorFilter{Ingress: "web"}, Trigger: onMatch})
	lf.monitor(t, "clip", quality.MonitorBody{Evals: []string{"refunds"}, Sample: quality.SampleBody{Ceiling: 1}, Trigger: onMatch})
	lf.monitor(t, "later", quality.MonitorBody{Evals: []string{"calm", "unused"}, On: ptr(false), Trigger: onMatch})
	lf.host.liveRevs = []quality.LiveRevision{{Revision: 3, Ingresses: []string{"web"}}, {Revision: 4, Ingresses: []string{"app"}}}
	lf.open(t, "s1", nil)
	lf.clock.set(T0.Add(time.Hour))
	lf.sessions.write("s1", 16)
	lf.pass(t)
	return lf
}

func TestTheQualityHub(t *testing.T) {
	lf := gradedShop(t)
	h, err := lf.m.HubView(context.Background(), "shop", "")
	require.NoError(t, err)
	assert.Equal(t, "7d", h.Window.Name)
	kinds := map[string]string{}
	for _, e := range h.Events {
		kinds[e.Kind] = e.ID
		assert.NotEmpty(t, e.Text)
	}
	assert.Equal(t, "refunds", kinds[quality.EventBelowThreshold], "0.5 over 2 on r3, under 0.8")
	assert.Equal(t, "clip", kinds[quality.EventClipped])
	assert.Equal(t, "later", kinds[quality.EventOffDependents], "no monitor runs unused")
	assert.Equal(t, 3, h.Counts.Evals.Count)
	assert.Equal(t, 1, h.Counts.Evals.Failing)
	assert.Equal(t, 2, h.Counts.Monitors.On)
	assert.EqualValues(t, 5, h.Counts.Monitors.GradedWeek, "web 4, clip 1")
	assert.EqualValues(t, 1, h.Counts.Monitors.ClippedWeek)
	spend := map[string]quality.ComponentSpend{}
	for _, s := range h.Spend {
		spend[s.Component] = s
	}
	assert.Len(t, h.Spend, 6, "every component, spent or not")
	assert.Contains(t, spend, "monitors")
	_, err = lf.m.HubView(context.Background(), "shop", "3w")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, out, err := serve(t, lf.m, http.MethodGet, "/view?window=24h", "")
	require.NoError(t, err)
	assert.Equal(t, "24h", out["window"].(map[string]any)["name"])
}

func TestTheEvalsMatrix(t *testing.T) {
	lf := gradedShop(t)
	v, err := lf.m.EvalsView(context.Background(), "shop", "")
	require.NoError(t, err)
	assert.Equal(t, []quality.LiveRevision{{Revision: 3, Ingresses: []string{"web"}}, {Revision: 4, Ingresses: []string{"app"}}}, v.Revisions)
	assert.Equal(t, []string{"unused"}, v.Unmonitored)
	rows := map[string]quality.EvalRow{}
	for _, r := range v.Rows {
		rows[r.Eval] = r
	}
	refunds := rows["refunds"]
	assert.Equal(t, 0.8, refunds.Threshold)
	assert.Equal(t, 1, refunds.ReadableN)
	assert.Equal(t, []string{"clip", "web"}, refunds.Monitors)
	require.Len(t, refunds.Cells, 2)
	assert.Equal(t, quality.MeanN{Mean: 2.0 / 3, N: 3}, refunds.Cells[0].Grade, "web's two and clip's one: a grade per source of a moment")
	assert.Equal(t, quality.TierFailing, refunds.Cells[0].Tier)
	assert.Equal(t, quality.MeanN{}, refunds.Cells[1].Grade, "r4: nothing")
	assert.Equal(t, quality.TierPassing, refunds.Cells[1].Tier)
	assert.Equal(t, quality.TierNotRun, rows["unused"].Cells[0].Tier)
	assert.Equal(t, 0.7, rows["calm"].Threshold, "the default threshold")
	assert.Equal(t, 10, rows["calm"].ReadableN, "the default readable n")
}

func TestTheEvalsPage(t *testing.T) {
	lf := gradedShop(t)
	ctx := context.Background()
	_, err := lf.m.NewExperiment(ctx, "shop", "ops", quality.ExperimentBody{Question: "refund better?", Evals: []string{"refunds"}})
	require.NoError(t, err)
	p, err := lf.m.EvalView(ctx, "shop", "refunds", "24h", quality.Paging{Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, 2, p.Eval.Version, "the fixture's second version")
	require.Len(t, p.Versions, 2)
	assert.Equal(t, []string{"threshold", "readable_n"}, p.Versions[1].Changed)
	require.NotEmpty(t, p.Trend)
	assert.Equal(t, 3, p.Trend[0].Revision)
	assert.Equal(t, domain.Duration(time.Hour), p.Bucket)
	require.Len(t, p.Monitors, 2)
	require.Len(t, p.Experiments, 1)
	assert.True(t, p.Experiments[0].Decides)
	assert.Len(t, p.Recent.Items, 1)
	assert.NotEmpty(t, p.Recent.Next, "paged")
	_, _, err = serve(t, lf.m, http.MethodGet, "/view/evals/refunds?limit=2", "")
	require.NoError(t, err)
	_, _, err = serve(t, lf.m, http.MethodGet, "/view/evals", "")
	require.NoError(t, err)
}

func TestTheMonitorsViews(t *testing.T) {
	lf := gradedShop(t)
	ctx := context.Background()
	list, err := lf.m.MonitorsList(ctx, "shop", quality.Paging{})
	require.NoError(t, err)
	require.Len(t, list.Items, 3)
	assert.Equal(t, "clip", list.Items[0].Monitor.ID)
	assert.Equal(t, quality.Tally{Counts: quality.Counts{Matched: 2, Clipped: 1}, Graded: 1}, list.Items[0].Week, "its counters and its grades")
	assert.Equal(t, []string{"unused"}, list.Unmonitored)

	p, err := lf.m.MonitorView(ctx, "shop", "web", 0, quality.Paging{Limit: 2})
	require.NoError(t, err)
	require.Len(t, p.Days, 7)
	assert.Equal(t, quality.Tally{Counts: quality.Counts{Matched: 4}, Graded: 4}, p.Days[6].Tally, "today's")
	evals := map[string]quality.EvalMean{}
	for _, e := range p.Evals {
		evals[e.Eval] = e
	}
	assert.Equal(t, quality.MeanN{Mean: 0.5, N: 2}, evals["refunds"].Grade)
	assert.Empty(t, p.Due)
	assert.Len(t, p.Recent.Items, 2)
	assert.NotEmpty(t, p.Recent.Next)
	_, err = lf.m.MonitorView(ctx, "shop", "web", 9, quality.Paging{})
	assert.True(t, domain.HasCode(err, "req.invalid"))
	_, out, err := serve(t, lf.m, http.MethodGet, "/view/monitors/web?days=30", "")
	require.NoError(t, err)
	assert.Len(t, out["days"], 30)
	_, _, err = serve(t, lf.m, http.MethodGet, "/view/monitors", "")
	require.NoError(t, err)
}

func TestTheSessionsQuality(t *testing.T) {
	lf := gradedShop(t)
	v, err := lf.m.SessionView(context.Background(), "shop", "s1", nil)
	require.NoError(t, err)
	assert.Len(t, v.Grades, 5, "refunds twice by web and once by clip, calm twice")
	assert.Equal(t, "web", v.Grades[0].Monitor)
	byEval := map[string]quality.SessionGrade{}
	for _, g := range v.Grades {
		byEval[g.Eval] = g
	}
	assert.Equal(t, 0.8, byEval["refunds"].Threshold, "the grade's colour")
	assert.Equal(t, 1, byEval["refunds"].ReadableN)
	assert.ElementsMatch(t, []string{"refunds", "unused", "calm"}, v.Evals)
	require.Len(t, v.NotGraded, 1, "clip's second, clipped: silence as policy")
	assert.Equal(t, quality.MatchClipped, v.NotGraded[0].Status)
	assert.Empty(t, v.Probes)
	assert.Empty(t, v.Cases)
	_, _, err = serve(t, lf.m, http.MethodGet, "/view/sessions/s1", "")
	require.NoError(t, err)
}

func TestGradesByRevisionForAnIngress(t *testing.T) {
	lf := gradedShop(t)
	v, err := lf.m.IngressView(context.Background(), "shop", "web", "")
	require.NoError(t, err)
	assert.Equal(t, []int{3}, v.Targets)
	byEval := map[string]quality.IngressEval{}
	for _, e := range v.Evals {
		byEval[e.Eval] = e
	}
	require.Len(t, byEval["refunds"].Revisions, 1)
	r3 := byEval["refunds"].Revisions[0]
	assert.Equal(t, 3, r3.Revision)
	assert.True(t, r3.Target)
	assert.Equal(t, quality.MeanN{Mean: 2.0 / 3, N: 3}, r3.Grade)
	assert.Equal(t, quality.MeanN{}, r3.Prior)
	_, _, err = serve(t, lf.m, http.MethodGet, "/view/ingresses/web?window=72h", "")
	require.NoError(t, err)
}

// The matrix's cell read whole: one eval's monitors' grades on one live
// revision, newest first and paged, with the cell's {mean, n}, the eval's
// threshold and readable n, and each grade's checks.
func TestACellsGrades(t *testing.T) {
	lf := gradedShop(t)
	ctx := context.Background()
	v, err := lf.m.CellGradesView(ctx, "shop", "refunds", 3, "", quality.Paging{})
	require.NoError(t, err)
	assert.Equal(t, 3, v.Revision)
	assert.Equal(t, 0.8, v.Threshold)
	assert.Equal(t, 1, v.ReadableN)
	assert.Equal(t, 3, v.Cell.N, "web twice, clip once")
	require.Len(t, v.Items, 3)
	assert.Equal(t, 1, v.Items[0].Checks.Passed+len(v.Items[0].Checks.Failed), "the eval's one check")
	assert.False(t, v.Items[0].MatchedAt.Before(v.Items[2].MatchedAt), "newest first")
	p, err := lf.m.CellGradesView(ctx, "shop", "refunds", 3, "", quality.Paging{Limit: 2})
	require.NoError(t, err)
	assert.Len(t, p.Items, 2)
	assert.NotEmpty(t, p.Next)
	none, err := lf.m.CellGradesView(ctx, "shop", "refunds", 4, "", quality.Paging{})
	require.NoError(t, err)
	assert.Empty(t, none.Items)
	_, err = lf.m.CellGradesView(ctx, "shop", "refunds", 0, "", quality.Paging{})
	assert.True(t, domain.HasCode(err, "req.invalid"))
	_, out, err := serve(t, lf.m, http.MethodGet, "/view/evals/refunds/grades?revision=3&window=7d", "")
	require.NoError(t, err)
	assert.Len(t, out["items"], 3)
}

// A session's quality numbers what it names: each case kept from it by its
// number within its owner (creation order) and the runs that replayed it
// by theirs within the owner's runs; a replay session (its marks name the
// run, the case and the arm) reads which, with both numbers.
func TestTheSessionsQualityNumbersItsCasesAndRuns(t *testing.T) {
	lf := gradedShop(t)
	ctx := context.Background()
	for i, c := range []struct{ id, origin string }{{"c1", "s0"}, {"c2", "s1"}, {"c3", "s1"}} {
		require.NoError(t, lf.store.CreateCase(ctx, quality.Case{ID: c.id, App: "shop", Name: c.id, Benchmark: "bench", Origin: quality.Origin{Session: c.origin, At: 4},
			CreatedAt: T0.Add(time.Duration(i) * time.Minute)}))
	}
	for i, id := range []string{"r1", "r2"} {
		require.NoError(t, lf.store.CreateRun(ctx, quality.Run{ID: id, App: "shop", Owner: quality.OfBenchmark("bench"), Cases: []string{"c1", "c2", "c3"},
			Arms: []quality.Arm{{Name: "baseline", Revision: 3}}, Status: quality.RunPlanned, CreatedAt: T0.Add(time.Duration(i) * time.Hour)}))
	}
	v, err := lf.m.SessionView(ctx, "shop", "s1", nil)
	require.NoError(t, err)
	require.Len(t, v.Cases, 2)
	assert.Equal(t, 2, v.Cases[0].Number, "c2, the benchmark's second")
	assert.Equal(t, 3, v.Cases[1].Number)
	assert.Equal(t, []quality.SessionRun{{ID: "r1", Number: 1}, {ID: "r2", Number: 2}}, v.Cases[0].Runs)
	assert.Nil(t, v.Replay, "s1 is no replay")

	rv, err := lf.m.SessionView(ctx, "shop", "rs", map[string]string{quality.LabelRun: "r2", quality.LabelCase: "c3", quality.LabelArm: "baseline"})
	require.NoError(t, err)
	assert.Equal(t, &quality.SessionReplay{Run: "r2", RunNumber: 2, Owner: quality.OfBenchmark("bench"), Case: "c3", CaseNumber: 3, Arm: "baseline"}, rv.Replay)

	// without the session's marks (the module's own route) the replay is
	// found among the runs' cells, a repeat's session too
	require.NoError(t, lf.store.PutReplay(ctx, quality.Replay{Run: "r2", Case: "c3", Arm: "baseline", Session: "rs", At: T0}))
	require.NoError(t, lf.store.PutReplay(ctx, quality.Replay{Run: "r1", Case: "c2", Arm: "baseline", Session: "rx", At: T0,
		Repeats: []quality.Repeat{{Index: 0, Session: "rx"}, {Index: 1, Session: "ry"}}}))
	own, err := lf.m.SessionView(ctx, "shop", "rs", nil)
	require.NoError(t, err)
	assert.Equal(t, &quality.SessionReplay{Run: "r2", RunNumber: 2, Owner: quality.OfBenchmark("bench"), Case: "c3", CaseNumber: 3, Arm: "baseline"}, own.Replay)
	rep, err := lf.m.SessionView(ctx, "shop", "ry", nil)
	require.NoError(t, err)
	assert.Equal(t, &quality.SessionReplay{Run: "r1", RunNumber: 1, Owner: quality.OfBenchmark("bench"), Case: "c2", CaseNumber: 2, Arm: "baseline", Repeat: "1"}, rep.Replay)
	plain, err := lf.m.SessionView(ctx, "shop", "s1", nil)
	require.NoError(t, err)
	assert.Nil(t, plain.Replay, "s1 is still no replay")
}
