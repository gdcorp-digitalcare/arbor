package quality_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/quality"
	evalmem "github.com/loaapp/arbor/module/quality/store/memory"
)

// The experiment (docs/2026-11-08-design-eval-v2.md §3, §4 "The experiment is a
// loop"): a base revision, numbered immutable candidates, its cases each
// tuning or held out, the evals it decides by and its objective, its runs and its
// conclusion.

var brief = domain.Overlay{"prompt.style": json.RawMessage(`{"text":"brief"}`)}

// experiment writes an experiment of shop over copies of cases (the last
// held out when hold), deciding by the ships eval, with a first candidate
// brief.
func experiment(t *testing.T, f *runFixture, hold bool, cases ...string) quality.Experiment {
	t.Helper()
	ctx := context.Background()
	shipsEval(t, f)
	e, err := f.m.NewExperiment(ctx, "shop", "ops", quality.ExperimentBody{Question: "does a brief style ship it?", Base: quality.Base{Revision: 3},
		Evals: []string{"ships"}, Cases: cases, Candidates: []quality.CandidateBody{{Overlay: brief, Note: "brief"}}})
	require.NoError(t, err)
	if hold {
		own := casesOf(t, f, e.ID)
		yes := true
		_, err = f.m.MarkCase(ctx, "shop", quality.Owner{Experiment: e.ID}, own[len(own)-1], quality.CaseMarks{Holdout: &yes})
		require.NoError(t, err)
	}
	return e
}

// casesOf is the ids of the cases an experiment owns, oldest first.
func casesOf(t *testing.T, f *runFixture, experiment string) []string {
	t.Helper()
	cs, err := f.m.ListCases(context.Background(), "shop", quality.CaseFilter{Experiment: experiment})
	require.NoError(t, err)
	var out []string
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

// runOf runs and waits for the run to settle.
func runOf(t *testing.T, f *runFixture, run func() (quality.Run, error)) quality.Run {
	t.Helper()
	r, err := run()
	require.NoError(t, err)
	settle(t, f.m, r.ID)
	got, err := f.m.GetRun(context.Background(), "shop", r.ID)
	require.NoError(t, err)
	return got
}

// An experiment is written proposed: the base resolved to a revision,
// candidates numbered from c1, the evals and the objective the app's, the
// cases named kept into it (copies, the source the case); what is malformed is refused, a detail per field, writing nothing.
func TestAnExperimentIsWritten(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	e := experiment(t, f, false, a.ID)
	assert.Equal(t, quality.ExperimentProposed, e.Status)
	assert.Equal(t, 3, e.Base)
	require.Len(t, e.Candidates, 1)
	assert.Equal(t, "c1", e.Candidates[0].Name)
	assert.Equal(t, quality.CandidateProposed, e.Candidates[0].Status)
	own, err := f.m.ListCases(ctx, "shop", quality.CaseFilter{Experiment: e.ID})
	require.NoError(t, err)
	require.Len(t, own, 1, "a copy of the case")
	assert.NotEqual(t, a.ID, own[0].ID)
	assert.Equal(t, &quality.Source{Case: a.ID}, own[0].Source)
	assert.Equal(t, a.Origin.Prefix, own[0].Origin.Prefix, "the prefix shared")
	still, err := f.m.GetCase(ctx, "shop", a.ID)
	require.NoError(t, err)
	assert.Equal(t, "smoke", still.Benchmark, "the original stays its owner's")
	latest, err := f.m.NewExperiment(ctx, "shop", "ops", quality.ExperimentBody{Question: "q"})
	require.NoError(t, err)
	assert.Equal(t, 7, latest.Base, "no base: the latest revision, resolved")

	floor, over := 0.5, 1.5
	for name, tc := range map[string]struct {
		b      quality.ExperimentBody
		fields []string
	}{
		"no question":              {quality.ExperimentBody{}, []string{"question"}},
		"both bases":               {quality.ExperimentBody{Question: "q", Base: quality.Base{Revision: 2, Label: "prod"}}, []string{"base"}},
		"an unknown eval":          {quality.ExperimentBody{Question: "q", Evals: []string{"nope"}}, []string{"evals[0]"}},
		"an eval twice":            {quality.ExperimentBody{Question: "q", Evals: []string{"ships", "ships"}}, []string{"evals[1]"}},
		"an objective of no evals": {quality.ExperimentBody{Question: "q", Objective: &quality.Objective{}}, []string{"objective.evals"}},
		"an objective's stranger": {quality.ExperimentBody{Question: "q", Evals: []string{"ships"}, Objective: &quality.Objective{Evals: []quality.ObjectiveTerm{{Eval: "other", Weight: 1}}}},
			[]string{"objective.evals[0].eval"}},
		"a weight over one": {quality.ExperimentBody{Question: "q", Objective: &quality.Objective{Evals: []quality.ObjectiveTerm{{Eval: "ships", Weight: over, Floor: &floor}}}},
			[]string{"objective.evals[0].weight"}},
		"a floor over one": {quality.ExperimentBody{Question: "q", Objective: &quality.Objective{Evals: []quality.ObjectiveTerm{{Eval: "ships", Weight: 1, Floor: &over}}}},
			[]string{"objective.evals[0].floor"}},
		"a cost weight":       {quality.ExperimentBody{Question: "q", Objective: &quality.Objective{Evals: []quality.ObjectiveTerm{{Eval: "ships", Weight: 1}}, CostWeight: -1}}, []string{"objective.cost_weight"}},
		"an empty candidate":  {quality.ExperimentBody{Question: "q", Candidates: []quality.CandidateBody{{}}}, []string{"candidates[0].overlay"}},
		"an app key":          {quality.ExperimentBody{Question: "q", Candidates: []quality.CandidateBody{{Overlay: domain.Overlay{"app.budget.session_micros": json.RawMessage(`5`)}}}}, []string{"candidates[0].overlay.app.budget.session_micros"}},
		"an unknown case":     {quality.ExperimentBody{Question: "q", Cases: []string{"nope"}}, []string{"cases[0]"}},
		"a holdout of all":    {quality.ExperimentBody{Question: "q", Holdout: quality.HoldoutPolicy{Share: 1}}, []string{"holdout.share"}},
		"a case twice":        {quality.ExperimentBody{Question: "q", Cases: []string{a.ID, a.ID}}, []string{"cases[1]"}},
		"a gather of nothing": {quality.ExperimentBody{Question: "q", Gather: &quality.Gather{}}, []string{"gather.eval"}},
	} {
		_, err := f.m.NewExperiment(ctx, "shop", "ops", tc.b)
		if assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err) {
			assert.Equal(t, tc.fields, detailFields(err), name)
		}
	}
	es, err := f.m.ListExperiments(ctx, "shop", "")
	require.NoError(t, err)
	assert.Len(t, es, 2, "the refusals wrote nothing")
}

