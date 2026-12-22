package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

const evalAnswer = `{"app":"shop","name":"says-when","version":2,"note":"front says when","matcher":{"when":{"actor_ran":{"definition":"front"}}},
	"checks":[{"slot":"recorded","call":"lookup"}],"judge":{"rubric":"Says when.","score":"ships"},"rule":"default","created_at":"2026-11-08T09:00:00Z"}`

const gradeAnswer = `{"app":"shop","eval":"says-when","version":2,"session":"s1","slice":{"from":5,"to":13,"fork":4,"actors":["c"]},
	"checks":[{"name":"recorded lookup","slot":"recorded","status":"pass","step":1,"reason":"step 1 of c"}],
	"judge":{"agent":"grader","app":"arbor-quality","scores":{"ships":0.8,"tone":0.5},"reason":"it says when","cost_micros":30},
	"value":0.8,"measures":{"tone":0.5},"cost_micros":30,"revision":3,"matched_at":"2026-11-08T09:00:00Z","at":"2026-11-08T09:01:00Z"}`

// `arbor quality eval set|list|get|rm` are the eval's routes (docs/2026-11-08-design-eval-v2.md
// §6): set creates the eval as its flags say when it does not exist (the
// matcher a JSON object or @file, required then; each --check; a judge when
// --rubric, --judge or --score names one) and prints the version; list a
// row per eval; get the eval; rm deletes it.
func TestEvalSetListGetRm(t *testing.T) {
	s := &evalServer{bodies: map[string]map[string]any{}}
	exists := false
	s.answer = func(method, path string) (int, string) {
		switch method + " " + path {
		case "GET " + evalPrefix + "/evals/says-when":
			if !exists {
				return http.StatusNotFound, `{"code":"not_found.eval","reason":"no eval says-when"}`
			}
			return http.StatusOK, evalAnswer
		case "PUT " + evalPrefix + "/evals/says-when", "GET " + evalPrefix + "/evals/says-when?version=1":
			return http.StatusOK, evalAnswer
		case "GET " + evalPrefix + "/evals":
			return http.StatusOK, `{"items":[` + evalAnswer + `]}`
		case "DELETE " + evalPrefix + "/evals/says-when":
			return http.StatusNoContent, ``
		}
		return http.StatusNotFound, `{"code":"not_found","reason":"` + path + `"}`
	}
	cfg := s.start(t)
	matcher := filepath.Join(t.TempDir(), "m.json")
	require.NoError(t, os.WriteFile(matcher, []byte(`{"when":{"actor_ran":{"definition":"front"}}}`), 0o600))

	out, _, err := runEval(t, cfg, "eval", "set", "says-when", "--app", "shop", "--matcher", "@"+matcher, "--check", `{"slot":"recorded","call":"lookup"}`,
		"--rubric", "Says when.", "--score", "ships", "--note", "front says when")
	require.NoError(t, err)
	assert.Equal(t, "eval says-when version 2\n", out)
	assert.Equal(t, map[string]any{"note": "front says when", "matcher": map[string]any{"when": map[string]any{"actor_ran": map[string]any{"definition": "front"}}},
		"checks": []any{map[string]any{"slot": "recorded", "call": "lookup"}}, "judge": map[string]any{"rubric": "Says when.", "score": "ships"}},
		s.bodies["PUT "+evalPrefix+"/evals/says-when"], "a new eval: the flags alone")

	_, _, err = runEval(t, cfg, "eval", "set", "says-when", "--app", "shop", "--matcher", `{"when":{"cap_fired":{}}}`, "--judge", "own")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"agent": "own"}, s.bodies["PUT "+evalPrefix+"/evals/says-when"]["judge"], "an app's own judge")
	_, _, err = runEval(t, cfg, "eval", "set", "says-when", "--app", "shop", "--matcher", `{"when":{"tool_called":{}}}`)
	assert.True(t, domain.HasCode(err, "req.invalid.matcher"), "the matcher is checked before anything is sent: %v", err)
	_, _, err = runEval(t, cfg, "eval", "set", "says-when", "--app", "shop")
	assert.True(t, domain.HasCode(err, "req.invalid"), "a new eval needs a matcher: %v", err)

	exists = true
	out, _, err = runEval(t, cfg, "eval", "list", "--app", "shop")
	require.NoError(t, err)
	assert.Regexp(t, `says-when\s+2\s+grader \(ships\)\s+1\s+front says when`, out)
	out, _, err = runEval(t, cfg, "eval", "get", "says-when", "--app", "shop", "--version", "1")
	require.NoError(t, err)
	assert.Contains(t, out, "eval says-when version 2")
	assert.Contains(t, out, `"actor_ran"`, "the matcher")
	out, _, err = runEval(t, cfg, "eval", "get", "says-when", "--app", "shop", "--json")
	require.NoError(t, err)
	assert.Contains(t, out, `"version": 2`)
	out, _, err = runEval(t, cfg, "eval", "rm", "says-when", "--app", "shop", "--yes")
	require.NoError(t, err)
	assert.Equal(t, "eval says-when deleted\n", out)
}

