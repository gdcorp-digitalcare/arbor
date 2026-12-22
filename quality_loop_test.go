package arbor_test

import (
	"bytes"
	"encoding/json"
	"github.com/loaapp/arbor/arbortest"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
)

// The experiment's loop through the HTTP routes alone
// (docs/2026-11-08-design-eval-v2.md §5): an experiment of a case kept from a
// benchmark, a candidate proposed (c1, a brief prompt), a run, the
// summary (c1 below the base), c1 dropped, another proposed (c2, a tool's
// description), a run of the live candidates only, a case held out, its
// holdout graded once, the experiment concluded by promoting c2 into the
// draft; the report and the listing's row read the whole of it.
func TestTheExperimentLoopThroughTheRoutes(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t)
	pub := n.Identity("pub", domain.AudienceEmployee, domain.ScopeSessionsReadAll, domain.ScopeAdminRead, domain.ScopeSettingsWrite)
	shipsEval(t, n, app, ops)
	caseID := cutCase(t, n, app, ops, "where is my order", sid, at)
	call := func(want int, method, path string, body any) map[string]any {
		t.Helper()
		code, out := qualityCall(t, n, app, method, path, ops.Token, body)
		require.Equal(t, want, code, "%s %s: %v", method, path, out)
		return out
	}
	// view reads one of the module's views where the console reads it: at
	// the app level, the edge's rule
	view := func(path string) map[string]any {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, http.MethodGet, n.URL()+"/v1/admin/apps/"+app+"/view/quality"+path, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+ops.Token)
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		var out map[string]any
		require.NoError(t, json.NewDecoder(res.Body).Decode(&out))
		require.Equal(t, http.StatusOK, res.StatusCode, "%s: %v", path, out)
		return out
	}
	run := func(path string) map[string]any {
		t.Helper()
		r := call(http.StatusAccepted, http.MethodPost, path, nil)
		arbortest.WaitRun(t, n, r["id"].(string))
		return r
	}

	x := call(http.StatusCreated, http.MethodPost, "/experiments", map[string]any{"question": "does a brief prompt still ship it?",
		"evals": []any{"ships"}, "cases": []any{caseID}})
	xid := x["id"].(string)
	assert.Equal(t, "proposed", x["status"])
	c1 := call(http.StatusCreated, http.MethodPost, "/experiments/"+xid+"/candidates", map[string]any{"overlay": map[string]any{"prompt.style": map[string]any{"text": "Be brief."}}, "note": "brief"})
	assert.Equal(t, "c1", c1["name"])

	first := run("/experiments/" + xid + "/runs")
	rep := view("/experiments/" + xid)
	latest := rep["latest"].(map[string]any)
	assert.Equal(t, first["id"], latest["run"])
	cells := map[string]map[string]any{}
	for _, c := range latest["grid"].([]any) {
		cells[c.(map[string]any)["arm"].(string)] = c.(map[string]any)
	}
	assert.Equal(t, map[string]any{"mean": 1.0, "n": 1.0}, cells["base"]["grade"])
	assert.Equal(t, map[string]any{"mean": 0.0, "n": 1.0}, cells["c1"]["grade"])
	grid := view("/runs/" + first["id"].(string))
	assert.Len(t, grid["cells"], 2, "the run's grid: one case × two arms")
	assert.Equal(t, "experiment", grid["footer"].(map[string]any)["owner"])
	assert.Equal(t, -1.0, cells["c1"]["delta"], "c1 below the base")
	assert.Equal(t, 0.0, cells["c1"]["unfired"], "it fired on the replay")

	call(http.StatusOK, http.MethodPost, "/experiments/"+xid+"/candidates/c1/drop", nil)
	c2 := call(http.StatusCreated, http.MethodPost, "/experiments/"+xid+"/candidates", map[string]any{"overlay": map[string]any{"tool.lookup.description": "Finds it."}})
	assert.Equal(t, "c2", c2["name"])
	second := run("/experiments/" + xid + "/runs")
	got := call(http.StatusOK, http.MethodGet, "/experiments/"+xid+"/runs/"+second["id"].(string), nil)
	assert.Equal(t, "done", got["status"])
	var arms []string
	for _, a := range got["arms"].([]any) {
		arms = append(arms, a.(map[string]any)["name"].(string))
	}
	assert.Equal(t, []string{"base", "c2"}, arms, "the dropped candidate is not run")
	assert.Equal(t, map[string]any{"kind": "experiment", "id": xid}, got["owner"])

	// a second copy of the case, held out; its holdout graded once
	held := call(http.StatusCreated, http.MethodPost, "/cases/"+caseID+"/keep", map[string]any{"experiment": xid})
	call(http.StatusOK, http.MethodPut, "/experiments/"+xid+"/cases/"+held["id"].(string), map[string]any{"holdout": true})
	h := run("/experiments/" + xid + "/holdout")
	hr := call(http.StatusOK, http.MethodGet, "/experiments/"+xid+"/runs/"+h["id"].(string), nil)
	assert.Equal(t, true, hr["holdout"])
	assert.Equal(t, []any{held["id"]}, hr["cases"], "the held-out case alone")
	code, again := qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/holdout", ops.Token, nil)
	assert.Equal(t, http.StatusConflict, code, "%v", again)
	assert.Equal(t, quality.CodeHoldoutGiven, again["code"])

	rep = view("/experiments/" + xid)
	assert.Len(t, rep["holdout"], 1, "the holdout apart")
	assert.Len(t, rep["runs"], 3)
	views := map[string]map[string]any{}
	for _, c := range rep["candidates"].([]any) {
		views[c.(map[string]any)["name"].(string)] = c.(map[string]any)
	}
	assert.Equal(t, "dropped", views["c1"]["status"])
	assert.Equal(t, -1.0, views["c1"]["best_delta"])
	assert.Equal(t, 0.0, views["c2"]["best_delta"])
	rows := view("/experiments")["items"].([]any)
	require.Len(t, rows, 1)
	row := rows[0].(map[string]any)
	assert.Equal(t, "c2", row["current"].(map[string]any)["name"])
	assert.Equal(t, 1.0, row["dropped"])
	assert.Equal(t, 2.0, row["cases"])

	code, out := qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/conclude", pub.Token, map[string]any{"promote": "c2"})
	require.Equal(t, http.StatusOK, code, "%v", out)
	assert.Equal(t, "concluded", out["experiment"].(map[string]any)["status"])
	d, err := n.App.GetDraft.Do(n.Ctx, app)
	require.NoError(t, err)
	assert.Equal(t, "Finds it.", d.Settings.Tools["lookup"].Description, "c2 staged into the draft")
}

