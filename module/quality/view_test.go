package quality_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/match"
)

// The experiment's candidates and cases views (docs/2026-11-08-design-console-views.md
// §4.1): the candidates paged, each its keys, runs and best delta; the
// cases paged, each when, where, what found it and its marks, with the
// gather's new matches (none until wave 3) and its last run.
func TestTheExperimentsCandidatesAndCasesViews(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	e := experiment(t, f, false, a.ID)
	_, _, err = f.m.AddCandidate(ctx, "shop", "ops", e.ID, quality.CandidateBody{Overlay: brief, Note: "again"})
	require.NoError(t, err)
	run := runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{})
	})

	code, out, err := serve(t, f.m, http.MethodGet, "/view/experiments/"+e.ID+"/candidates?limit=1", "")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)
	items := out["items"].([]any)
	require.Len(t, items, 1)
	c1 := items[0].(map[string]any)
	assert.Equal(t, "c1", c1["name"])
	assert.Equal(t, []any{"prompt.style"}, c1["keys"], "the keys it changes")
	assert.Equal(t, []any{run.ID}, c1["runs"])
	assert.Equal(t, -1.0, c1["best_delta"])
	assert.Equal(t, "c1", out["next"])
	_, out, err = serve(t, f.m, http.MethodGet, "/view/experiments/"+e.ID+"/candidates?after=c1", "")
	require.NoError(t, err)
	assert.Equal(t, "c2", out["items"].([]any)[0].(map[string]any)["name"])

	_, err = f.m.SetGather(ctx, "shop", e.ID, quality.Gather{Eval: "ships"})
	require.NoError(t, err)
	_, out, err = serve(t, f.m, http.MethodGet, "/view/experiments/"+e.ID+"/cases", "")
	require.NoError(t, err)
	cases := out["items"].([]any)
	require.Len(t, cases, 1)
	row := cases[0].(map[string]any)
	assert.Equal(t, "s1", row["session"])
	assert.Equal(t, 12.0, row["at"])
	assert.Equal(t, map[string]any{"case": a.ID}, row["source"], "found by: copied from the benchmark's case")
	assert.Equal(t, []any{}, out["matches"], "wave 3 finds them")
	assert.Nil(t, out["gather_last_run"], "the gather never ran")
}

// Every cases page numbers its rows within their owner (oldest first, as
// a replay's case_number counts them) and carries each case's original
// grades: the eval, its version, the value, and whether it passed (the
// value at or above the eval's threshold; absent with no value). A case
// with none carries an empty list.
func TestEveryCasesPageNumbersItsRowsAndCarriesTheirGrades(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	says, err := f.m.PutEval(ctx, "shop", "ops", "says", quality.EvalBody{Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"front"}}}`)})
	require.NoError(t, err)
	tone, err := f.m.PutEval(ctx, "shop", "ops", "tone", quality.EvalBody{Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"front"}}}`)})
	require.NoError(t, err)
	hi := 0.9
	s := match.Slice{From: 13, To: 18, Fork: 12}
	require.NoError(t, f.store.PutGrade(ctx, quality.Grade{App: "shop", Eval: "says", Version: says.Version, Session: "s1", Slice: s, Value: &hi, MatchedAt: T0}))
	require.NoError(t, f.store.PutGrade(ctx, quality.Grade{App: "shop", Eval: "tone", Version: tone.Version, Session: "s1", Slice: s, Error: "the judge did not answer", MatchedAt: T0}))
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 4))
	require.NoError(t, err)
	b, err := f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "b", Origin: quality.Origin{Session: "s1"}, Slice: &s})
	require.NoError(t, err)
	require.Len(t, b.Grades, 2)

	code, out, err := serve(t, f.m, http.MethodGet, "/view/benchmarks/smoke", "")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)
	rows := out["cases"].([]any)
	require.Len(t, rows, 2)
	first, second := rows[0].(map[string]any), rows[1].(map[string]any)
	assert.Equal(t, a.ID, first["id"])
	assert.Equal(t, 1.0, first["number"])
	assert.Equal(t, []any{}, first["grades"], "an ungraded case: an empty list")
	assert.Equal(t, b.ID, second["id"])
	assert.Equal(t, 2.0, second["number"])
	assert.ElementsMatch(t, []any{
		map[string]any{"eval": "says", "version": float64(says.Version), "value": 0.9, "passed": true},
		map[string]any{"eval": "tone", "version": float64(tone.Version), "value": nil},
	}, second["grades"], "no value: no verdict")

	e := experiment(t, f, false, b.ID)
	_, out, err = serve(t, f.m, http.MethodGet, "/view/experiments/"+e.ID+"/cases", "")
	require.NoError(t, err)
	items := out["items"].([]any)
	require.Len(t, items, 1)
	row := items[0].(map[string]any)
	assert.Equal(t, 1.0, row["number"], "numbered within its own owner, the experiment")
	assert.Len(t, row["grades"], 2, "the copy keeps the original's grades")

	// the number the session's replay names is the row's
	run := runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{})
	})
	cell, err := f.m.CellView(ctx, "shop", run.ID, row["id"].(string), quality.BaseArm)
	require.NoError(t, err)
	assert.Equal(t, 1, cell.Case.Number)
	require.Len(t, cell.Case.Grades, 2)
}

