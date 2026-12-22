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
	"github.com/loaapp/arbor/module/quality/match"
)

// The probe (§3 "Probe"): one call forks the live session at a position
// under a change, runs it to its until (reply by default), grades it by
// the app's evals and answers its replay; the replay is kept; the probe's
// case is inline; a probe not in by the deadline answers 202.
func TestTheProbe(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	shipsEval(t, f)
	code, out, err := serve(t, f.m, http.MethodPost, "/probes", `{"session":"s1","at":12,"overlay":{"prompt.style":{"text":"brief"}}}`)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code, "%v", out)
	probe := out["probe"].(map[string]any)
	assert.Equal(t, "done", probe["status"])
	assert.Equal(t, map[string]any{"kind": "probe", "id": probe["id"]}, probe["owner"], "a probe's run is the probe's")
	assert.Len(t, probe["arms"], 1, "its change alone")
	assert.Nil(t, out["base"])
	replay := out["replay"].(map[string]any)
	assert.Equal(t, quality.UntilMet, replay["until"])
	assert.Equal(t, quality.ProbeArm, replay["arm"])
	assert.NotEmpty(t, replay["session"], "kept")
	grade := replay["grades"].([]any)[0].(map[string]any)
	assert.Equal(t, 0.0, grade["value"], "brief does not ship")
	assert.Equal(t, map[string]any{"kind": "probe", "probe": probe["id"]}, grade["source"])
	h.mu.Lock()
	for _, tr := range h.replays {
		assert.Equal(t, "s1", tr.spec.Session)
		assert.Equal(t, int64(12), tr.spec.At)
		assert.Nil(t, tr.spec.Labels, "a fork carries no marks")
	}
	h.mu.Unlock()
	cs, err := f.m.ListCases(ctx, "shop", quality.CaseFilter{})
	require.NoError(t, err)
	assert.Empty(t, cs, "a probe's case is inline")
	_, list, err := serve(t, f.m, http.MethodGet, "/probes", "")
	require.NoError(t, err)
	assert.Len(t, list["items"], 1)
	_, got, err := serve(t, f.m, http.MethodGet, "/probes/"+probe["id"].(string), "")
	require.NoError(t, err)
	assert.NotNil(t, got["replay"])
	_, asRun, err := serve(t, f.m, http.MethodGet, "/runs/"+probe["id"].(string), "")
	require.NoError(t, err)
	assert.Equal(t, probe["id"], asRun["id"], "visible as a run")
	_, runs, err := serve(t, f.m, http.MethodGet, "/runs?owner=probe", "")
	require.NoError(t, err)
	assert.Len(t, runs["items"], 1)
	_, _, err = serve(t, f.m, http.MethodGet, "/runs?owner=suite", "")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	// the base beside it: the run's baseline, its replay compared
	code, out, err = serve(t, f.m, http.MethodPost, "/probes", `{"session":"s1","at":12,"overlay":{"prompt.style":{"text":"brief"}},"base":true}`)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code, "%v", out)
	arms := out["probe"].(map[string]any)["arms"].([]any)
	require.Len(t, arms, 2)
	assert.Equal(t, quality.BaseArm, arms[0].(map[string]any)["name"])
	assert.Equal(t, quality.ProbeArm, arms[1].(map[string]any)["name"])
	base := out["base"].(map[string]any)
	assert.Equal(t, 1.0, base["grades"].([]any)[0].(map[string]any)["value"], "the base ships")
	assert.NotEmpty(t, out["replay"].(map[string]any)["compare"], "the change compared with the base")

	// past the deadline: 202 and the probe
	h.setHold(true)
	fired := make(chan time.Time, 1)
	fired <- T0
	f.after = func(d time.Duration) <-chan time.Time {
		if d > time.Minute {
			return nil // the cell's deadline: only the probe's wait fires
		}
		return fired
	}
	code, out, err = serve(t, f.m, http.MethodPost, "/probes", `{"session":"s1","at":12,"wait":"5s"}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusAccepted, code)
	assert.Equal(t, "running", out["probe"].(map[string]any)["status"])
	assert.Nil(t, out["replay"])
	h.release()
	slow := out["probe"].(map[string]any)["id"].(string)
	settle(t, f.m, slow)
	code, _, err = serve(t, f.m, http.MethodDelete, "/probes/"+slow, "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, code)
	_, _, err = serve(t, f.m, http.MethodGet, "/probes/"+slow, "")
	assert.True(t, domain.HasCode(err, "not_found"), "dropped: %v", err)

	_, _, err = serve(t, f.m, http.MethodPost, "/probes", `{"at":12}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "the session is required: %v", err)
	_, _, err = serve(t, f.m, http.MethodPost, "/probes", `{"session":"s1","at":12,"wait":"1h"}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, _, err = serve(t, f.m, http.MethodPost, "/probes", `{"session":"s1","at":12,"checks":[]}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "checks are an eval's: %v", err)
}

