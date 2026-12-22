package arbor_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/store/memory"
)

// runARunOnItsStores is a run end to end on a node whose kernel is coord
// (the quality tables beside the kernel's, docs/2026-10-04-design-resource.md §7 "The
// store"): a case captured from a live session, an eval, an experiment of
// the base and a brief candidate, its run; the experiment, the run, its
// replays, its summary and its grades are read back from a store opened
// afresh on the same database; then a benchmark's run that keeps its
// replay, archived on the kernel's.
func runARunOnItsStores(t *testing.T, coord domain.CoordinationStore, eph domain.EphemeralStore, opts ...arbortest.Option) {
	t.Helper()
	n, app, sid, at, ops := qualityNode(t, append(opts, arbortest.WithArborOptions(arbor.WithStores(coord, eph, memory.NewArtifactStore(), nil)))...)
	shipsEval(t, n, app, ops)
	caseID := cutCase(t, n, app, ops, "where", sid, at)
	code, x := qualityCall(t, n, app, http.MethodPost, "/experiments", ops.Token, map[string]any{"question": "brief?",
		"evals": []any{"ships"}, "cases": []any{caseID}, "candidates": []any{map[string]any{"overlay": map[string]any{"prompt.style": map[string]any{"text": "Be brief."}}}}})
	require.Equal(t, http.StatusCreated, code, "%v", x)
	xid := x["id"].(string)
	code, run := qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/runs", ops.Token, nil)
	require.Equal(t, http.StatusAccepted, code, "%v", run)
	runID := run["id"].(string)
	arbortest.WaitRun(t, n, runID)

	fresh, err := arbor.QualityStore(n.Ctx, coord)
	require.NoError(t, err)
	e, err := fresh.GetExperiment(n.Ctx, app, xid)
	require.NoError(t, err)
	require.Len(t, e.Candidates, 1)
	assert.Equal(t, quality.CandidateRun, e.Candidates[0].Status, "the candidate ran")
	assert.Equal(t, []string{runID}, e.Candidates[0].Runs)
	cases, err := fresh.ListCases(n.Ctx, app, quality.CaseFilter{Experiment: xid})
	require.NoError(t, err)
	require.Len(t, cases, 1, "the case kept into the experiment, a copy")
	require.NotNil(t, cases[0].Source)
	assert.Equal(t, caseID, cases[0].Source.Case)
	stored, err := fresh.GetRun(n.Ctx, app, runID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunDone, stored.Status)
	assert.Equal(t, quality.OfExperiment(xid), stored.Owner)
	assert.Equal(t, "ops", stored.StartedBy)
	assert.Equal(t, "node-arbortest", stored.Node, "the node that ran it")
	assert.NotEmpty(t, stored.Evals, "the eval versions pinned")
	require.NotNil(t, stored.DoneAt)
	var s quality.Summary
	require.NoError(t, json.Unmarshal(stored.Summary, &s))
	assert.Equal(t, 2, s.Done)
	require.Len(t, s.Arms, 2)
	assert.Equal(t, 1.0, s.Arms[0].Evals[0].Mean, "the base passes")
	assert.Equal(t, 0.0, s.Arms[1].Evals[0].Mean, "the brief one fails")
	rows, err := fresh.ListReplays(n.Ctx, runID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, res := range rows {
		assert.Equal(t, quality.ReplayDone, res.State)
		assert.Empty(t, res.Session, "purged")
		assert.Equal(t, quality.UntilMet, res.Until)
		assert.NotEmpty(t, res.Grades)
		assert.Positive(t, res.Meter.Get(domain.CounterSteps))
		if res.Arm != quality.BaseArm {
			assert.NotEmpty(t, res.Compare, "compared with the base")
		}
	}
	grades, err := fresh.ListGrades(n.Ctx, app, "ships", quality.GradeFilter{Run: runID})
	require.NoError(t, err)
	assert.Len(t, grades, 2, "the run's grades")
	assert.Empty(t, arbortest.ReplaysOf(t, n, runID), "the replays are purged")

	code, kept := qualityCall(t, n, app, http.MethodPost, "/benchmarks/smoke/runs", ops.Token, map[string]any{"policy": map[string]any{"keep": true}})
	require.Equal(t, http.StatusAccepted, code, "%v", kept)
	keptID := kept["id"].(string)
	arbortest.WaitRun(t, n, keptID)
	keptRows, err := fresh.ListReplays(n.Ctx, keptID)
	require.NoError(t, err)
	require.Len(t, keptRows, 1)
	replays := arbortest.ReplaysOf(t, n, keptID)
	require.Len(t, replays, 1)
	assert.Equal(t, domain.SessionArchived, replays[0].Status)
	assert.Equal(t, keptRows[0].Session, replays[0].ID)
	code, _ = qualityCall(t, n, app, http.MethodDelete, "/benchmarks/smoke/runs/"+keptID, ops.Token, nil)
	require.Equal(t, http.StatusNoContent, code)
	assert.Empty(t, arbortest.ReplaysOf(t, n, keptID), "dropped")
}

// H16: a run end to end on SQLite, the local profile's kernel.
func TestARunOnSQLite(t *testing.T) {
	runARunOnItsStores(t, arbortest.OpenSQLite(t, ""), memory.NewEphemeralStore())
}
