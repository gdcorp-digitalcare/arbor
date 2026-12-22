package arbor_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// qualityNode is a node of the variants app (a root, front, with a tool,
// lookup, and a prompt, style) on a model that looks the order up and
// says it ships, or under the prompt "Be brief." answers "ok"; and a live
// session of it with one message, its position (where the message
// arrived, before front took it) and an operator; opts are the node's
// further options (its stores).
func qualityNode(t *testing.T, opts ...arbortest.Option) (n *arbortest.Node, app, sid string, at int64, ops arbortest.Caller) {
	t.Helper()
	n = arbortest.New(t, append([]arbortest.Option{arbortest.WithResponder(qualityModel)}, opts...)...)
	app = n.Publish(fstest.MapFS{"app.ts": {Data: []byte(variantsApp)}, "prompts/style.md": {Data: []byte("Be warm.")}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	ops = n.Identity("ops", domain.AudienceEmployee)
	svc := arbortest.Caller{Identity: arbortest.Service}
	sid = n.Open(app, nil).Session.ID
	front := n.Say(sid, "front", "where is my order?", svc)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	n.WaitQuiet(sid)
	for _, e := range r.Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) {
			at = e.Pos
		}
	}
	require.NotZero(t, at)
	return n, app, sid, at, ops
}

// qualityModel looks the order up and says it ships, or under the prompt
// "Be brief." answers "ok".
func qualityModel(req model.Request) scripted.Reply {
	switch {
	case strings.Contains(req.Instructions, "Be brief."):
		return scripted.Text("ok")
	case scripted.CalledSinceUser(req, "lookup"):
		return scripted.Text("Your order A1 ships Monday.")
	}
	return scripted.Calls(scripted.Call{Name: "lookup", Args: map[string]any{"order": "A1"}})
}

// qualityCall calls a route of the module as the caller.
func qualityCall(t *testing.T, n *arbortest.Node, app, method, path, token string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(t, err)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+"/v1/apps/"+app+"/m/quality"+path, rd)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

// shipsEval is the app's eval of front's turns: it looked the order up
// and its reply says it ships.
func shipsEval(t *testing.T, n *arbortest.Node, app string, ops arbortest.Caller) {
	t.Helper()
	code, e := qualityCall(t, n, app, http.MethodPut, "/evals/ships", ops.Token, map[string]any{
		"matcher": map[string]any{"when": map[string]any{"message_arrived": map[string]any{"kind": "user_msg", "root": "front"}}},
		"checks": []any{
			map[string]any{"slot": "recorded", "call": "lookup", "args": map[string]any{"order": "A1"}},
			map[string]any{"slot": "sent", "kind": "reply", "match": "ships"},
		}})
	require.Equal(t, http.StatusOK, code, "%v", e)
}

// cutCase captures a case of the benchmark smoke (written when it is not
// there) from a live session at a position, until its reply.
func cutCase(t *testing.T, n *arbortest.Node, app string, ops arbortest.Caller, name, sid string, at int64) string {
	t.Helper()
	code, b := qualityCall(t, n, app, http.MethodPut, "/benchmarks/smoke", ops.Token, map[string]any{"every_revision": true})
	require.Equal(t, http.StatusOK, code, "%v", b)
	code, c := qualityCall(t, n, app, http.MethodPost, "/cases", ops.Token, map[string]any{"benchmark": "smoke",
		"name": name, "origin": map[string]any{"session": sid, "at": at}, "until": map[string]any{"kind": "reply"}})
	require.Equal(t, http.StatusCreated, code, "%v", c)
	return c["id"].(string)
}

// summaryOf is a run's summary as a route answered it.
func summaryOf(t *testing.T, run map[string]any) quality.Summary {
	t.Helper()
	var s quality.Summary
	b, _ := json.Marshal(run["summary"])
	require.NoError(t, json.Unmarshal(b, &s), "%v", run)
	return s
}