// A run's view: the head (owner, arms, who, progress, eval versions,
// cost), a cell per case × arm with its grades and what didn't fire, and
// the footer by owner (an experiment's ranking; a benchmark's score
// against its bands).
func TestARunsView(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	shipsEval(t, f)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	e := experiment(t, f, false, a.ID)
	run := runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{})
	})
	v, err := f.m.RunView(ctx, "shop", run.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.OfExperiment(e.ID), v.Head.Owner)
	assert.Equal(t, quality.RunProgress{Cells: 2, Done: 2}, v.Head.Progress)
	assert.Equal(t, run.Evals, v.Head.Evals)
	require.Len(t, v.Cells, 2, "one case × two arms")
	assert.Equal(t, quality.BaseArm, v.Cells[0].Arm, "the baseline first")
	require.Len(t, v.Cells[0].Grades, 1)
	assert.Equal(t, 1.0, *v.Cells[0].Grades[0].Value)
	assert.Equal(t, []string{}, v.Cells[0].Unfired)
	assert.Equal(t, "experiment", v.Footer.Owner)
	assert.Equal(t, []string{quality.BaseArm, "c1"}, v.Footer.Ranked)
	require.Len(t, v.Footer.Arms, 2)
	assert.Equal(t, &quality.MeanN{Mean: 1, N: 1}, v.Footer.Arms[0].Score)
	assert.Nil(t, v.Footer.Bands, "an experiment's run has no bands")
	_, out, err := serve(t, f.m, http.MethodGet, "/view/runs/"+run.ID, "")
	require.NoError(t, err)
	assert.Len(t, out["cells"], 2)

	bench := runOf(t, f, func() (quality.Run, error) {
		return f.m.RunBenchmark(ctx, "shop", "ops", "smoke", quality.BenchmarkRunBody{})
	})
	bv, err := f.m.RunView(ctx, "shop", bench.ID)
	require.NoError(t, err)
	require.NotNil(t, bv.Footer.Bands)
	assert.Equal(t, quality.BandGood, bv.Footer.Arms[0].Band)
	_, _, err = serve(t, f.m, http.MethodGet, "/view/runs/nope", "")
	assert.Error(t, err)
}