// Candidates are numbered and immutable: a tweak is a new candidate; a
// drop hides it (kept in the run history), a restore brings it back to
// where it was; dropped twice, restored when not dropped, an unknown one
// and a concluded experiment are refused.
func TestCandidates(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	e := experiment(t, f, false, a.ID)
	_, c2, err := f.m.AddCandidate(ctx, "shop", "ana", e.ID, quality.CandidateBody{Overlay: domain.Overlay{"prompt.style": json.RawMessage(`{"text":"warm"}`)}, Note: " warmer "})
	require.NoError(t, err)
	assert.Equal(t, "c2", c2.Name, "the next number")
	assert.Equal(t, "warmer", c2.Note)
	assert.Equal(t, "ana", c2.CreatedBy)
	_, _, err = f.m.AddCandidate(ctx, "shop", "ana", e.ID, quality.CandidateBody{})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a candidate is a change: %v", err)

	got, err := f.m.DropCandidate(ctx, "shop", e.ID, "c1")
	require.NoError(t, err)
	c1, _ := got.Candidate("c1")
	assert.Equal(t, quality.CandidateDropped, c1.Status)
	require.NotNil(t, c1.DroppedAt)
	_, err = f.m.DropCandidate(ctx, "shop", e.ID, "c1")
	assert.True(t, domain.HasCode(err, quality.CodeCandidateStatus), "dropped twice: %v", err)
	_, err = f.m.DropCandidate(ctx, "shop", e.ID, "c9")
	assert.True(t, domain.HasCode(err, quality.CodeCandidateNotFound), "%v", err)
	_, err = f.m.RestoreCandidate(ctx, "shop", e.ID, "c2")
	assert.True(t, domain.HasCode(err, quality.CodeCandidateStatus), "a restore is a dropped one's: %v", err)
	got, err = f.m.RestoreCandidate(ctx, "shop", e.ID, "c1")
	require.NoError(t, err)
	c1, _ = got.Candidate("c1")
	assert.Equal(t, quality.CandidateProposed, c1.Status, "back to where it was: never run")
	assert.Nil(t, c1.DroppedAt)

	// through the routes: the listing hides the dropped unless asked
	code, _, err := serve(t, f.m, http.MethodPost, "/experiments/"+e.ID+"/candidates/c2/drop", "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	_, list, err := serve(t, f.m, http.MethodGet, "/experiments/"+e.ID+"/candidates", "")
	require.NoError(t, err)
	assert.Len(t, list["items"], 1, "c2 is dropped")
	_, list, err = serve(t, f.m, http.MethodGet, "/experiments/"+e.ID+"/candidates?all=true", "")
	require.NoError(t, err)
	assert.Len(t, list["items"], 2)
	code, c3, err := serve(t, f.m, http.MethodPost, "/experiments/"+e.ID+"/candidates", `{"overlay":{"prompt.style":{"text":"terse"}}}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusCreated, code)
	assert.Equal(t, "c3", c3["name"])

	_, err = f.m.Conclude(ctx, "shop", "ops", e.ID, quality.ConcludeBody{Abandon: true})
	require.NoError(t, err)
	_, _, err = f.m.AddCandidate(ctx, "shop", "ana", e.ID, quality.CandidateBody{Overlay: brief})
	assert.True(t, domain.HasCode(err, quality.CodeExperimentConcluded), "%v", err)
}

// The gather is stored and shown (running it is the next wave's): its
// eval one of the app's, the window and the limit defaulted.
func TestTheGatherIsStored(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	e := experiment(t, f, false)
	open := true
	got, err := f.m.SetGather(ctx, "shop", e.ID, quality.Gather{Eval: "ships", Ingress: "web", Labels: map[string]string{"tier": "gold"}, Open: &open})
	require.NoError(t, err)
	assert.Equal(t, &quality.Gather{Eval: "ships", Window: domain.Duration(quality.DefaultGatherWindow), Ingress: "web", Labels: map[string]string{"tier": "gold"}, Open: &open,
		Limit: quality.DefaultGatherLimit}, got.Gather)
	assert.Nil(t, got.Gather.LastRun, "never run")
	_, err = f.m.SetGather(ctx, "shop", e.ID, quality.Gather{Eval: "nope"})
	assert.Equal(t, []string{"gather.eval"}, detailFields(err))
	_, err = f.m.SetGather(ctx, "shop", e.ID, quality.Gather{Eval: "ships", Limit: 9999})
	assert.Equal(t, []string{"gather.limit"}, detailFields(err))
	code, out, err := serve(t, f.m, http.MethodPut, "/experiments/"+e.ID+"/gather", `{"eval":"ships","window":"24h","limit":5}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "24h0m0s", out["gather"].(map[string]any)["window"])
}

// A run of an experiment replays its tuning cases (never the
// holdout) under its base and its live candidates, ranked by its
// objective (none: its evals alike); the experiment moves to testing, each
// candidate run to run, and records the runs that included it. With no
// candidate or no tuning case it is refused.
func TestAnExperimentRuns(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	b, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("b", 14))
	require.NoError(t, err)
	e := experiment(t, f, true, a.ID, b.ID)
	own := casesOf(t, f, e.ID)
	run := runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{})
	})
	require.Equal(t, quality.RunDone, run.Status, "%+v", run)
	assert.Equal(t, own[:1], run.Cases, "the tuning cases only: the holdout is the holdout run's")
	assert.Equal(t, quality.OfExperiment(e.ID), run.Owner)
	assert.Equal(t, e.ID, run.Experiment())
	assert.Empty(t, run.Benchmark())
	assert.False(t, run.Holdout)
	require.Len(t, run.Arms, 2)
	assert.Equal(t, quality.Arm{Name: quality.BaseArm, Revision: 3}, run.Arms[0], "the base, the baseline")
	assert.Equal(t, quality.Arm{Name: "c1", Candidate: "c1", Revision: 3, Overlay: brief}, run.Arms[1], "the candidate on the base")
	assert.Equal(t, quality.GradeSource{Kind: quality.SourceRun, Run: run.ID, RunKind: quality.RunExperiment}, run.Source())
	s := summaryOf(t, run)
	assert.Equal(t, []string{quality.BaseArm, "c1"}, s.Ranked, "the base ships, brief does not")
	res, err := f.m.Replay(ctx, "shop", run.ID, own[0], "c1")
	require.NoError(t, err)
	assert.Equal(t, quality.GradeSource{Kind: quality.SourceRun, Run: run.ID, RunKind: quality.RunExperiment}, res.Grades[0].Source, "the grade's source")

	got, err := f.m.GetExperiment(ctx, "shop", e.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.ExperimentTesting, got.Status)
	c1, _ := got.Candidate("c1")
	assert.Equal(t, quality.CandidateRun, c1.Status)
	assert.Equal(t, []string{run.ID}, c1.Runs)

	_, err = f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{Candidates: []string{"c9"}})
	assert.Equal(t, []string{"candidates[0]"}, detailFields(err), "an unknown candidate")
	_, err = f.m.DropCandidate(ctx, "shop", e.ID, "c1")
	require.NoError(t, err)
	_, err = f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{Candidates: []string{"c1"}})
	assert.Equal(t, []string{"candidates[0]"}, detailFields(err), "a dropped candidate")
	_, err = f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{})
	assert.Equal(t, []string{"candidates"}, detailFields(err), "no live candidate")
	_, err = f.m.RestoreCandidate(ctx, "shop", e.ID, "c1")
	require.NoError(t, err)
	_, err = f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{RunBody: quality.RunBody{Policy: quality.Policy{Repeat: 21}}})
	assert.Equal(t, []string{"policy.repeat"}, detailFields(err))
	none := experiment(t, f, false)
	_, err = f.m.RunExperiment(ctx, "shop", "ops", none.ID, quality.ExperimentRunBody{})
	assert.Equal(t, []string{"cases"}, detailFields(err), "no case to tune on")
}