// An experiment's run end to end (docs/2026-11-08-design-eval-v2.md §3): a case
// captured from a live session at a position, an eval of front's turns
// with checks of two slots, an experiment on the latest revision with a
// candidate changing the prompt (the case kept into it, a copy): the run
// is done, each replay graded (the base passes, the candidate fails), the
// candidate's compared with the base's, the replays purged and the
// summary's means right; a benchmark's run (the CI entry) exits zero
// whatever the grades say; a run that keeps its replays
// leaves them, archived; a probe answers its graded replay.
func TestARunEndToEnd(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t)
	shipsEval(t, n, app, ops)
	caseID := cutCase(t, n, app, ops, "where is my order", sid, at)
	code, x := qualityCall(t, n, app, http.MethodPost, "/experiments", ops.Token, map[string]any{"question": "does a brief prompt ship it?",
		"evals": []any{"ships"}, "cases": []any{caseID}, "candidates": []any{map[string]any{"overlay": map[string]any{"prompt.style": map[string]any{"text": "Be brief."}}}}})
	require.Equal(t, http.StatusCreated, code, "%v", x)
	xid := x["id"].(string)
	assert.EqualValues(t, arbortest.LatestOf(t, n, app), x["base"], "the base: the latest revision, resolved")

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
		assert.Empty(t, res.Session, "purged")
		assert.Equal(t, quality.UntilMet, res.Until, "%+v", res)
		assert.Positive(t, res.Meter.Get(domain.CounterSteps), "the steps past the point")
		require.Len(t, res.Grades, 1, "the eval fired once past the point: %+v", res)
		g := res.Grades[0]
		require.NotNil(t, g.Value)
		assert.Equal(t, runID, g.Run)
		assert.Equal(t, quality.GradeSource{Kind: quality.SourceRun, Run: runID, RunKind: quality.RunExperiment}, g.Source)
		if res.Arm == quality.BaseArm {
			assert.Equal(t, 1.0, *g.Value, "%+v", g.Checks)
			continue
		}
		assert.Equal(t, 0.0, *g.Value, "%+v", g.Checks)
		var cmp quality.Comparison
		require.NoError(t, json.Unmarshal(res.Compare, &cmp), "compared with the baseline")
		assert.Equal(t, quality.BaseArm, cmp.Baseline)
		assert.Positive(t, cmp.Differ)
		assert.Positive(t, cmp.Slots["calls"], "the calls differ: %+v", cmp)
	}
	assert.Empty(t, arbortest.ReplaysOf(t, n, runID), "the replays are purged")
	s := summaryOf(t, done)
	assert.Equal(t, 2, s.Cells)
	assert.Equal(t, 2, s.Done)
	require.Len(t, s.Arms, 2)
	assert.True(t, s.Arms[0].Baseline)
	assert.Equal(t, 1.0, s.Arms[0].Evals[0].Mean)
	assert.Equal(t, 0.0, s.Arms[1].Evals[0].Mean)
	assert.Equal(t, []string{quality.BaseArm, "c1"}, s.Ranked)
	assert.True(t, s.OK())

	// the CI entry: a benchmark's run against a revision exits zero on its
	// grades, whatever they are
	ci := func() (string, error) {
		root := cli.NewRoot()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(io.Discard)
		root.SetArgs([]string{"--server", n.URL(), "--token", ops.Token, "quality", "benchmark", "run", "smoke", "--app", app, "--poll", "20ms"})
		err := root.ExecuteContext(n.Ctx)
		return out.String(), err
	}
	out, err := ci()
	assert.NoError(t, err, "the replays ran:\n%s", out)
	assert.Contains(t, out, "ships 1.000 (1)")

	// a run that keeps its replays leaves them, archived
	code, kept := qualityCall(t, n, app, http.MethodPost, "/benchmarks/smoke/runs", ops.Token, map[string]any{"policy": map[string]any{"keep": true}})
	require.Equal(t, http.StatusAccepted, code, "%v", kept)
	keptID := kept["id"].(string)
	arbortest.WaitRun(t, n, keptID)
	left := arbortest.ReplaysOf(t, n, keptID)
	require.Len(t, left, 1)
	assert.Equal(t, domain.SessionReplay, left[0].Kind)
	assert.Equal(t, domain.SessionArchived, left[0].Status)
	code, _ = qualityCall(t, n, app, http.MethodDelete, "/benchmarks/smoke/runs/"+keptID, ops.Token, nil)
	require.Equal(t, http.StatusNoContent, code)
	assert.Empty(t, arbortest.ReplaysOf(t, n, keptID), "dropped")

	// the probe: the live session forked at the position under the brief
	// prompt, until its reply, graded
	code, probe := qualityCall(t, n, app, http.MethodPost, "/probes", ops.Token, map[string]any{"session": sid, "at": at,
		"overlay": map[string]any{"prompt.style": map[string]any{"text": "Be brief."}}})
	require.Equal(t, http.StatusOK, code, "%v", probe)
	result := probe["replay"].(map[string]any)
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	assert.Equal(t, 0.0, result["grades"].([]any)[0].(map[string]any)["value"])
	replay, _ := result["session"].(string)
	require.NotEmpty(t, replay, "kept")
	got, err := n.App.Stores.Coord.GetSession(n.Ctx, replay)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionReplay, got.Kind)
	require.NotNil(t, got.ForkedFrom)
	assert.Equal(t, sid, got.ForkedFrom.Session)
}