// A case whose original an eval matched and whose replay it did not: the
// cell names the eval as didn't fire.
func TestARunCellNamesWhatDidNotFire(t *testing.T) {
	g := 1.0
	c := &quality.Case{ID: "a", Grades: []quality.Grade{{Eval: "ships", Value: &g}, {Eval: "tone", Value: &g}}}
	v := quality.ProjectRunForTest(quality.Run{ID: "r", Cases: []string{"a"}, Arms: []quality.Arm{{Name: quality.BaseArm}}},
		[]quality.Replay{{Run: "r", Case: "a", Arm: quality.BaseArm, State: quality.ReplayDone, Grades: []quality.Grade{{Eval: "ships", Value: &g}}}},
		map[string]*quality.Case{"a": c})
	assert.Equal(t, []string{"tone"}, v.Cells[0].Unfired)
}

// One cell: the arm's replay and the baseline's as transcripts (kept), the
// first divergence and the step diff, the grades with each check's
// expected and seen; a replay purged leaves its transcript out.
func TestARunsCellView(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	shipsEval(t, f)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	e := experiment(t, f, false, a.ID)
	run := runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{RunBody: quality.RunBody{Policy: quality.Policy{Keep: true}}})
	})
	cs, err := f.m.ListCases(ctx, "shop", quality.CaseFilter{Experiment: e.ID})
	require.NoError(t, err)
	cell, err := f.m.CellView(ctx, "shop", run.ID, cs[0].ID, "c1")
	require.NoError(t, err)
	assert.Equal(t, quality.BaseArm, cell.Baseline)
	require.NotNil(t, cell.Transcripts.Arm, "kept")
	require.NotNil(t, cell.Transcripts.Baseline)
	assert.NotEmpty(t, cell.Transcripts.Arm.Steps)
	require.NotEmpty(t, cell.Diff)
	require.NotNil(t, cell.FirstDivergence, "brief answers otherwise")
	require.Len(t, cell.Grades, 1)
	require.NotEmpty(t, cell.Grades[0].Checks)
	ck := cell.Grades[0].Checks[0]
	assert.NotEmpty(t, ck.Name, "the verdict's name stays")
	assert.NotEmpty(t, ck.Reason, "and its reason")
	assert.NotEmpty(t, ck.Expected, "what the check asked for, apart from its name")
	assert.NotEmpty(t, ck.Seen, "what it found, apart from its reason")
	_, out, err := serve(t, f.m, http.MethodGet, "/view/runs/"+run.ID+"/"+cs[0].ID+"/c1", "")
	require.NoError(t, err)
	raw, err := json.Marshal(out["grades"])
	require.NoError(t, err)
	var wire []struct {
		Checks []map[string]any `json:"checks"`
	}
	require.NoError(t, json.Unmarshal(raw, &wire))
	require.NotEmpty(t, wire[0].Checks)
	assert.Equal(t, ck.Expected, wire[0].Checks[0]["expected"], "on the wire")
	assert.Equal(t, ck.Seen, wire[0].Checks[0]["seen"])
	assert.NotNil(t, out["transcripts"])
	_, err = f.m.CellView(ctx, "shop", run.ID, cs[0].ID, "c9")
	assert.Error(t, err, "no such arm")
}

// The probes view: newest first, paged, each who, when, the session and
// step, the change's keys, its cost, and the cases kept from it.
func TestTheProbesView(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	shipsEval(t, f)
	p, err := f.m.Probe(ctx, "shop", "ops", quality.ProbeSpec{Session: "s1", At: 12, Overlay: brief})
	require.NoError(t, err)
	settle(t, f.m, p.ID)
	c, err := f.m.KeepProbe(ctx, "shop", "ops", p.ID, quality.KeepBody{Owner: smoke})
	require.NoError(t, err)
	q, err := f.m.Probe(ctx, "shop", "ana", quality.ProbeSpec{Session: "s1", At: 12})
	require.NoError(t, err)
	settle(t, f.m, q.ID)
	v, err := f.m.ProbesView(ctx, "shop", quality.Paging{})
	require.NoError(t, err)
	require.Len(t, v.Items, 2)
	assert.Equal(t, q.ID, v.Items[0].ID, "newest first")
	assert.Equal(t, []quality.KeptCase{}, v.Items[0].Kept)
	assert.Equal(t, "ana", v.Items[0].CreatedBy)
	got := v.Items[1]
	assert.Equal(t, "s1", got.Session)
	assert.Equal(t, int64(12), got.At)
	assert.Equal(t, []string{"prompt.style"}, got.Keys)
	assert.Equal(t, []quality.KeptCase{{Case: c.ID, Benchmark: "smoke"}}, got.Kept)
	_, out, err := serve(t, f.m, http.MethodGet, "/view/probes?limit=1", "")
	require.NoError(t, err)
	assert.Len(t, out["items"], 1)
	assert.Equal(t, q.ID, out["next"])
}

