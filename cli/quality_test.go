package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

func runEval(t *testing.T, cfg *cliConfig, args ...string) (string, string, error) {
	t.Helper()
	c := newQualityCmd(cfg)
	var out, errOut bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&errOut)
	c.SetArgs(args)
	c.SilenceUsage, c.SilenceErrors = true, true
	err := c.ExecuteContext(context.Background())
	return out.String(), errOut.String(), err
}

// evalServer answers the module's routes from a table of paths, recording
// each request's method, path and body.
type evalServer struct {
	mu     sync.Mutex
	calls  []string
	bodies map[string]map[string]any
	answer func(method, path string) (int, string)
}

func (s *evalServer) start(t *testing.T) *cliConfig {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		key := r.Method + " " + r.URL.RequestURI()
		s.calls = append(s.calls, key)
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 {
			var b map[string]any
			_ = json.Unmarshal(raw, &b)
			s.bodies[key] = b
		}
		s.mu.Unlock()
		code, body := s.answer(r.Method, r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &cliConfig{Server: srv.URL}
}

const evalPrefix = "/v1/apps/shop/m/quality"

// `arbor quality` sits in the help's Project group beside session and
// schedules (it talks to the project's --env, its --app the project's),
// and its tree is area, entity, verb: eval, benchmark, case, experiment
// (its candidates a level below), probe; there is no suite.
func TestQualityIsAProjectCommandListingItsTree(t *testing.T) {
	root := NewRoot()
	c, _, err := root.Find([]string{"quality"})
	require.NoError(t, err)
	assert.Equal(t, groupProject, c.GroupID)
	tree := map[string][]string{}
	for _, entity := range c.Commands() {
		for _, verb := range entity.Commands() {
			name := verb.Name()
			for _, leaf := range verb.Commands() {
				name += " " + leaf.Name()
			}
			tree[entity.Name()] = append(tree[entity.Name()], name)
		}
	}
	assert.Equal(t, map[string][]string{
		"eval":       {"get", "grade", "grades", "list", "matches", "rm", "set"},
		"benchmark":  {"cancel", "case add list mark rm", "get", "heatmap", "history", "list", "rm", "run", "runs", "set"},
		"case":       {"add", "get", "keep", "list", "rm"},
		"experiment": {"add", "cancel", "candidate add drop list restore", "case hold list", "conclude", "gather run set", "get", "holdout", "list", "report", "rm", "run", "runs", "skip"},
		"probe":      {"add", "formalize", "get", "keep", "list", "rm"},
		"monitor":    {"due", "get", "graded", "list", "pause", "resume", "rm", "set"},
	}, tree)
	_, _, err = root.Find([]string{"run", "smoke"})
	assert.NoError(t, err, "arbor run is still the app's run")

	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--help"})
	require.NoError(t, root.Execute())
	help := out.String()
	project, node, at := strings.Index(help, "Project:"), strings.Index(help, "Node:"), strings.Index(help, "\n  quality ")
	assert.True(t, project >= 0 && node > project && at > project && at < node, "quality is listed under Project:\n%s", help)
}

const benchmarkAnswer = `{"app":"shop","name":"refunds","note":"the refunds","every_revision":true,"bands":{"good":0.85,"acceptable":0.7},"updated_at":"2026-11-08T09:00:00Z"}`

const caseAnswer = `{"id":"c9","name":"asked twice","benchmark":"refunds","origin":{"session":"s1","at":12},"until":{"kind":"reply"},"source":{"case":"c2"}}`

// The benchmark's commands are its routes: set writes it (a merge: a new one
// from its flags, an existing one with what its flags leave out kept), case
// add keeps cases into it (a copy each, marked a regression check when
// asked), case mark changes one case's marks, case rm deletes one of its
// cases, case list lists them, history reads it by revision, heatmap every benchmark × the
// last revisions, rm deletes it; case keep copies a case into an owner and case list
// narrows to one's; experiment case hold flips one of an experiment's cases.
func TestQualityBenchmarks(t *testing.T) {
	s := &evalServer{bodies: map[string]map[string]any{}}
	exists := false
	s.answer = func(method, path string) (int, string) {
		switch method + " " + path {
		case "GET " + evalPrefix + "/benchmarks/refunds":
			if !exists {
				return http.StatusNotFound, `{"code":"not_found.benchmark","reason":"no benchmark refunds"}`
			}
			return http.StatusOK, benchmarkAnswer
		case "PUT " + evalPrefix + "/benchmarks/refunds":
			exists = true
			return http.StatusOK, benchmarkAnswer
		case "GET " + evalPrefix + "/benchmarks?limit=1":
			return http.StatusOK, `{"items":[` + benchmarkAnswer + `],"next":"refunds"}`
		case "POST " + evalPrefix + "/cases/c2/keep", "POST " + evalPrefix + "/cases/c3/keep":
			return http.StatusCreated, caseAnswer
		case "GET " + evalPrefix + "/benchmarks/refunds/cases", "GET " + evalPrefix + "/cases?benchmark=refunds", "GET " + evalPrefix + "/experiments/x1/cases":
			return http.StatusOK, `{"items":[` + caseAnswer + `]}`
		case "DELETE " + evalPrefix + "/benchmarks/refunds/cases/c9", "DELETE " + evalPrefix + "/benchmarks/refunds":
			return http.StatusNoContent, ``
		case "PUT " + evalPrefix + "/experiments/x1/cases/c9":
			return http.StatusOK, `{"id":"c9","name":"asked twice","experiment":"x1","holdout":true,"origin":{"session":"s1","at":12},"until":{"kind":"reply"}}`
		case "GET " + evalPrefix + "/view/benchmarks/refunds":
			return http.StatusOK, `{"benchmark":` + benchmarkAnswer + `,"cases":[],"history":[{"run":"r2","revision":8,"status":"done","score":{"mean":0,"n":1},"band":"poor","evals":[{"eval":"ships","grade":{"mean":0,"n":1},"cost_micros":20}],"cost_micros":120}],"runs":[]}`
		case "GET " + evalPrefix + "/view/benchmarks?revisions=2":
			return http.StatusOK, `{"revisions":[{"revision":8},{"revision":7,"serving":true}],"serving":7,"rows":[{"benchmark":"refunds","bands":{"good":0.85,"acceptable":0.7},"cells":[{"revision":8,"state":"running"},{"revision":7,"state":"done","run":"r1","score":{"mean":0.9,"n":3},"band":"good"}]},{"benchmark":"idle","bands":{"good":0.85,"acceptable":0.7},"cells":[{"revision":8,"state":"not_run"},{"revision":7,"state":"not_run"}]}]}`
		case "PUT " + evalPrefix + "/benchmarks/refunds/cases/c9":
			return http.StatusOK, caseAnswer
		}
		return http.StatusNotFound, `{"code":"not_found","reason":"` + path + `"}`
	}
	cfg := s.start(t)
	out, _, err := runEval(t, cfg, "benchmark", "set", "refunds", "--app", "shop", "--every-revision", "--note", "the refunds")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"note": "the refunds", "every_revision": true}, s.bodies["PUT "+evalPrefix+"/benchmarks/refunds"], "a new one: the bands left to the defaults")
	assert.Contains(t, out, "benchmark refunds  good >= 0.85, acceptable >= 0.70  every revision")
	// an existing one: a merge, what the flags leave out kept (the brief's R2)
	_, _, err = runEval(t, cfg, "benchmark", "set", "refunds", "--app", "shop", "--good", "0.9")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"note": "the refunds", "every_revision": true, "bands": map[string]any{"good": 0.9, "acceptable": 0.7}},
		s.bodies["PUT "+evalPrefix+"/benchmarks/refunds"], "--good changes the good band alone")
	_, _, err = runEval(t, cfg, "benchmark", "set", "refunds", "--app", "shop", "--every-revision=false")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"note": "the refunds", "every_revision": false, "bands": map[string]any{"good": 0.85, "acceptable": 0.7}},
		s.bodies["PUT "+evalPrefix+"/benchmarks/refunds"], "the note and the stored bands kept")
	out, _, err = runEval(t, cfg, "benchmark", "case", "add", "refunds", "c2", "c3", "--app", "shop")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"benchmark": "refunds"}, s.bodies["POST "+evalPrefix+"/cases/c3/keep"])
	_, _, err = runEval(t, cfg, "benchmark", "case", "add", "refunds", "c3", "--regression", "--app", "shop")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"benchmark": "refunds", "regression": true}, s.bodies["POST "+evalPrefix+"/cases/c3/keep"])
	_, _, err = runEval(t, cfg, "benchmark", "case", "mark", "refunds", "c9", "--regression=false", "--app", "shop")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"regression": false}, s.bodies["PUT "+evalPrefix+"/benchmarks/refunds/cases/c9"], "only the flag given")
	_, _, err = runEval(t, cfg, "benchmark", "case", "mark", "refunds", "c9", "--app", "shop")
	assert.True(t, domain.HasCode(err, "req.invalid"), "a mark to change: %v", err)
	assert.Contains(t, out, "case c9  asked twice  from s1@12")
	out, _, err = runEval(t, cfg, "benchmark", "case", "rm", "refunds", "c9", "--app", "shop", "--yes")
	require.NoError(t, err)
	assert.Equal(t, "removed c9 from benchmark refunds\n", out)
	out, _, err = runEval(t, cfg, "benchmark", "case", "list", "refunds", "--app", "shop")
	require.NoError(t, err)
	assert.Contains(t, out, "case c9  asked twice")
	out, _, err = runEval(t, cfg, "benchmark", "history", "refunds", "--app", "shop")
	require.NoError(t, err)
	assert.Regexp(t, `r8\s+done\s+0\.000 \(1\)\s+poor\s+ships 0\.000 \(1\)\s+\$0\.000120\s+r2`, out)
	out, _, err = runEval(t, cfg, "benchmark", "heatmap", "--revisions", "2", "--app", "shop")
	require.NoError(t, err)
	assert.Regexp(t, `benchmark\s+r8\s+r7\*\n`, out)
	assert.Regexp(t, `refunds\s+running\s+0\.900 good\n`, out)
	assert.Regexp(t, `idle\s+-\s+-\n`, out)
	out, _, err = runEval(t, cfg, "benchmark", "list", "--app", "shop", "--limit", "1")
	require.NoError(t, err)
	assert.Contains(t, out, "more: --after refunds")
	_, _, err = runEval(t, cfg, "case", "keep", "c2", "--app", "shop", "--into", "benchmark:refunds")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"benchmark": "refunds"}, s.bodies["POST "+evalPrefix+"/cases/c2/keep"])
	_, _, err = runEval(t, cfg, "case", "keep", "c2", "--app", "shop")
	assert.True(t, domain.HasCode(err, "req.invalid"), "one owner: %v", err)
	_, _, err = runEval(t, cfg, "case", "keep", "c2", "--app", "shop", "--benchmark", "refunds")
	assert.Error(t, err, "one spelling: --into")
	out, _, err = runEval(t, cfg, "case", "list", "--app", "shop", "--benchmark", "refunds")
	require.NoError(t, err)
	assert.Contains(t, out, "case c9")
	out, _, err = runEval(t, cfg, "experiment", "case", "hold", "x1", "c9", "--app", "shop")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"holdout": true}, s.bodies["PUT "+evalPrefix+"/experiments/x1/cases/c9"])
	out, _, err = runEval(t, cfg, "experiment", "case", "list", "x1", "--app", "shop")
	require.NoError(t, err)
	assert.Contains(t, out, "case c9")
	out, _, err = runEval(t, cfg, "benchmark", "rm", "refunds", "--app", "shop", "--yes")
	require.NoError(t, err)
	assert.Equal(t, "deleted benchmark refunds\n", out)
}