// A run cancelled after one cell was graded (docs/2026-10-04-design-resource.md §7):
// the run is cancelled, and its summary carries the cell it graded; the
// cell left running is marked cancelled. Two cases, one at a time: the
// second's replay holds at its model call until the cancel.
func TestACancelledRunKeepsItsGradedCellOnANode(t *testing.T) {
	gate, reached := make(chan struct{}), make(chan struct{}, 1)
	var hold atomic.Bool
	n, app, sid, at, ops := qualityNode(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if hold.Load() && strings.Contains(scripted.LastUserText(req), "parcel") {
			select {
			case reached <- struct{}{}:
			default:
			}
			<-gate
		}
		return qualityModel(req)
	}))
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})
	svc := arbortest.Caller{Identity: arbortest.Service}
	sid2 := n.Open(app, nil).Session.ID
	front := n.Say(sid2, "front", "where is my parcel?", svc)
	r := n.WaitLedger(sid2, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	n.WaitQuiet(sid2)
	var at2 int64
	for _, e := range r.Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) {
			at2 = e.Pos
		}
	}
	require.NotZero(t, at2)
	shipsEval(t, n, app, ops)
	first, second := cutCase(t, n, app, ops, "order", sid, at), cutCase(t, n, app, ops, "parcel", sid2, at2)

	hold.Store(true)
	code, run := qualityCall(t, n, app, http.MethodPost, "/benchmarks/smoke/runs", ops.Token, map[string]any{"policy": map[string]any{"parallel": 1}})
	require.Equal(t, http.StatusAccepted, code, "%v", run)
	runID := run["id"].(string)
	arm := run["arms"].([]any)[0].(map[string]any)["name"].(string)
	select {
	case <-reached: // the first case graded, the second's replay at its model call
	case <-time.After(20 * time.Second):
		t.Fatal("the second case's replay never reached the model")
	}
	code, cancelled := qualityCall(t, n, app, http.MethodPost, "/benchmarks/smoke/runs/"+runID+"/cancel", ops.Token, nil)
	require.Equal(t, http.StatusOK, code, "%v", cancelled)
	close(gate)
	arbortest.WaitRun(t, n, runID)

	code, got := qualityCall(t, n, app, http.MethodGet, "/benchmarks/smoke/runs/"+runID, ops.Token, nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "cancelled", got["status"])
	assert.Equal(t, quality.EndCancelled, got["error"])
	s := summaryOf(t, got)
	assert.Equal(t, 2, s.Cells)
	assert.Equal(t, 1, s.Done, "the cell graded before the cancel")
	require.Len(t, s.Arms, 1)
	assert.Equal(t, 1, s.Arms[0].Evals[0].Count)
	assert.Equal(t, 0, s.Arms[0].Failed)
	assert.Positive(t, s.Arms[0].Steps)
	require.Len(t, s.Replays, 1)
	assert.Equal(t, first, s.Replays[0].Case)
	res, err := n.App.Quality.Replay(n.Ctx, app, runID, second, arm)
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.Equal(t, quality.EndCancelled, res.EndReason)
	assert.Empty(t, arbortest.ReplaysOf(t, n, runID), "the replays are let go")
}

// A run names the revision of each arm when it is made, so its arms are
// compared like with like: a benchmark's run against the latest
// revision, whose app publishes a revision while the run's first cell asks
// the model, runs every cell on the revision latest named when the run was
// made.
func TestARunResolvesItsArmsRevisionsOnceWhenItIsMade(t *testing.T) {
	var armed, published atomic.Bool
	var node *arbortest.Node
	var app string
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n, app, sid, at, ops := qualityNode(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if armed.Load() && published.CompareAndSwap(false, true) {
			node.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}, Vars: map[string]string{"moved": "yes"}})
		}
		return qualityModel(req)
	}))
	node = n
	for _, name := range []string{"first", "second"} {
		cutCase(t, n, app, ops, name, sid, at)
	}
	started := arbortest.LatestOf(t, n, app)

	armed.Store(true)
	code, run := qualityCall(t, n, app, http.MethodPost, "/benchmarks/smoke/runs", ops.Token, map[string]any{"policy": map[string]any{"parallel": 1, "keep": true}})
	require.Equal(t, http.StatusAccepted, code, "%v", run)
	runID := run["id"].(string)
	arbortest.WaitRun(t, n, runID)
	require.True(t, published.Load(), "a revision was published while the run's first cell ran")
	require.Greater(t, arbortest.LatestOf(t, n, app), started, "latest moved mid-run")

	replays := arbortest.ReplaysOf(t, n, runID)
	require.Len(t, replays, 2, "two cases, kept")
	for _, tr := range replays {
		assert.Equal(t, started, tr.Revision, "every cell on the revision latest named when the run was made (%s)", tr.Labels["quality.case"])
	}
}