// The holdout (§4: the guard against "run until it agrees with me"): a
// run flagged holdout of the experiment's held-out cases under the base and
// the candidates a run has tried, each candidate's holdout graded once;
// none held out, no candidate left, or one never run, is refused.
func TestTheHoldoutIsGradedOnce(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	b, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("b", 14))
	require.NoError(t, err)
	e := experiment(t, f, true, a.ID, b.ID)
	_, err = f.m.Holdout(ctx, "shop", "ops", e.ID, quality.HoldoutBody{})
	assert.True(t, domain.HasCode(err, quality.CodeHoldoutGiven), "no candidate was run yet: %v", err)
	runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{})
	})
	_, _, err = f.m.AddCandidate(ctx, "shop", "ops", e.ID, quality.CandidateBody{Overlay: domain.Overlay{"prompt.style": json.RawMessage(`{"text":"warm"}`)}})
	require.NoError(t, err)
	_, err = f.m.Holdout(ctx, "shop", "ops", e.ID, quality.HoldoutBody{Candidates: []string{"c2"}})
	assert.True(t, domain.HasCode(err, quality.CodeCandidateStatus), "c2 was never run: %v", err)

	held := runOf(t, f, func() (quality.Run, error) { return f.m.Holdout(ctx, "shop", "ops", e.ID, quality.HoldoutBody{}) })
	require.Equal(t, quality.RunDone, held.Status, "%+v", held)
	assert.True(t, held.Holdout)
	assert.Equal(t, casesOf(t, f, e.ID)[1:], held.Cases, "the held-out cases only")
	assert.Equal(t, []string{quality.BaseArm, "c1"}, []string{held.Arms[0].Name, held.Arms[1].Name}, "c1, the one run")
	assert.Equal(t, quality.RunHoldout, held.Source().RunKind)
	_, err = f.m.Holdout(ctx, "shop", "ops", e.ID, quality.HoldoutBody{})
	assert.True(t, domain.HasCode(err, quality.CodeHoldoutGiven), "graded once: %v", err)
	_, err = f.m.Holdout(ctx, "shop", "ops", e.ID, quality.HoldoutBody{Candidates: []string{"c1"}})
	assert.True(t, domain.HasCode(err, quality.CodeHoldoutGiven), "named again: %v", err)

	rep, err := f.m.ExperimentView(ctx, "shop", e.ID)
	require.NoError(t, err)
	require.NotNil(t, rep.Latest)
	assert.NotEqual(t, held.ID, rep.Latest.Run, "the tuning run's grid")
	require.Len(t, rep.Holdout, 1, "the holdout apart")
	assert.Equal(t, held.ID, rep.Holdout[0].Run)

	open := experiment(t, f, false, a.ID)
	runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", open.ID, quality.ExperimentRunBody{})
	})
	_, err = f.m.Holdout(ctx, "shop", "ops", open.ID, quality.HoldoutBody{})
	assert.Equal(t, []string{"cases"}, detailFields(err), "nothing held out")
}