// Keep makes the probe's point a case: the live session captured as a
// prefix at the point, the probe's intercepts and until, the original's
// first moment past the point that an eval matched as its slice and what
// the evals said of it there (graded now, the probe the grades' source),
// the probe its source; its owner the experiment or the benchmark named.
// Formalize makes an experiment of it: the probe's revision its base, its
// change c1, its point its first case (tuning, whatever the holdout
// policy), the evals that fired on the probe's replay its deciding evals
// by default.
func TestAProbeIsKeptAndFormalized(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	shipsEval(t, f)
	// the original: s1, front's turn after the user's message
	snap, err := h.Fork(ctx, quality.SessionSpec{App: "shop", Session: "s1", At: 12})
	require.NoError(t, err)
	rd, err := h.Snapshot(ctx, snap.Session)
	require.NoError(t, err)
	rd.Snapshot.Session.ID, rd.Snapshot.Session.Revision = "s1", 5
	h.mu.Lock()
	h.ledgers["s1"] = rd
	h.mu.Unlock()

	p, err := f.m.Probe(ctx, "shop", "ops", quality.ProbeSpec{Session: "s1", At: snap.Point, Overlay: brief})
	require.NoError(t, err)
	settle(t, f.m, p.ID)
	assert.Equal(t, 5, p.Arms[0].Revision, "no revision: the session's own")

	code, kept, err := serve(t, f.m, http.MethodPost, "/probes/"+p.ID+"/keep", `{"name":"the brief one","benchmark":"smoke"}`)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, code, "%v", kept)
	c, err := f.m.GetCase(ctx, "shop", kept["id"].(string))
	require.NoError(t, err)
	assert.Equal(t, "the brief one", c.Name)
	assert.Equal(t, &quality.Source{Probe: p.ID}, c.Source)
	assert.NotEmpty(t, c.Origin.Prefix, "the live session captured at the point")
	assert.Equal(t, quality.UntilReply, c.Until.Kind, "the probe's until")
	require.NotNil(t, c.Slice, "the original's moment past the point")
	assert.Greater(t, c.Slice.From, snap.Point)
	require.Len(t, c.Grades, 1)
	assert.Equal(t, 1.0, *c.Grades[0].Value, "the original shipped it")
	assert.Equal(t, quality.GradeSource{Kind: quality.SourceProbe, Probe: p.ID}, c.Grades[0].Source)
	assert.True(t, c.Fired("ships"))

	putEval(t, f, "never", `{"matcher":{"when":{"actor_ran":{"definition":"nobody"}}},"checks":[{"slot":"sent","kind":"reply","match":"x"}]}`)
	f2, err := f.m.FormalizeProbe(ctx, "shop", "ops", p.ID, quality.FormalizeBody{Question: "does brief ship it?", Holdout: quality.HoldoutPolicy{Share: 0.99}})
	require.NoError(t, err)
	e := f2.Experiment
	assert.Equal(t, []string{"ships"}, e.Evals, "the evals that fired on the probe's replay")
	assert.False(t, f2.Case.Holdout, "the first case is tuning")
	assert.Equal(t, 5, e.Base, "the probe's revision")
	require.Len(t, e.Candidates, 1)
	assert.Equal(t, "c1", e.Candidates[0].Name)
	assert.Equal(t, brief, e.Candidates[0].Overlay, "the probe's change")
	assert.Equal(t, e.ID, f2.Case.Experiment)
	assert.Equal(t, []string{f2.Case.ID}, casesOf(t, f, e.ID), "its point, the first case")

	other, err := f.m.Probe(ctx, "shop", "ops", quality.ProbeSpec{Session: "s1", At: snap.Point, Overlay: brief})
	require.NoError(t, err)
	settle(t, f.m, other.ID)
	c2, err := f.m.KeepProbe(ctx, "shop", "ops", other.ID, quality.KeepBody{Owner: quality.Owner{Experiment: e.ID}})
	require.NoError(t, err)
	assert.Equal(t, []string{f2.Case.ID, c2.ID}, casesOf(t, f, e.ID), "kept into the experiment")
	_, err = f.m.KeepProbe(ctx, "shop", "ops", other.ID, quality.KeepBody{})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a case has an owner: %v", err)

	plain, err := f.m.Probe(ctx, "shop", "ops", quality.ProbeSpec{Session: "s1", At: snap.Point})
	require.NoError(t, err)
	settle(t, f.m, plain.ID)
	_, err = f.m.FormalizeProbe(ctx, "shop", "ops", plain.ID, quality.FormalizeBody{Question: "q"})
	assert.Equal(t, []string{"overlay"}, detailFields(err), "a probe that changed nothing")
	_, err = f.m.FormalizeProbe(ctx, "shop", "ops", p.ID, quality.FormalizeBody{})
	assert.Equal(t, []string{"question"}, detailFields(err))
	n, err := f.m.ListCases(ctx, "shop", quality.CaseFilter{})
	require.NoError(t, err)
	_, err = f.m.FormalizeProbe(ctx, "shop", "ops", p.ID, quality.FormalizeBody{Question: "q", Evals: []string{"nope"}})
	assert.Equal(t, []string{"evals[0]"}, detailFields(err))
	after, err := f.m.ListCases(ctx, "shop", quality.CaseFilter{})
	require.NoError(t, err)
	assert.Len(t, after, len(n), "a refused formalize keeps no case")
	es, err := f.m.ListExperiments(ctx, "shop", "")
	require.NoError(t, err)
	assert.Len(t, es, 1, "nor an experiment")
	_, err = f.m.KeepProbe(ctx, "shop", "ops", "nope", quality.KeepBody{})
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	_ = json.RawMessage(nil)
	_ = match.Slice{}
}