// The same loop through the CLI with --json (docs/2026-10-25-design-agent-cli.md):
// experiment add with its first candidate, run, report, candidate drop and
// add, run, case keep and experiment case hold, holdout, conclude --promote;
// every answer the route's body.
func TestTheExperimentLoopThroughTheCLI(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t)
	pub := n.Identity("pub", domain.AudienceEmployee, domain.ScopeSessionsReadAll, domain.ScopeAdminRead, domain.ScopeSettingsWrite)
	shipsEval(t, n, app, ops)
	caseID := cutCase(t, n, app, ops, "where is my order", sid, at)
	arborAs := func(token string, args ...string) (map[string]any, error) {
		t.Helper()
		root := cli.NewRoot()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(io.Discard)
		root.SetArgs(append(append([]string{"--server", n.URL(), "--token", token, "quality"}, args...), "--app", app, "--json"))
		err := root.ExecuteContext(n.Ctx)
		var body map[string]any
		if s := strings.TrimSpace(out.String()); s != "" {
			require.NoError(t, json.Unmarshal([]byte(s), &body), "%s", s)
		}
		return body, err
	}
	must := func(args ...string) map[string]any {
		t.Helper()
		out, err := arborAs(ops.Token, args...)
		require.NoError(t, err, "arbor quality %s: %v", strings.Join(args, " "), out)
		return out
	}

	x := must("experiment", "add", "--question", "does a brief prompt still ship it?", "--eval", "ships", "--case", caseID,
		"--set", `prompt.style={"text":"Be brief."}`)
	xid := x["id"].(string)
	assert.Len(t, x["candidates"], 1, "its first candidate")
	r := must("experiment", "run", xid, "--poll", "20ms")
	assert.Equal(t, "done", r["status"])
	rep := must("experiment", "report", xid)
	assert.Equal(t, r["id"], rep["latest"].(map[string]any)["run"])
	must("experiment", "candidate", "drop", xid, "c1")
	c2 := must("experiment", "candidate", "add", xid, "--set", `tool.lookup.description="Finds it."`)
	assert.Equal(t, "c2", c2["name"])
	r = must("experiment", "run", xid, "--poll", "20ms")
	assert.Len(t, r["arms"], 2, "the base and c2")
	held := must("case", "keep", caseID, "--into", "experiment:"+xid)
	must("experiment", "case", "hold", xid, held["id"].(string))
	h := must("experiment", "holdout", xid, "--poll", "20ms")
	assert.Equal(t, true, h["holdout"])
	_, err := arborAs(ops.Token, "experiment", "conclude", xid, "--promote", "c2")
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "a promote stages a draft: settings:write: %v", err)
	out, err := arborAs(pub.Token, "experiment", "conclude", xid, "--promote", "c2", "--note", "the tool's wording")
	require.NoError(t, err, "%v", out)
	assert.Equal(t, "concluded", out["experiment"].(map[string]any)["status"])
	d, err := n.App.GetDraft.Do(n.Ctx, app)
	require.NoError(t, err)
	assert.Equal(t, "Finds it.", d.Settings.Tools["lookup"].Description)
	assert.True(t, strings.HasPrefix(d.Note, "the tool's wording"), "%q", d.Note)
	rows := must("experiment", "list")
	assert.Len(t, rows["items"], 1)
}