// The objective weighs the evals' means against cost; an arm under an
// eval's floor ranks after every arm that is not; ties share a rank. An
// eval that graded a case's original and did not fire on its replay says
// so: fired on N of M.
func TestTheObjectiveRanks(t *testing.T) {
	floor := 0.5
	run := quality.Run{Cases: []string{"c"}, Arms: []quality.Arm{{Name: "base"}, {Name: "c1"}, {Name: "c2"}},
		Objective: &quality.Objective{Evals: []quality.ObjectiveTerm{{Eval: "ships", Weight: 1, Floor: &floor}, {Eval: "tone", Weight: 0.5}}, CostWeight: 0.5}}
	v := func(x float64) *float64 { return &x }
	g := func(eval string, x float64) quality.Grade { return quality.Grade{Eval: eval, Value: v(x)} }
	reps := []quality.Replay{
		{Case: "c", Arm: "base", State: quality.ReplayDone, Grades: []quality.Grade{g("ships", 0.6), g("tone", 0.2)}, Meter: domain.Meter{domain.CounterCostMicros: 100}},
		{Case: "c", Arm: "c1", State: quality.ReplayDone, Grades: []quality.Grade{g("ships", 0.4), g("tone", 1)}, Meter: domain.Meter{domain.CounterCostMicros: 50}},
		{Case: "c", Arm: "c2", State: quality.ReplayDone, Grades: []quality.Grade{g("ships", 0.9), g("tone", 0.4)}, Meter: domain.Meter{domain.CounterCostMicros: 200}},
	}
	s := quality.Summarize(run, nil, reps)
	assert.Equal(t, []string{"c2", "base", "c1"}, s.Ranked, "c2 outweighs its cost; c1 is under the ships floor")
	byArm := map[string]quality.ArmSummary{}
	for _, a := range s.Arms {
		byArm[a.Arm] = a
	}
	assert.Equal(t, 0.6, *byArm["c2"].Objective, "0.9 + 0.5×0.4 − 0.5×200/200")
	assert.Equal(t, 0.45, *byArm["base"].Objective, "0.6 + 0.5×0.2 − 0.5×100/200")
	assert.Equal(t, 1, byArm["c2"].Rank)
	assert.Equal(t, 2, byArm["base"].Rank)
	assert.True(t, byArm["c1"].BelowFloor)
	assert.Equal(t, 3, byArm["c1"].Rank)

	vv := 1.0
	cases := map[string]*quality.Case{"c": {ID: "c", Grades: []quality.Grade{{Eval: "ships", Value: &vv}, {Eval: "escalates", Value: &vv}}}}
	s = quality.Summarize(quality.Run{Cases: []string{"c"}, Arms: run.Arms}, cases, reps)
	for _, a := range s.Arms {
		for _, e := range a.Evals {
			switch e.Eval {
			case "ships":
				assert.Equal(t, &quality.Fired{N: 1, Of: 1}, e.Fired, a.Arm)
				assert.Zero(t, e.Unfired, a.Arm)
			case "escalates":
				assert.Equal(t, &quality.Fired{N: 0, Of: 1}, e.Fired, "%s: fired on the original, not on the replay", a.Arm)
				assert.Equal(t, 1, e.Unfired, "%s: didn't fire", a.Arm)
				assert.Zero(t, e.Count)
			case "tone":
				assert.Nil(t, e.Fired, "the original was not graded by it")
				assert.Zero(t, e.Unfired)
			}
		}
	}
}

// The conclusion: a promote stages the candidate's overlay into the
// app's draft through the host (from latest by default, or tested), on
// the experiment's base, every key as it is, the note naming the
// experiment, the candidate and its rank; the experiment is concluded,
// the candidate promoted. Abandon drops every candidate left. A candidate
// never run, a from that is neither, both or neither of promote and
// abandon, and a second conclusion are refused; a promote the node
// refuses records nothing.
func TestTheConclusion(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	e := experiment(t, f, false, a.ID)
	_, err = f.m.Conclude(ctx, "shop", "ops", e.ID, quality.ConcludeBody{Promote: "c1"})
	assert.True(t, domain.HasCode(err, quality.CodeCandidateStatus), "never run: %v", err)
	runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{})
	})
	for name, b := range map[string]quality.ConcludeBody{
		"neither":         {},
		"both":            {Promote: "c1", Abandon: true},
		"a from nowhere":  {Promote: "c1", From: "nowhere"},
		"abandon, tested": {Abandon: true, From: quality.PromoteFromTested},
	} {
		_, err := f.m.Conclude(ctx, "shop", "ops", e.ID, b)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err)
	}
	h.promoteErr = domain.Invalid("the draft is blocked")
	_, err = f.m.Conclude(ctx, "shop", "ops", e.ID, quality.ConcludeBody{Promote: "c1"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	got, err := f.m.GetExperiment(ctx, "shop", e.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.ExperimentTesting, got.Status, "a refused promote records nothing")
	h.promoteErr = nil

	h.baseDiff = []quality.BaseDiff{{Key: "actor.front.model.temperature", Tested: json.RawMessage(`0.5`), Latest: json.RawMessage(`0.9`)}}
	code, out, err := serve(t, f.m, http.MethodPost, "/experiments/"+e.ID+"/conclude", `{"promote":"c1","note":"ship the brief one"}`)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code, "%v", out)
	assert.Equal(t, map[string]any{"base_revision": 7.0}, out["draft"], "the host's draft")
	assert.Equal(t, []any{map[string]any{"key": "actor.front.model.temperature", "tested": 0.5, "latest": 0.9}}, out["base_diff"])
	w := out["warnings"].([]any)[0].(map[string]any)
	assert.Equal(t, quality.WarnBaseMoved, w["code"])
	got, err = f.m.GetExperiment(ctx, "shop", e.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.ExperimentConcluded, got.Status)
	assert.Equal(t, quality.OutcomePromoted, got.Conclusion.Outcome)
	assert.Equal(t, "c1", got.Conclusion.Candidate)
	assert.Equal(t, "ship the brief one", got.Conclusion.Note)
	c1, _ := got.Candidate("c1")
	assert.Equal(t, quality.CandidatePromoted, c1.Status)
	require.NotNil(t, c1.Promoted)
	assert.Equal(t, quality.PromoteFromLatest, c1.Promoted.From, "the default")
	h.mu.Lock()
	require.Len(t, h.promotions, 1)
	p := h.promotions[0]
	h.mu.Unlock()
	assert.Equal(t, quality.Base{Revision: 3}, p.base, "on the experiment's base")
	assert.Equal(t, brief, p.overlay)
	assert.True(t, strings.HasPrefix(p.note, "ship the brief one"), "the author's note first: %s", p.note)
	assert.Contains(t, p.note, "experiment "+e.ID+", candidate c1")
	assert.Contains(t, p.note, "ranked 2 of 2", "its rank in the latest run")
	_, err = f.m.Conclude(ctx, "shop", "ops", e.ID, quality.ConcludeBody{Abandon: true})
	assert.True(t, domain.HasCode(err, quality.CodeExperimentConcluded), "%v", err)

	gone := experiment(t, f, false, a.ID)
	out2, err := f.m.Conclude(ctx, "shop", "ana", gone.ID, quality.ConcludeBody{Abandon: true, Note: "not worth it"})
	require.NoError(t, err)
	assert.Equal(t, quality.OutcomeAbandoned, out2.Experiment.Conclusion.Outcome)
	assert.Equal(t, quality.CandidateDropped, out2.Experiment.Candidates[0].Status, "every candidate left dropped")
	h.mu.Lock()
	assert.Len(t, h.promotions, 1, "an abandon stages nothing")
	h.mu.Unlock()
}