// A probe records where its session's rows first came from (the session's
// own app and partition, or the origin of the import it is), what the
// partition's erase finds the probe by.
func TestAProbeRecordsItsSessionsOrigin(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	shipsEval(t, f)
	snap, err := h.Fork(ctx, quality.SessionSpec{App: "shop", Session: "s1", At: 12})
	require.NoError(t, err)
	rd, err := h.Snapshot(ctx, snap.Session)
	require.NoError(t, err)
	rd.Snapshot.Session.ID = "s1"
	rd.Snapshot.Session.Partition = ""
	rd.Snapshot.Session.OriginApp, rd.Snapshot.Session.OriginPartition = "care", "acme"
	h.mu.Lock()
	h.ledgers["s1"] = rd
	h.mu.Unlock()

	p, err := f.m.Probe(ctx, "shop", "ops", quality.ProbeSpec{Session: "s1", At: snap.Point, Overlay: brief})
	require.NoError(t, err)
	settle(t, f.m, p.ID)
	require.NotNil(t, p.Probe)
	assert.Equal(t, "care", p.Probe.Case.Origin.App, "an import's origin, not its own (it has no partition)")
	assert.Equal(t, "acme", p.Probe.Case.Origin.Partition)
	rs, err := f.store.ListProbeRunsOfOrigin(ctx, "care", "acme")
	require.NoError(t, err)
	require.Len(t, rs, 1)
	assert.Equal(t, p.ID, rs[0].ID)
}