const runRunning = `{"id":"r1","app":"shop","experiment":"x1","cases":["c1"],"arms":[{"name":"base","revision":3},{"name":"c1","candidate":"c1","revision":3}],"status":"running","created_at":"2026-11-08T09:00:00Z"}`
const runDone = `{"id":"r1","app":"shop","experiment":"x1","cases":["c1"],"arms":[{"name":"base","revision":3},{"name":"c1","candidate":"c1","revision":3}],"status":"done",
	"evals":{"ships":2},"summary":{"cells":2,"done":2,"arms":[{"arm":"base","revision":3,"cells":1,"done":1,"failed":0,"cost_micros":150,"evals":[{"eval":"ships","count":1,"mean":1}],"rank":1},
	{"arm":"c1","revision":3,"cells":1,"done":1,"failed":0,"cost_micros":50,"evals":[{"eval":"ships","count":0,"mean":0,"fired":{"n":0,"of":1},"unfired":1}],"rank":2}],"replays":[]},"created_at":"2026-11-08T09:00:00Z"}`

const experimentAnswer = `{"id":"x1","app":"shop","question":"does brief ship it?","base":3,"evals":["ships"],"status":"testing",
	"candidates":[{"name":"c1","overlay":{"prompt.style":{"text":"brief"}},"status":"run"},{"name":"c2","overlay":{"prompt.style":{"text":"warm"}},"status":"dropped"}]}`