// The conclude route asks for the module's write action and for the scope
// the catalog's draft routes need.
func TestTheConcludeRouteNeedsTheDraftsScope(t *testing.T) {
	f := newFixture(t)
	var found bool
	for _, rt := range f.m.Routes() {
		if rt.Path == "/experiments/{id}/conclude" {
			found = true
			assert.Equal(t, quality.ActionWrite, rt.Action)
			assert.Equal(t, []string{domain.ScopeSettingsWrite}, rt.Scopes)
		}
	}
	assert.True(t, found)
	rt, vals, ok := module.Match(f.m, http.MethodPost, "/experiments/x1/conclude")
	require.True(t, ok)
	op := domain.Caller{Identity: domain.Identity{Subject: "ops", Audience: "employee", Scopes: []string{domain.ScopeSessionsReadAll}}, Kind: domain.CallerOperator}
	err := module.Serve(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/x/experiments/x1/conclude", strings.NewReader(`{"abandon":true}`)), rt, vals,
		module.Request{Scope: domain.ModuleScope{App: "shop"}, Caller: op})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "an operator without settings:write: %v", err)
}

// The report and the listing's rows: one call each. The report holds the
// latest tuning run's grid (mean, count, delta against the base, cost per
// arm), the holdout apart (empty until it ran), each run's eval versions
// flagged when they differ from the latest's, the lineage, and per
// candidate the runs that included it and its best delta; a row holds the
// current candidate, the dropped count, the cases, the latest verdict and
// the cost.
func TestTheReportAndTheRows(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	e := experiment(t, f, false, a.ID)
	rep, err := f.m.ExperimentView(ctx, "shop", e.ID)
	require.NoError(t, err)
	assert.Nil(t, rep.Latest, "no run yet")
	assert.Equal(t, []quality.ReportRun{}, rep.Holdout)
	first := runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{})
	})
	// the eval changes: the second run is measured with another ruler
	_, err = f.m.PutEval(ctx, "shop", "ops", "ships", quality.EvalBody{Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"front"}}}`),
		Checks: []json.RawMessage{json.RawMessage(lookupCheck)}})
	require.NoError(t, err)
	second := runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{})
	})

	rep, err = f.m.ExperimentView(ctx, "shop", e.ID)
	require.NoError(t, err)
	require.NotNil(t, rep.Latest)
	assert.Equal(t, second.ID, rep.Latest.Run)
	byArm := map[string]quality.GridCell{}
	for _, c := range rep.Latest.Grid {
		byArm[c.Arm] = c
	}
	assert.Equal(t, quality.MeanN{Mean: 1, N: 1}, byArm[quality.BaseArm].Grade)
	assert.Nil(t, byArm[quality.BaseArm].Delta, "the base has no delta")
	assert.Equal(t, quality.MeanN{Mean: 0, N: 1}, byArm["c1"].Grade, "brief makes no lookup")
	require.NotNil(t, byArm["c1"].Delta)
	assert.Equal(t, -1.0, *byArm["c1"].Delta)
	assert.Len(t, rep.Latest.Arms, 2)
	assert.Positive(t, rep.Latest.Arms[0].CostMicros)
	assert.True(t, rep.RulersDiffer, "two versions of ships")
	require.Len(t, rep.Runs, 2)
	assert.Equal(t, first.ID, rep.Runs[0].Run, "oldest first")
	assert.True(t, rep.Runs[0].Differs)
	assert.False(t, rep.Runs[1].Differs)
	require.Len(t, rep.Lineage, 2, "per eval, per tuning run")
	assert.Equal(t, "c1", rep.Lineage[0].Candidate)
	require.Len(t, rep.Candidates, 1)
	assert.Equal(t, []string{first.ID, second.ID}, rep.Candidates[0].Runs)
	require.NotNil(t, rep.Candidates[0].BestDelta)
	assert.Equal(t, -1.0, *rep.Candidates[0].BestDelta)

	_, _, err = f.m.AddCandidate(ctx, "shop", "ops", e.ID, quality.CandidateBody{Overlay: domain.Overlay{"prompt.style": json.RawMessage(`{"text":"warm"}`), "var.tone": json.RawMessage(`"x"`)}})
	require.NoError(t, err)
	_, err = f.m.DropCandidate(ctx, "shop", e.ID, "c1")
	require.NoError(t, err)
	rows, err := f.m.ExperimentRows(ctx, "shop", "")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	row := rows[0]
	assert.Equal(t, e.Question, row.Question)
	assert.Equal(t, 3, row.Base)
	assert.Equal(t, &quality.CurrentView{Name: "c2", Status: quality.CandidateProposed, Keys: []string{"prompt.style", "var.tone"}}, row.Current)
	assert.Equal(t, 1, row.Dropped)
	assert.Equal(t, 1, row.Cases)
	assert.Nil(t, row.Latest, "c2 was not run yet")
	assert.Positive(t, row.CostMicros)
	_, err = f.m.RestoreCandidate(ctx, "shop", e.ID, "c1")
	require.NoError(t, err)
	_, err = f.m.DropCandidate(ctx, "shop", e.ID, "c2")
	require.NoError(t, err)
	rows, err = f.m.ExperimentRows(ctx, "shop", "")
	require.NoError(t, err)
	assert.Equal(t, &quality.RowVerdict{Run: second.ID, Candidate: "c1", Better: 0, Of: 1, MeanDelta: -1}, rows[0].Latest)
	code, page, err := serve(t, f.m, http.MethodGet, "/view/experiments?status=testing", "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	require.Len(t, page["items"], 1)
	assert.Equal(t, "c1", page["items"].([]any)[0].(map[string]any)["current"].(map[string]any)["name"], "the listing's row")
	code, out, err := serve(t, f.m, http.MethodGet, "/view/experiments/"+e.ID, "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, second.ID, out["latest"].(map[string]any)["run"])
	_, entities, err := serve(t, f.m, http.MethodGet, "/experiments?status=testing", "")
	require.NoError(t, err)
	require.Len(t, entities["items"], 1)
	assert.Equal(t, e.ID, entities["items"].([]any)[0].(map[string]any)["id"], "the collection: the experiments themselves")
	assert.Nil(t, entities["items"].([]any)[0].(map[string]any)["current"])
}

// Deleting an experiment takes its cases and its runs (their kept
// replays let go); the cases its were copied from stay; one with a run
// going is refused.
func TestAnExperimentIsDeleted(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	e := experiment(t, f, false, a.ID)
	h.setHold(true)
	r, err := f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{RunBody: quality.RunBody{Policy: quality.Policy{Keep: true}}})
	require.NoError(t, err)
	<-h.started
	assert.True(t, domain.HasCode(f.m.DeleteExperiment(ctx, "shop", e.ID), quality.CodeRunStatus), "a run going")
	h.release()
	settle(t, f.m, r.ID)
	code, _, err := serve(t, f.m, http.MethodDelete, "/experiments/"+e.ID, "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, code)
	_, err = f.m.GetExperiment(ctx, "shop", e.ID)
	assert.True(t, domain.HasCode(err, quality.CodeExperimentNotFound))
	assert.Empty(t, casesOf(t, f, e.ID), "its cases went with it")
	_, err = f.m.GetRun(ctx, "shop", r.ID)
	assert.True(t, domain.HasCode(err, quality.CodeRunNotFound), "its runs too")
	assert.Equal(t, 2, h.count(&h.purged), "their kept replays let go")
	_, err = f.m.GetCase(ctx, "shop", a.ID)
	require.NoError(t, err, "the case it copied stays")
}

// A benchmark's run: its cases under an arm per revision asked, named
// r<revision> (never a candidate), the latest's alone by default; owned
// by the benchmark, no ranking, its grades' source a benchmark run's; its
// history keyed by revision, each the newest run that scored it: the
// score (the mean of every grade over the arm's cells), the band and per
// eval the mean, count and cost.
func TestABenchmarkRunsAgainstARevision(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	_, err := f.m.PutBenchmark(ctx, "shop", "ops", "nightly", quality.BenchmarkBody{EveryRevision: true})
	require.NoError(t, err)
	_, err = f.m.CreateCase(ctx, "shop", "ops", quality.Owner{Benchmark: "nightly"}, checked("a", 12))
	require.NoError(t, err)
	shipsEval(t, f)
	// revision 8 is brief: it ships nothing
	h.mu.Lock()
	h.revisionOverlay = map[int]domain.Overlay{8: brief}
	h.mu.Unlock()
	code, out, err := serve(t, f.m, http.MethodPost, "/benchmarks/nightly/runs", `{"revisions":[7,8]}`)
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, code)
	id := out["id"].(string)
	settle(t, f.m, id)
	run, err := f.m.GetRun(ctx, "shop", id)
	require.NoError(t, err)
	assert.Equal(t, []quality.Arm{{Name: "r7", Revision: 7}, {Name: "r8", Revision: 8}}, run.Arms, "an arm per revision, as asked")
	assert.Equal(t, quality.OfBenchmark("nightly"), run.Owner)
	assert.Equal(t, "nightly", run.Benchmark())
	assert.Empty(t, run.Experiment())
	assert.Nil(t, run.Objective, "no ranking")
	assert.Equal(t, quality.RunOfBenchmark, run.Source().RunKind)
	one := runOf(t, f, func() (quality.Run, error) {
		return f.m.RunBenchmark(ctx, "shop", "ops", "nightly", quality.BenchmarkRunBody{})
	})
	assert.Equal(t, []quality.Arm{{Name: "r7", Revision: 7}}, one.Arms, "the latest's alone by default")
	_, list, err := serve(t, f.m, http.MethodGet, "/benchmarks/nightly/runs", "")
	require.NoError(t, err)
	assert.Len(t, list["items"], 2)
	_, all, err := serve(t, f.m, http.MethodGet, "/runs?owner=benchmark&id=nightly", "")
	require.NoError(t, err)
	assert.Len(t, all["items"], 2, "every owner's runs read as runs")

	hist, err := f.m.History(ctx, "shop", "nightly")
	require.NoError(t, err)
	require.Len(t, hist, 2, "a point per revision, newest first")
	assert.Equal(t, 8, hist[0].Revision)
	assert.Equal(t, id, hist[0].Run)
	assert.Equal(t, &quality.MeanN{Mean: 0, N: 1}, hist[0].Score, "the mean of every grade over the arm's cells, with its count")
	assert.Equal(t, quality.BandPoor, hist[0].Band)
	require.Len(t, hist[0].Evals, 1)
	assert.Equal(t, quality.BenchmarkReading{Eval: "ships", Grade: quality.MeanN{Mean: 0, N: 1}}, hist[0].Evals[0], "r8 regressed")
	assert.Positive(t, hist[0].CostMicros)
	assert.Equal(t, 7, hist[1].Revision)
	assert.Equal(t, one.ID, hist[1].Run, "the newest run that scored it")
	assert.Equal(t, &quality.MeanN{Mean: 1, N: 1}, hist[1].Score)
	assert.Equal(t, quality.BandGood, hist[1].Band)
	assert.Equal(t, []quality.BenchmarkReading{{Eval: "ships", Grade: quality.MeanN{Mean: 1, N: 1}}}, hist[1].Evals)
	_, got, err := serve(t, f.m, http.MethodGet, "/view/benchmarks/nightly", "")
	require.NoError(t, err)
	assert.Len(t, got["history"], 2)
	assert.Len(t, got["runs"], 2, "the runs, newest first")
	assert.Equal(t, one.ID, got["runs"].([]any)[0].(map[string]any)["id"])
	assert.Len(t, got["cases"], 1)
	assert.Equal(t, map[string]any{"tuning": 1.0, "holdout": 0.0, "regression": 0.0}, got["tally"])

	_, err = f.m.RunBenchmark(ctx, "shop", "ops", "nightly", quality.BenchmarkRunBody{Revisions: []int{-1}})
	assert.Equal(t, []string{"revisions[0]"}, detailFields(err))
	_, err = f.m.RunBenchmark(ctx, "shop", "ops", "nightly", quality.BenchmarkRunBody{Revisions: []int{7, 7}})
	assert.Equal(t, []string{"revisions[1]"}, detailFields(err))
	_, err = f.m.PutBenchmark(ctx, "shop", "ops", "empty", quality.BenchmarkBody{})
	require.NoError(t, err)
	_, err = f.m.RunBenchmark(ctx, "shop", "ops", "empty", quality.BenchmarkRunBody{})
	assert.Equal(t, []string{"benchmark"}, detailFields(err))
}

// An experiment's case is tuning or held out, its own attribute: a case
// kept into the experiment is held out as its policy holds it by default
// (by its id and the seed), and one case can be flipped; the listing marks
// each; a case of another owner is not flipped through it.
func TestAnExperimentsCasesAreTuningOrHeldOut(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	shipsEval(t, f)
	p := quality.HoldoutPolicy{Share: 0.5, Seed: 11}
	var sources []string
	for i := range 8 {
		c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked(fmt.Sprintf("c%d", i), 12))
		require.NoError(t, err)
		sources = append(sources, c.ID)
	}
	e, err := f.m.NewExperiment(ctx, "shop", "ops", quality.ExperimentBody{Question: "q", Holdout: p, Cases: sources})
	require.NoError(t, err)
	cs, err := f.m.ListCases(ctx, "shop", quality.CaseFilter{Experiment: e.ID})
	require.NoError(t, err)
	require.Len(t, cs, 8)
	held := 0
	for _, c := range cs {
		assert.Equal(t, p.Held(c.ID), c.Holdout, "case %s held out by the policy's default", c.ID)
		if c.Holdout {
			held++
		}
	}
	assert.True(t, held > 0 && held < 8, "some of eight held out: %d", held)
	tuning := cs[slicesIndex(cs, false)]
	code, out, err := serve(t, f.m, http.MethodPut, "/experiments/"+e.ID+"/cases/"+tuning.ID, `{"holdout":true}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, out["holdout"])
	_, _, err = serve(t, f.m, http.MethodPut, "/experiments/"+e.ID+"/cases/"+tuning.ID, `{}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, _, err = serve(t, f.m, http.MethodPut, "/experiments/"+e.ID+"/cases/"+sources[0], `{"holdout":true}`)
	assert.True(t, domain.HasCode(err, quality.CodeCaseNotFound), "a benchmark's case: %v", err)
	_, list, err := serve(t, f.m, http.MethodGet, "/experiments/"+e.ID+"/cases", "")
	require.NoError(t, err)
	n := 0
	for _, it := range list["items"].([]any) {
		if it.(map[string]any)["holdout"] == true {
			n++
		}
	}
	assert.Equal(t, held+1, n, "the flipped one among them")
}

// A benchmark's bands default to good at 0.85 and acceptable at 0.70, are
// set on put and checked.
func TestABenchmarksBands(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	b, err := f.m.PutBenchmark(ctx, "shop", "ops", "nightly", quality.BenchmarkBody{Note: "refunds"})
	require.NoError(t, err)
	assert.Equal(t, quality.Bands{Good: 0.85, Acceptable: 0.70}, b.Bands)
	assert.Equal(t, quality.BandGood, b.Bands.Of(0.85))
	assert.Equal(t, quality.BandAcceptable, b.Bands.Of(0.70))
	assert.Equal(t, quality.BandPoor, b.Bands.Of(0.6999))
	_, out, err := serve(t, f.m, http.MethodPut, "/benchmarks/nightly", `{"bands":{"good":0.9,"acceptable":0.5}}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"good": 0.9, "acceptable": 0.5}, out["bands"])
	got, err := f.m.GetBenchmark(ctx, "shop", "nightly")
	require.NoError(t, err)
	assert.Equal(t, quality.Bands{Good: 0.9, Acceptable: 0.5}, got.Bands)
	_, err = f.m.PutBenchmark(ctx, "shop", "ops", "nightly", quality.BenchmarkBody{Bands: &quality.Bands{Good: 0.5, Acceptable: 0.9}})
	assert.Equal(t, []string{"bands.acceptable"}, detailFields(err))
	_, err = f.m.PutBenchmark(ctx, "shop", "ops", "nightly", quality.BenchmarkBody{Bands: &quality.Bands{Good: 1.5}})
	assert.Equal(t, []string{"bands"}, detailFields(err))
}