// A cell whose replays were purged (the default policy) still shows its
// transcripts: each replay's row keeps the transcript of its window as
// graded (match.Transcript over the replay's ledger, the window from its
// point marked), the case the original's, and the first divergence stands
// on the row's compare. The steps, read from a session, are gone with it.
func TestARunsCellViewKeepsItsTranscriptsPastThePurge(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	shipsEval(t, f)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("a", 12))
	require.NoError(t, err)
	assert.Contains(t, a.Transcript, match.WindowBegins, "the original's slice, rendered when the case is cut")
	e := experiment(t, f, false, a.ID)
	run := runOf(t, f, func() (quality.Run, error) {
		return f.m.RunExperiment(ctx, "shop", "ops", e.ID, quality.ExperimentRunBody{})
	})
	require.Equal(t, 2, h.count(&h.purged), "the replays are purged")
	h.mu.Lock()
	delete(h.ledgers, "s1") // the original is gone too
	h.mu.Unlock()
	cs, err := f.m.ListCases(ctx, "shop", quality.CaseFilter{Experiment: e.ID})
	require.NoError(t, err)
	cell, err := f.m.CellView(ctx, "shop", run.ID, cs[0].ID, "c1")
	require.NoError(t, err)
	for name, tr := range map[string]*quality.Transcript{"arm": cell.Transcripts.Arm, "baseline": cell.Transcripts.Baseline, "original": cell.Transcripts.Original} {
		require.NotNil(t, tr, name)
		assert.True(t, tr.Gone, "%s: its session is gone", name)
		assert.Empty(t, tr.Steps, name)
		assert.Contains(t, tr.Text, match.WindowEnds, name)
	}
	assert.Contains(t, cell.Transcripts.Baseline.Text, "lookup", "the base's replay looked the order up")
	assert.NotContains(t, cell.Transcripts.Arm.Text, "lookup", "brief's answered at once")
	assert.Equal(t, cell.Replay.Transcript, cell.Transcripts.Arm.Text)
	require.NotNil(t, cell.FirstDivergence, "from the row's compare")
	assert.Empty(t, cell.Diff, "the step diff needs the sessions")
}

// The kept transcript is bounded: past MaxKeptTranscript its head is cut
// at a line, its first line (what the ledger is) and its end kept.
func TestAKeptTranscriptIsBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString("The session's ledger, one step a line.\n")
	for i := 0; b.Len() < 3*quality.MaxKeptTranscript; i++ {
		fmt.Fprintf(&b, "step %d: a line of the transcript\n", i)
	}
	b.WriteString(match.WindowEnds + " ===\n")
	got := quality.KeepTranscript(b.String())
	assert.LessOrEqual(t, len(got), quality.MaxKeptTranscript)
	assert.True(t, strings.HasPrefix(got, "The session's ledger, one step a line.\n"))
	assert.True(t, strings.HasSuffix(got, match.WindowEnds+" ===\n"))
	assert.Contains(t, got, "bytes of earlier steps are cut")
	short := "a short one\n"
	assert.Equal(t, short, quality.KeepTranscript(short))
}