// The experiment's loop from the shell: new writes it (its base, evals,
// objective, cases, holdout share and a first candidate from --set),
// candidate add/drop/restore/list its candidates, gather stores the query,
// run and holdout start a run and follow it to its end printing the arms,
// show reads the report, conclude promotes or abandons.
func TestQualityExperiments(t *testing.T) {
	s := &evalServer{bodies: map[string]map[string]any{}}
	reads := 0
	s.answer = func(method, path string) (int, string) {
		switch method + " " + path {
		case "POST " + evalPrefix + "/experiments", "GET " + evalPrefix + "/experiments/x1", "PUT " + evalPrefix + "/experiments/x1/gather",
			"POST " + evalPrefix + "/experiments/x1/candidates/c2/drop", "POST " + evalPrefix + "/experiments/x1/candidates/c2/restore":
			return http.StatusOK, experimentAnswer
		case "POST " + evalPrefix + "/experiments/x1/candidates":
			return http.StatusCreated, `{"name":"c3","overlay":{"var.tone":"warm"},"status":"proposed","note":"warmer"}`
		case "GET " + evalPrefix + "/experiments/x1/candidates?all=true":
			return http.StatusOK, `{"items":[{"name":"c1","overlay":{},"status":"run","runs":["r1"]}]}`
		case "POST " + evalPrefix + "/experiments/x1/runs", "POST " + evalPrefix + "/experiments/x1/holdout":
			return http.StatusAccepted, runRunning
		case "POST " + evalPrefix + "/experiments/x1/runs/r1/cancel", "POST " + evalPrefix + "/benchmarks/nightly/runs/r1/cancel":
			return http.StatusOK, `{"id":"r1","app":"shop","status":"cancelled","cases":["c1"],"created_at":"2026-11-08T09:00:00Z"}`
		case "GET " + evalPrefix + "/experiments/x1/runs/r1":
			reads++
			if reads < 2 {
				return http.StatusOK, runRunning
			}
			return http.StatusOK, runDone
		case "GET " + evalPrefix + "/experiments/x1/runs?status=done":
			return http.StatusOK, `{"items":[` + runDone + `]}`
		case "GET " + evalPrefix + "/view/experiments?limit=5":
			return http.StatusOK, `{"items":[{"id":"x1","question":"does brief ship it?","base":3,"status":"testing","current":{"name":"c1","keys":["prompt.style"]},"dropped":1,"cases":1,
				"latest":{"run":"r1","candidate":"c1","better":0,"of":1,"mean_delta":-1},"cost_micros":200}]}`
		case "GET " + evalPrefix + "/view/experiments/x1":
			return http.StatusOK, `{"experiment":` + experimentAnswer + `,"latest":{"run":"r1","grid":[{"eval":"ships","arm":"c1","grade":{"mean":0,"n":1},"delta":-1}],"arms":[{"arm":"c1","cost_micros":50,"rank":2}]},
				"holdout":[],"runs":[],"lineage":[],"candidates":[]}`
		case "POST " + evalPrefix + "/experiments/x1/conclude":
			return http.StatusOK, `{"experiment":` + experimentAnswer + `,"base_diff":[{"key":"actor.front.model.temperature","tested":0.5,"latest":0.9}]}`
		}
		return http.StatusNotFound, `{"code":"not_found","reason":"` + path + `"}`
	}
	cfg := s.start(t)
	out, _, err := runEval(t, cfg, "experiment", "add", "--app", "shop", "--question", "does brief ship it?", "--base", "3", "--eval", "ships",
		"--objective", "ships=0.8/0.5,cost=0.2", "--case", "c1", "--holdout", "0.25", "--set", `prompt.style={"text":"brief"}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"question": "does brief ship it?", "base": map[string]any{"revision": 3.0}, "evals": []any{"ships"}, "cases": []any{"c1"},
		"holdout": map[string]any{"share": 0.25, "seed": 0.0}, "objective": map[string]any{"evals": []any{map[string]any{"eval": "ships", "weight": 0.8, "floor": 0.5}}, "cost_weight": 0.2},
		"candidates": []any{map[string]any{"overlay": map[string]any{"prompt.style": map[string]any{"text": "brief"}}}}}, s.bodies["POST "+evalPrefix+"/experiments"])
	assert.Contains(t, out, "experiment x1  testing  base r3")
	assert.NotContains(t, out, "c2 ", "a dropped candidate is not shown")

	out, _, err = runEval(t, cfg, "experiment", "candidate", "add", "x1", "--app", "shop", "--set", "var.tone=warm", "--note", "warmer")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"overlay": map[string]any{"var.tone": "warm"}, "note": "warmer"}, s.bodies["POST "+evalPrefix+"/experiments/x1/candidates"])
	assert.Contains(t, out, "c3  proposed")
	for _, verb := range []string{"drop", "restore"} {
		_, _, err = runEval(t, cfg, "experiment", "candidate", verb, "x1", "c2", "--app", "shop")
		require.NoError(t, err, verb)
	}
	out, _, err = runEval(t, cfg, "experiment", "cancel", "x1", "r1", "--app", "shop")
	require.NoError(t, err)
	assert.Contains(t, out, "run r1  cancelled")
	_, _, err = runEval(t, cfg, "benchmark", "cancel", "nightly", "r1", "--app", "shop")
	require.NoError(t, err)
	out, _, err = runEval(t, cfg, "experiment", "candidate", "list", "x1", "--all", "--app", "shop")
	require.NoError(t, err)
	assert.Contains(t, out, "c1  run  {}")
	_, _, err = runEval(t, cfg, "experiment", "gather", "set", "x1", "--app", "shop", "--eval", "ships", "--window", "72h", "--label", "tier=gold", "--closed", "--hits", "20")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"eval": "ships", "window": "72h0m0s", "ingress": "", "revision": 0.0, "limit": 20.0, "open": false, "labels": map[string]any{"tier": "gold"}},
		s.bodies["PUT "+evalPrefix+"/experiments/x1/gather"])

	out, errOut, err := runEval(t, cfg, "experiment", "run", "x1", "--app", "shop", "--candidate", "c1", "--repeat", "2", "--poll", "1ms", "--space", "prompt.style")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"label": "", "policy": map[string]any{"repeat": 2.0}, "candidates": []any{"c1"}, "space": []any{"prompt.style"}}, s.bodies["POST "+evalPrefix+"/experiments/x1/runs"])
	assert.Contains(t, errOut, "run r1 started")
	assert.Regexp(t, `base\s+r3\s+1/1\s+0\s+-\s+ships 1\.000 \(1\)\s+\$0\.000150\s+1`, out)
	assert.Contains(t, out, "ships 0.000 (0) didn't fire on 1 of 1")
	assert.Contains(t, out, "graded by ships v2")
	reads = 0
	out, _, err = runEval(t, cfg, "experiment", "holdout", "x1", "--app", "shop", "--poll", "1ms", "--json")
	require.NoError(t, err)
	assert.Contains(t, out, `"status": "done"`)
	out, _, err = runEval(t, cfg, "experiment", "runs", "x1", "--app", "shop", "--status", "done")
	require.NoError(t, err)
	assert.Contains(t, out, "run r1  done")
	out, _, err = runEval(t, cfg, "experiment", "list", "--app", "shop", "--limit", "5")
	require.NoError(t, err)
	assert.Regexp(t, `x1\s+testing\s+r3\s+c1 prompt.style\s+1\s+1\s+better on 0 of 1, -1.000`, out)
	out, _, err = runEval(t, cfg, "experiment", "report", "x1", "--app", "shop")
	require.NoError(t, err)
	assert.Regexp(t, `ships\s+c1\s+0\.000\s+1\s+-1\.000`, out)
	out, _, err = runEval(t, cfg, "experiment", "conclude", "x1", "--app", "shop", "--promote", "c1", "--from", "tested", "--note", "ship it")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"promote": "c1", "from": "tested", "note": "ship it"}, s.bodies["POST "+evalPrefix+"/experiments/x1/conclude"])
	assert.Contains(t, out, "staged into the draft")
	assert.Contains(t, out, "base moved: actor.front.model.temperature is 0.5 tested, 0.9 now")
	_, _, err = runEval(t, cfg, "experiment", "conclude", "x1", "--app", "shop")
	assert.True(t, domain.HasCode(err, "req.invalid"), "--promote or --abandon: %v", err)
	_, _, err = runEval(t, cfg, "experiment", "conclude", "x1", "--app", "shop", "--abandon")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"abandon": true, "note": ""}, s.bodies["POST "+evalPrefix+"/experiments/x1/conclude"])
}

// A run's command exits non-zero (quality.failed) when the run did not end
// done or a replay could not run; a grade never fails it.
func TestQualityRunFailsOnAReplayThatCouldNotRunAndOnAFailedRun(t *testing.T) {
	for name, tc := range map[string]struct {
		run, reason string
	}{
		"a replay that could not run": {`{"id":"r1","status":"done","summary":{"cells":1,"done":1,"arms":[{"arm":"r7","failed":1}],"replays":[{"case":"c1","arm":"r7","failed":true,"end_reason":"not_found.quality_prefix: gone"}]}}`, "1 replay could not run"},
		"a failed run":                {`{"id":"r1","status":"failed","error":"cell c1/r7: boom"}`, "failed: cell c1/r7: boom"},
		"a cancelled run":             {`{"id":"r1","status":"cancelled","error":"cancelled"}`, "cancelled"},
	} {
		t.Run(name, func(t *testing.T) {
			s := &evalServer{bodies: map[string]map[string]any{}}
			s.answer = func(method, path string) (int, string) {
				switch method + " " + path {
				case "POST " + evalPrefix + "/benchmarks/nightly/runs":
					return http.StatusAccepted, `{"id":"r1","status":"running"}`
				case "GET " + evalPrefix + "/benchmarks/nightly/runs/r1":
					return http.StatusOK, tc.run
				}
				return http.StatusNotFound, `{"code":"not_found"}`
			}
			cfg := s.start(t)
			out, _, err := runEval(t, cfg, "benchmark", "run", "nightly", "r8", "--app", "shop", "--poll", "1ms")
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, CodeQualityFailed), "%v", err)
			assert.Contains(t, err.Error(), tc.reason)
			assert.Equal(t, 1, ExitCode(err))
			assert.Equal(t, map[string]any{"label": "", "policy": map[string]any{}, "revisions": []any{8.0}}, s.bodies["POST "+evalPrefix+"/benchmarks/nightly/runs"])
			if name == "a replay that could not run" {
				assert.Contains(t, out, "c1/r7 did not run: not_found.quality_prefix: gone")
			}
		})
	}
}

// The probe's commands: new forks and grades (its until, label, seed,
// intercepts and overlay sent), get and list read, keep keeps the point
// (into an experiment or a benchmark, its one owner), formalize makes an
// experiment of it, rm drops it.
func TestQualityProbes(t *testing.T) {
	s := &evalServer{bodies: map[string]map[string]any{}}
	probe := `{"probe":{"id":"p1","status":"done"},"replay":{"session":"t1","until":"met","end_reason":"until","grades":[` + gradeAnswer + `]}}`
	s.answer = func(method, path string) (int, string) {
		switch method + " " + path {
		case "POST " + evalPrefix + "/probes", "GET " + evalPrefix + "/probes/p1":
			return http.StatusOK, probe
		case "GET " + evalPrefix + "/probes":
			return http.StatusOK, `{"items":[{"id":"p1","status":"done","created_at":"2026-11-08T09:00:00Z"}]}`
		case "POST " + evalPrefix + "/probes/p1/keep":
			return http.StatusCreated, `{"id":"c9","name":"kept","origin":{"session":"s1","at":12},"until":{"kind":"reply"},"source":{"probe":"p1"}}`
		case "POST " + evalPrefix + "/probes/p1/formalize":
			return http.StatusCreated, `{"experiment":` + experimentAnswer + `,"case":{"id":"c9","name":"kept","origin":{"session":"s1","at":12},"until":{"kind":"reply"}}}`
		case "DELETE " + evalPrefix + "/probes/p1":
			return http.StatusNoContent, ``
		}
		return http.StatusNotFound, `{"code":"not_found","reason":"` + path + `"}`
	}
	cfg := s.start(t)
	out, _, err := runEval(t, cfg, "probe", "add", "--app", "shop", "--session", "s1", "--at", "12", "--until", "turn:4", "--label", "try brief", "--seed", "7",
		"--intercept", "tool:lookup=stub:{\"ok\":true}", "--set", "prompt.style={\"text\":\"brief\"}", "--wait", "5s")
	require.NoError(t, err)
	b := s.bodies["POST "+evalPrefix+"/probes"]
	assert.Equal(t, map[string]any{"kind": "turn", "steps": 4.0}, b["until"])
	assert.Equal(t, "try brief", b["label"])
	assert.Equal(t, 7.0, b["seed"])
	assert.Equal(t, "5s", b["wait"])
	assert.Equal(t, map[string]any{"prompt.style": map[string]any{"text": "brief"}}, b["overlay"])
	assert.Len(t, b["intercepts"], 1)
	assert.Nil(t, b["base"], "the change alone")
	assert.Contains(t, out, "probe p1  done")
	assert.Contains(t, out, "s1 5..13 of c  0.80")
	_, _, err = runEval(t, cfg, "probe", "add", "--app", "shop", "--session", "s1", "--at", "12", "--base")
	require.NoError(t, err)
	assert.Equal(t, true, s.bodies["POST "+evalPrefix+"/probes"]["base"], "the base beside it")
	out, _, err = runEval(t, cfg, "probe", "list", "--app", "shop")
	require.NoError(t, err)
	assert.Contains(t, out, "probe p1  done")
	_, _, err = runEval(t, cfg, "probe", "get", "p1", "--app", "shop")
	require.NoError(t, err)
	out, _, err = runEval(t, cfg, "probe", "keep", "p1", "--app", "shop", "--name", "kept", "--experiment", "x1")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"name": "kept", "experiment": "x1", "benchmark": ""}, s.bodies["POST "+evalPrefix+"/probes/p1/keep"])
	assert.Contains(t, out, "case c9  kept  from s1@12")
	out, _, err = runEval(t, cfg, "probe", "formalize", "p1", "--app", "shop", "--question", "does brief ship it?", "--eval", "ships")
	require.NoError(t, err)
	assert.Equal(t, "does brief ship it?", s.bodies["POST "+evalPrefix+"/probes/p1/formalize"]["question"])
	assert.Contains(t, out, "experiment x1")
	out, _, err = runEval(t, cfg, "probe", "rm", "p1", "--app", "shop", "--yes")
	require.NoError(t, err)
	assert.Equal(t, "dropped probe p1\n", out)
}

// Every quality command surfaces the edge's envelope (its code, reason
// and details) and exits with the code's class: a refused request 2, a
// forbidden caller 3, an experiment the app does not have 4, a concluded
// experiment's case 5, a node running no runs 6.
func TestQualityRefusalsSurfaceTheEnvelope(t *testing.T) {
	s := &evalServer{bodies: map[string]map[string]any{}}
	s.answer = func(method, path string) (int, string) {
		switch method + " " + path {
		case "POST " + evalPrefix + "/experiments":
			return http.StatusBadRequest, `{"code":"req.invalid","reason":"the experiment is malformed","details":[{"field":"cases[0]","code":"unknown","message":"no case other-app-case"}],"retryable":false,"trace_id":"t-1"}`
		case "GET " + evalPrefix + "/view/experiments":
			return http.StatusForbidden, `{"code":"auth.forbidden","reason":"quality.read is an operator's"}`
		case "GET " + evalPrefix + "/view/experiments/nope":
			return http.StatusNotFound, `{"code":"not_found.quality_experiment","reason":"no experiment nope"}`
		case "DELETE " + evalPrefix + "/cases/c1":
			return http.StatusConflict, `{"code":"conflict.quality_experiment_concluded","reason":"experiment x1 is concluded"}`
		case "POST " + evalPrefix + "/probes":
			return http.StatusServiceUnavailable, `{"code":"unavailable.quality_run","reason":"this node runs no runs","retryable":true}`
		}
		return http.StatusNotFound, `{"code":"not_found","reason":"` + path + `"}`
	}
	cfg := s.start(t)
	_, _, err := runEval(t, cfg, "experiment", "add", "--question", "q", "--case", "other-app-case", "--app", "shop")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, err.Error(), "the experiment is malformed (trace t-1)")
	de := domain.As(err)
	require.NotNil(t, de)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "cases[0]", de.Details[0].Field)
	assert.Equal(t, 2, ExitCode(err))
	_, _, err = runEval(t, cfg, "experiment", "list", "--app", "shop")
	assert.Equal(t, 3, ExitCode(err), "%v", err)
	_, _, err = runEval(t, cfg, "experiment", "report", "nope", "--app", "shop")
	assert.True(t, domain.HasCode(err, "not_found.quality_experiment"), "%v", err)
	assert.Equal(t, 4, ExitCode(err))
	_, _, err = runEval(t, cfg, "case", "rm", "c1", "--app", "shop", "--yes")
	assert.Equal(t, 5, ExitCode(err), "%v", err)
	_, _, err = runEval(t, cfg, "probe", "add", "--app", "shop", "--session", "s1", "--at", "3")
	assert.Equal(t, 6, ExitCode(err), "%v", err)
	_, _, err = runEval(t, cfg, "experiment", "add", "--question", "q", "--base", "2", "--label", "stable", "--app", "shop")
	assert.Equal(t, 2, ExitCode(err), "both a revision and a label: %v", err)
}

// A malformed flag is refused before anything is sent, as a request the
// CLI will not make: req.invalid, exit 2, as the node's own refusal of it
// would be.
func TestQualityMalformedFlagsAreInvalidRequests(t *testing.T) {
	s := &evalServer{bodies: map[string]map[string]any{}}
	s.answer = func(method, path string) (int, string) { return http.StatusOK, `{}` }
	cfg := s.start(t)
	for _, args := range [][]string{
		{"probe", "add", "--app", "shop", "--session", "s1", "--at", "1", "--until", "soon"},
		{"probe", "add", "--app", "shop", "--session", "s1", "--at", "1", "--until", "steps"},
		{"probe", "add", "--app", "shop", "--session", "s1", "--at", "1", "--intercept", "tool:lookup"},
		{"probe", "add", "--app", "shop", "--session", "s1", "--at", "1", "--prompt", "style"},
		{"experiment", "add", "--app", "shop", "--question", "q", "--objective", "ships"},
		{"experiment", "add", "--app", "shop", "--question", "q", "--overlay", t.TempDir() + "/missing.json"},
		{"experiment", "run", "x1", "--app", "shop", "--cell-timeout", "-1s"},
		{"experiment", "gather", "set", "x1", "--app", "shop", "--eval", "e", "--open", "--closed"},
		{"experiment", "gather", "set", "x1", "--app", "shop", "--eval", "e", "--label", "tier"},
		{"eval", "set", "e", "--app", "shop", "--matcher", `{"when":{"cap_fired":{}}}`, "--check", "[1]"},
	} {
		_, _, err := runEval(t, cfg, args...)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%v: %v", args, err)
		assert.Equal(t, 2, ExitCode(err), "%v", args)
	}
	assert.Empty(t, s.calls, "nothing is sent")
}

// --app defaults to the project's: inside a project a quality command
// talks to the --env's node about the project's app.
func TestQualityAppDefaultsToTheProjects(t *testing.T) {
	t.Setenv("ARBOR_SERVER", "")
	t.Setenv("ARBOR_TOKEN", "")
	dir, _ := newProject(t, "hello")
	n := arbortest.New(t)
	addEnv(t, "test", n)
	n.PublishDir(dir)
	out, errOut, err := runArbor(t, "", "quality", "case", "list", "--env", "test", "--json")
	require.NoError(t, err, errOut)
	assert.JSONEq(t, `{"items":[]}`, strings.TrimSpace(out), "the project's app, hello, has no cases")
	out, errOut, err = runArbor(t, "", "quality", "experiment", "list", "--env", "test", "--json")
	require.NoError(t, err, errOut)
	assert.JSONEq(t, `{"items":[]}`, strings.TrimSpace(out))
}

const monitorAnswer = `{"app":"shop","id":"web-refunds","on":true,"filter":{"ingress":"web"},"sample":{"rate":0.25,"ceiling":40},"evals":["refunds"],"trigger":{"kind":"after","duration":"24h0m0s"}}`

// The monitor's commands are its routes: set creates it from its flags when
// it does not exist, else reads it and writes it back with the fields its
// flags give changed, pause and resume turn it, list and get read it, due
// and graded list its matches, rm deletes it.
func TestQualityMonitors(t *testing.T) {
	s := &evalServer{bodies: map[string]map[string]any{}}
	exists := false
	s.answer = func(method, path string) (int, string) {
		switch method + " " + path {
		case "GET " + evalPrefix + "/monitors/web-refunds":
			if !exists {
				return http.StatusNotFound, `{"code":"not_found.monitor","reason":"no monitor web-refunds"}`
			}
			return http.StatusOK, monitorAnswer
		case "PUT " + evalPrefix + "/monitors/web-refunds",
			"POST " + evalPrefix + "/monitors/web-refunds/on", "POST " + evalPrefix + "/monitors/web-refunds/off":
			return http.StatusOK, monitorAnswer
		case "GET " + evalPrefix + "/monitors?limit=1":
			return http.StatusOK, `{"items":[` + monitorAnswer + `],"next":"web-refunds"}`
		case "GET " + evalPrefix + "/monitors/web-refunds/due":
			return http.StatusOK, `{"items":[{"monitor":"web-refunds","eval":"refunds","version":1,"session":"s1","slice":{"from":5,"to":8},"status":"due","due_at":"2026-11-09T09:00:00Z","reason":"after 24h since the match at 2026-11-08T09:00:00Z"}]}`
		case "GET " + evalPrefix + "/monitors/web-refunds/graded":
			return http.StatusOK, `{"items":[{"monitor":"web-refunds","eval":"refunds","version":1,"session":"s1","slice":{"from":5,"to":8},"status":"graded","value":1,"cost_micros":30}]}`
		case "DELETE " + evalPrefix + "/monitors/web-refunds":
			return http.StatusNoContent, ``
		}
		return http.StatusNotFound, `{"code":"not_found","reason":"` + path + `"}`
	}
	cfg := s.start(t)
	put := "PUT " + evalPrefix + "/monitors/web-refunds"
	out, _, err := runEval(t, cfg, "monitor", "set", "web-refunds", "--app", "shop", "--evals", "refunds", "--trigger", "after:24h",
		"--sample", "0.25", "--ceiling", "40", "--ingress", "web", "--label", "tier=gold")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"evals": []any{"refunds"}, "trigger": map[string]any{"kind": "after", "duration": "24h"},
		"sample": map[string]any{"rate": 0.25, "ceiling": float64(40)}, "filter": map[string]any{"ingress": "web", "labels": map[string]any{"tier": "gold"}}}, s.bodies[put])
	assert.Contains(t, out, "monitor web-refunds  on  evals refunds  trigger after:24h  sample 0.25  ceiling 40/h  where ingress web")
	_, _, err = runEval(t, cfg, "monitor", "set", "web-refunds", "--app", "shop", "--evals", "refunds")
	assert.True(t, domain.HasCode(err, "req.invalid"), "a new monitor needs a trigger: %v", err)
	_, _, err = runEval(t, cfg, "monitor", "set", "web-refunds", "--app", "shop", "--evals", "refunds", "--trigger", "after")
	assert.True(t, domain.HasCode(err, "req.invalid"), "after takes a duration: %v", err)

	// an existing one: a merge, each flag given replacing its field (the brief's R2)
	exists = true

	_, _, err = runEval(t, cfg, "monitor", "set", "web-refunds", "--app", "shop", "--ceiling", "80")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"on": true, "evals": []any{"refunds"}, "trigger": map[string]any{"kind": "after", "duration": "24h0m0s"},
		"sample": map[string]any{"rate": 0.25, "ceiling": float64(80)}, "filter": map[string]any{"ingress": "web"}}, s.bodies[put], "the rest kept")
	_, _, err = runEval(t, cfg, "monitor", "set", "web-refunds", "--app", "shop")
	assert.True(t, domain.HasCode(err, "req.invalid"), "nothing to set: %v", err)
	_, _, err = runEval(t, cfg, "monitor", "set", "web-refunds", "--app", "shop", "--trigger", "quiet:2h", "--evals", "refunds,calm")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"kind": "quiet", "duration": "2h"}, s.bodies[put]["trigger"])
	assert.Equal(t, []any{"refunds", "calm"}, s.bodies[put]["evals"])

	out, _, err = runEval(t, cfg, "monitor", "pause", "web-refunds", "--app", "shop")
	require.NoError(t, err)
	assert.Contains(t, s.calls, "POST "+evalPrefix+"/monitors/web-refunds/off")
	_, _, err = runEval(t, cfg, "monitor", "resume", "web-refunds", "--app", "shop")
	require.NoError(t, err)
	assert.Contains(t, s.calls, "POST "+evalPrefix+"/monitors/web-refunds/on")
	out, _, err = runEval(t, cfg, "monitor", "list", "--app", "shop", "--limit", "1")
	require.NoError(t, err)
	assert.Contains(t, out, "more: --after web-refunds")
	out, _, err = runEval(t, cfg, "monitor", "due", "web-refunds", "--app", "shop")
	require.NoError(t, err)
	assert.Equal(t, "due  refunds v1  s1 5..8  due 2026-11-09T09:00:00Z  (after 24h since the match at 2026-11-08T09:00:00Z)\n", out)
	out, _, err = runEval(t, cfg, "monitor", "graded", "web-refunds", "--app", "shop")
	require.NoError(t, err)
	assert.Equal(t, "graded  refunds v1  s1 5..8  1.000  $0.000030\n", out)
	out, _, err = runEval(t, cfg, "monitor", "rm", "web-refunds", "--app", "shop", "--yes")
	require.NoError(t, err)
	assert.Equal(t, "deleted monitor web-refunds\n", out)
}

const hitsAnswer = `{"items":[{"eval":"refunds","version":1,"session":"s9","revision":3,"ingress":"web","open":false,"slice":{"from":14,"to":20},"preview":"refunded"}],"next":"s9/14"}`

// Finding matches from the shell: eval matches asks the route with its
// bounds, gather run runs an experiment's gather, skip remembers a hit,
// case keep --from keeps one, case add makes a case of a session.
func TestQualityFindingMatches(t *testing.T) {
	s := &evalServer{bodies: map[string]map[string]any{}}
	s.answer = func(method, path string) (int, string) {
		switch method + " " + path {
		case "POST " + evalPrefix + "/evals/refunds/matches", "POST " + evalPrefix + "/experiments/x1/gather/run":
			return http.StatusOK, hitsAnswer
		case "POST " + evalPrefix + "/experiments/x1/gather/skip":
			return http.StatusOK, `{"id":"x1"}`
		case "POST " + evalPrefix + "/cases":
			return http.StatusCreated, caseAnswer
		}
		return http.StatusNotFound, `{"code":"not_found","reason":"` + path + `"}`
	}
	cfg := s.start(t)
	out, _, err := runEval(t, cfg, "eval", "matches", "refunds", "--app", "shop", "--since", "2026-11-01T00:00:00Z", "--ingress", "web", "--closed", "--label", "tier=gold", "--limit", "1")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"window": map[string]any{"since": "2026-11-01T00:00:00Z"}, "revision": float64(0), "ingress": "web", "partition": "",
		"open": false, "labels": map[string]any{"tier": "gold"}, "limit": float64(1), "after": ""}, s.bodies["POST "+evalPrefix+"/evals/refunds/matches"])
	assert.Equal(t, "s9/14  s9 14..20  r3  closed  via web  \"refunded\"\nmore: --after s9/14\n", out)
	_, _, err = runEval(t, cfg, "eval", "matches", "refunds", "--app", "shop", "--since", "yesterday")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	out, _, err = runEval(t, cfg, "experiment", "gather", "run", "x1", "--app", "shop")
	require.NoError(t, err)
	assert.Contains(t, out, "s9/14  s9 14..20")
	out, _, err = runEval(t, cfg, "experiment", "skip", "x1", "s9/14", "--app", "shop")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"session": "s9", "from": float64(14)}, s.bodies["POST "+evalPrefix+"/experiments/x1/gather/skip"])
	assert.Equal(t, "skipped s9/14 on experiment x1\n", out)
	_, _, err = runEval(t, cfg, "experiment", "skip", "x1", "s9", "--app", "shop")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	_, _, err = runEval(t, cfg, "case", "keep", "--from", "s9", "--slice", "14:20", "--eval", "refunds", "--into", "experiment:x1", "--app", "shop")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"experiment": "x1", "hit": map[string]any{"eval": "refunds", "session": "s9", "from": float64(14)}}, s.bodies["POST "+evalPrefix+"/cases"])
	_, _, err = runEval(t, cfg, "case", "keep", "--from", "s9", "--slice", "14:20", "--into", "benchmark:refunds", "--app", "shop")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"benchmark": "refunds", "hit": map[string]any{"session": "s9", "from": float64(14), "to": float64(20)}}, s.bodies["POST "+evalPrefix+"/cases"])
	_, _, err = runEval(t, cfg, "case", "keep", "--from", "s9", "--slice", "20:14", "--into", "benchmark:refunds", "--app", "shop")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, _, err = runEval(t, cfg, "case", "keep", "--from", "s9", "--slice", "14:20", "--into", "suite:x", "--app", "shop")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	_, _, err = runEval(t, cfg, "case", "add", "--session", "s9", "--at", "12", "--into", "benchmark:refunds", "--name", "asked twice", "--until", "reply", "--app", "shop")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"benchmark": "refunds", "name": "asked twice", "origin": map[string]any{"session": "s9", "at": float64(12)},
		"until": map[string]any{"kind": "reply"}}, s.bodies["POST "+evalPrefix+"/cases"])
	_, _, err = runEval(t, cfg, "case", "add", "--session", "s9", "--slice", "14:20", "--into", "experiment:x1", "--app", "shop")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"experiment": "x1", "name": "from s9", "hit": map[string]any{"session": "s9", "from": float64(14), "to": float64(20)}}, s.bodies["POST "+evalPrefix+"/cases"])
}