// A set of an eval that exists is a merge (the brief's R2): it reads the
// latest version and writes back every field its flags leave out (the
// matcher, the checks, the note, the rule and the judge's other fields), so a
// flag left out never clears one.
func TestEvalSetKeepsWhatItsFlagsLeaveOut(t *testing.T) {
	s := &evalServer{bodies: map[string]map[string]any{}}
	const stored = `{"app":"shop","name":"says-when","version":2,"note":"front says when","matcher":{"when":{"actor_ran":{"definition":"front"}}},
	"checks":[{"slot":"recorded","call":"lookup"}],"judge":{"rubric":"Says when.","score":"ships"},"rule":"default","threshold":0.9,"readable_n":12}`
	s.answer = func(method, path string) (int, string) {
		return http.StatusOK, stored
	}
	cfg := s.start(t)
	put := "PUT " + evalPrefix + "/evals/says-when"

	_, _, err := runEval(t, cfg, "eval", "set", "says-when", "--app", "shop", "--judge", "own")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"note": "front says when", "matcher": map[string]any{"when": map[string]any{"actor_ran": map[string]any{"definition": "front"}}},
		"checks": []any{map[string]any{"slot": "recorded", "call": "lookup"}}, "judge": map[string]any{"agent": "own", "rubric": "Says when.", "score": "ships"},
		"rule": "default", "threshold": 0.9, "readable_n": float64(12)}, s.bodies[put], "--judge changes the judge's agent alone")

	_, _, err = runEval(t, cfg, "eval", "set", "says-when", "--app", "shop", "--note", "", "--check", `{"slot":"sent","kind":"reply"}`)
	require.NoError(t, err)
	assert.Equal(t, "", s.bodies[put]["note"], "a flag given, even empty, replaces its field")
	assert.Equal(t, []any{map[string]any{"slot": "sent", "kind": "reply"}}, s.bodies[put]["checks"], "the checks given replace the eval's")
	assert.Equal(t, map[string]any{"rubric": "Says when.", "score": "ships"}, s.bodies[put]["judge"], "the judge kept")
	assert.Equal(t, map[string]any{"when": map[string]any{"actor_ran": map[string]any{"definition": "front"}}}, s.bodies[put]["matcher"], "the matcher kept")
}

// `arbor quality eval grade` grades a session now (POST …/grades) and prints
// its grades; `arbor quality eval grades` lists them with the aggregate
// (GET …/grades?eval=), paged.
func TestEvalGradeAndGrades(t *testing.T) {
	s := &evalServer{bodies: map[string]map[string]any{}}
	s.answer = func(method, path string) (int, string) {
		switch method + " " + path {
		case "POST " + evalPrefix + "/grades":
			return http.StatusOK, `{"items":[` + gradeAnswer + `]}`
		case "GET " + evalPrefix + "/grades?by=source&eval=says-when&limit=1":
			return http.StatusOK, `{"items":[],"aggregate":[{"source":"run:experiment","count":2,"mean":0.5,"cost_micros":10}]}`
		case "GET " + evalPrefix + "/grades?by=arm&eval=says-when&limit=1&session=s1":
			return http.StatusOK, `{"items":[` + gradeAnswer + `],"next":"abc","aggregate":[{"arm":"v1","count":4,"mean":0.625,"cost_micros":120,"measures":{"tone":{"count":4,"mean":0.5}}}]}`
		}
		return http.StatusNotFound, `{"code":"not_found","reason":"` + path + `"}`
	}
	cfg := s.start(t)
	out, _, err := runEval(t, cfg, "eval", "grade", "says-when", "--app", "shop", "--session", "s1")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"eval": "says-when", "session": "s1"}, s.bodies["POST "+evalPrefix+"/grades"])
	assert.Contains(t, out, "s1 5..13 of c  0.80  tone 0.50  $0.000030")
	assert.Contains(t, out, "  pass  recorded lookup  step 1 of c")
	assert.Contains(t, out, "  grader: it says when")

	out, _, err = runEval(t, cfg, "eval", "grades", "says-when", "--app", "shop", "--session", "s1", "--by", "arm", "--limit", "1")
	require.NoError(t, err)
	assert.Regexp(t, `v1\s+4\s+0\.625\s+0\s+\$0\.000120\s+tone 0\.50`, out)
	assert.Contains(t, out, "s1 5..13 of c")
	assert.Contains(t, out, "more: --after abc")
	out, _, err = runEval(t, cfg, "eval", "grades", "says-when", "--app", "shop", "--session", "s1", "--by", "arm", "--limit", "1", "--json")
	require.NoError(t, err)
	assert.Contains(t, out, `"next": "abc"`)
	out, _, err = runEval(t, cfg, "eval", "grades", "says-when", "--app", "shop", "--by", "source", "--limit", "1")
	require.NoError(t, err)
	assert.Regexp(t, `run:experiment\s+2\s+0\.500`, out, "by the component that graded")
}