// A benchmark's case is tuning or held out and may be marked a regression
// check, on create or by its route; an experiment's case is never one.
func TestABenchmarksCasesAreMarked(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	yes := true
	c, err := f.m.CreateCase(ctx, "shop", "ops", quality.Owner{Benchmark: "smoke", CaseMarks: quality.CaseMarks{Regression: &yes}}, checked("fixed", 12))
	require.NoError(t, err)
	assert.True(t, c.Regression)
	assert.False(t, c.Holdout, "a benchmark's case is tuning by default")
	code, out, err := serve(t, f.m, http.MethodPut, "/benchmarks/smoke/cases/"+c.ID, `{"holdout":true,"regression":false}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, out["holdout"])
	assert.Nil(t, out["regression"])
	_, _, err = serve(t, f.m, http.MethodPut, "/benchmarks/other/cases/"+c.ID, `{"holdout":true}`)
	assert.True(t, domain.HasCode(err, quality.CodeCaseNotFound), "another owner's: %v", err)
	shipsEval(t, f)
	e, err := f.m.NewExperiment(ctx, "shop", "ops", quality.ExperimentBody{Question: "q", Cases: []string{c.ID}})
	require.NoError(t, err)
	own := casesOf(t, f, e.ID)
	_, _, err = serve(t, f.m, http.MethodPut, "/experiments/"+e.ID+"/cases/"+own[0], `{"regression":true}`)
	assert.Equal(t, []string{"regression"}, detailFields(err))
	_, err = f.m.CreateCase(ctx, "shop", "ops", quality.Owner{Experiment: e.ID, CaseMarks: quality.CaseMarks{Regression: &yes}}, checked("x", 12))
	assert.Equal(t, []string{"regression"}, detailFields(err))
	kept, err := f.m.KeepCase(ctx, "shop", "ops", own[0], quality.Owner{Benchmark: "smoke"})
	require.NoError(t, err)
	assert.False(t, kept.Holdout, "a copy takes its new owner's marks")
	assert.False(t, kept.Regression)
}

// The heat map: the app's benchmarks × its last revisions, the newest
// first and the serving one marked, each cell's state (not_run, running,
// done) and, once done, its score ({mean, n}) and band; the newest
// revision's profile; the revisions' count is checked.
func TestTheBenchmarksHeatmap(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	shipsEval(t, f)
	_, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	_, err = f.m.PutBenchmark(ctx, "shop", "ops", "idle", quality.BenchmarkBody{})
	require.NoError(t, err)
	run := runOf(t, f, func() (quality.Run, error) {
		return f.m.RunBenchmark(ctx, "shop", "ops", "smoke", quality.BenchmarkRunBody{})
	})
	code, out, err := serve(t, f.m, http.MethodGet, "/view/benchmarks?revisions=3", "")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)
	hm, err := f.m.BenchmarkHeatmap(ctx, "shop", 3)
	require.NoError(t, err)
	assert.Equal(t, []quality.HeatRevision{{Revision: 8}, {Revision: 7, Serving: true}, {Revision: 6}}, hm.Revisions, "the newest first, the serving one marked")
	assert.Equal(t, 7, hm.Serving)
	assert.Equal(t, quality.HeatProfile{Revision: 8, NotRun: 2}, hm.Newest, "r8: no benchmark run on it yet")
	require.Len(t, hm.Rows, 2, "by name")
	assert.Equal(t, "idle", hm.Rows[0].Benchmark)
	for _, c := range hm.Rows[0].Cells {
		assert.Equal(t, quality.HeatCell{Revision: c.Revision, State: quality.CellNotRun}, c)
	}
	smokeRow := hm.Rows[1]
	assert.Equal(t, quality.DefaultBands(), smokeRow.Bands)
	assert.Equal(t, quality.CellNotRun, smokeRow.Cells[0].State)
	assert.Equal(t, quality.HeatCell{Revision: 7, State: quality.CellDone, Run: run.ID, Score: &quality.MeanN{Mean: 1, N: 1}, Band: quality.BandGood}, smokeRow.Cells[1])
	assert.Len(t, out["rows"], 2)
	_, _, err = serve(t, f.m, http.MethodGet, "/view/benchmarks?revisions=0", "")
	assert.Equal(t, []string{"revisions"}, detailFields(err))
	_, err = f.m.BenchmarkHeatmap(ctx, "shop", quality.MaxHeatRevisions+1)
	assert.Equal(t, []string{"revisions"}, detailFields(err))
}

func slicesIndex(cs []quality.Case, holdout bool) int {
	for i, c := range cs {
		if c.Holdout == holdout {
			return i
		}
	}
	return -1
}

// A promote whose record fails after the host staged the draft (the
// catalog's write and the module's are two) is retried whole: the promote
// was recorded as begun on the candidate before the host was asked, so the
// retry, even after a run that moved the candidate's rank, tells the host
// an earlier attempt may have staged the draft (Host.Promote's again: a
// draft pending is this promote's own), and records the conclusion.
func TestAPromoteWhoseRecordFailedIsRetried(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	e := experiment(t, f, false, a.ID)
	runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{})
	})
	h.onPromote = func() { f.store.FailNext(evalmem.OpUpdateExperiment, 1) }
	body := quality.ConcludeBody{Promote: "c1", From: quality.PromoteFromTested, Note: "the brief one"}
	_, err = f.m.Conclude(ctx, "shop", "ops", e.ID, body)
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "the record failed after the stage: %v", err)
	got, err := f.m.GetExperiment(ctx, "shop", e.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.ExperimentTesting, got.Status, "not concluded")
	c1, _ := got.Candidate("c1")
	assert.Equal(t, quality.CandidateRun, c1.Status, "not promoted")
	require.NotNil(t, c1.Promoting, "the promote is recorded as begun")
	assert.Equal(t, quality.PromoteFromTested, c1.Promoting.From)
	h.mu.Lock()
	require.Len(t, h.promotions, 1)
	assert.False(t, h.promotions[0].again, "the first attempt")
	h.mu.Unlock()

	// a run lands between the attempts
	runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{})
	})
	h.onPromote = nil
	out, err := f.m.Conclude(ctx, "shop", "ops", e.ID, body)
	require.NoError(t, err, "the retry")
	assert.Equal(t, quality.ExperimentConcluded, out.Experiment.Status)
	c1, _ = out.Experiment.Candidate("c1")
	assert.Equal(t, quality.CandidatePromoted, c1.Status)
	require.NotNil(t, c1.Promoted)
	assert.Equal(t, quality.PromoteFromTested, c1.Promoted.From)
	assert.Nil(t, c1.Promoting, "begun no more")
	h.mu.Lock()
	require.Len(t, h.promotions, 2)
	assert.True(t, h.promotions[1].again, "the retry tells the host a draft may be its own")
	h.mu.Unlock()

	// a promote asked anew (another from) is no retry of the begun one
	e2 := experiment(t, f, false, a.ID)
	runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e2.ID, quality.ExperimentRunBody{})
	})
	h.onPromote = func() { f.store.FailNext(evalmem.OpUpdateExperiment, 1) }
	_, err = f.m.Conclude(ctx, "shop", "ops", e2.ID, body)
	require.Error(t, err)
	h.onPromote = nil
	_, err = f.m.Conclude(ctx, "shop", "ops", e2.ID, quality.ConcludeBody{Promote: "c1"})
	require.NoError(t, err)
	h.mu.Lock()
	assert.False(t, h.promotions[len(h.promotions)-1].again, "from latest after a begun from tested: a new promote")
	h.mu.Unlock()
}
