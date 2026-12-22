package arbor_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/check"
)

// putEval writes app's eval of front's turns with checks.
func putEval(t *testing.T, n *arbortest.Node, app string, ops arbortest.Caller, name string, checks ...any) {
	t.Helper()
	code, e := qualityCall(t, n, app, http.MethodPut, "/evals/"+name, ops.Token, map[string]any{
		"matcher": map[string]any{"when": map[string]any{"message_arrived": map[string]any{"kind": "user_msg", "root": "front"}}}, "checks": checks})
	require.Equal(t, http.StatusOK, code, "%v", e)
}

// gradeIn is a replay's grade of eval.
func gradeIn(t *testing.T, res quality.Replay, eval string) quality.Grade {
	t.Helper()
	for _, g := range res.Grades {
		if g.Eval == eval {
			return g
		}
	}
	t.Fatalf("no grade of %s in %+v", eval, res)
	return quality.Grade{}
}

// A chaos run end to end (docs/2026-10-21-design-eval.md §10 "Chaos"): on a --dev
// node, a case whose intercepts are the experiment (its replay's step
// commits refused every 3rd, until its reply: the model's recorded answer
// once it has gone out, which the resumed turn sends in a later step), an
// eval whose checks say what must still hold (the actor recovered, nothing
// was sent twice, the reply came, the cost stayed under a cap) and one
// saying the actor never faulted: the run is done, the first eval's grade
// 1 (every check passed), the second's 0, the cell never failed. The probe
// takes the same row from arbor quality's flags (--intercept
// kernel:commit=fault,every:3) and is graded the same way.
func TestAChaosRunEndToEnd(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }))
	chaos := []any{map[string]any{"cutpoint": "kernel:commit", "mode": "fault", "every": 3}}
	putEval(t, n, app, ops, "recovers",
		map[string]any{"slot": "recovered"},
		map[string]any{"slot": "sent", "once": true},
		map[string]any{"slot": "sent", "kind": "reply", "match": "ships"},
		map[string]any{"slot": "meter", "counter": "cost_micros", "max": 1000000})
	putEval(t, n, app, ops, "never-faulted", map[string]any{"slot": "recovered", "not": true, "name": "never faulted"})
	qualityCase(t, n, app, ops, map[string]any{"name": "a commit refused", "origin": map[string]any{"session": sid, "at": at},
		"until": map[string]any{"kind": "reply"}, "intercepts": chaos})
	// asserted the retry at once (K-40: a repeated crash waits its backoff)
	var run map[string]any
	var results []quality.Replay
	n.WhileAdvancing(func() { run, results = benchRun(t, n, app, ops, nil) })
	require.Equal(t, "done", run["status"], "%v", run)
	require.Len(t, results, 1)
	res := results[0]
	assert.Equal(t, quality.ReplayDone, res.State, "%+v", res)
	assert.False(t, res.Failed, "%+v", res)
	assert.Equal(t, quality.UntilMet, res.Until, "%+v", res)
	g := gradeIn(t, res, "recovers")
	require.Len(t, g.Checks, 4)
	for _, v := range g.Checks {
		assert.Equal(t, check.Pass, v.Status, "%s: %s", v.Name, v.Reason)
	}
	assert.Equal(t, check.SlotRecovered, g.Checks[0].Slot)
	assert.Positive(t, g.Checks[0].Step, "judged on the final step after the fault")
	assert.Equal(t, 1.0, *g.Value)
	never := gradeIn(t, res, "never-faulted")
	require.Len(t, never.Checks, 1)
	assert.Equal(t, check.Fail, never.Checks[0].Status, "the commit fault is on the record: %+v", never.Checks)
	assert.Equal(t, "never faulted", never.Checks[0].Name)
	assert.Equal(t, 0.0, *never.Value)
	assert.Empty(t, arbortest.ReplaysOf(t, n, run["id"].(string)), "the replays are purged, their rows with them")

	// the probe, from arbor quality's flags
	root := cli.NewRoot()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"--server", n.URL(), "--token", ops.Token, "quality", "probe", "add", "--app", app, "--session", sid, "--at", jsonNumber(at),
		"--until", "rest", "--intercept", "kernel:commit=fault,every:3", "--json"})
	// asserted the retry at once (K-40: a repeated crash waits its backoff)
	n.WhileAdvancing(func() { require.NoError(t, root.ExecuteContext(n.Ctx), out.String()) })
	var probe struct {
		Replay quality.Replay `json:"replay"`
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &probe), out.String())
	assert.Equal(t, 1.0, *gradeIn(t, probe.Replay, "recovers").Value, out.String())

	// off --dev the case's row is refused at the replay: the cell cannot run
	plain, papp, psid, pat, pops := qualityNode(t)
	qualityCase(t, plain, papp, pops, map[string]any{"name": "chaos off --dev", "origin": map[string]any{"session": psid, "at": pat}, "intercepts": chaos})
	_, presults := benchRun(t, plain, papp, pops, nil)
	require.Len(t, presults, 1)
	assert.True(t, presults[0].Failed, "%+v", presults[0])
	assert.Contains(t, presults[0].EndReason, "--dev", "%+v", presults[0])
}

// A reply until on a chaos replay whose reply's own step is refused (the
// actor's 5th commit: the turn's final step, after the step that records
// the model's answer): the turn resumes in its next epoch and sends the
// reply its crashed epoch journaled, and the run waits for it, so the
// reply is sent and graded.
func TestAReplyUntilWaitsOutARefusedReply(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }))
	putEval(t, n, app, ops, "replies",
		map[string]any{"slot": "sent", "kind": "reply", "match": "ships"},
		map[string]any{"slot": "recovered"})
	qualityCase(t, n, app, ops, map[string]any{"name": "the reply refused", "origin": map[string]any{"session": sid, "at": at},
		"until":      map[string]any{"kind": "reply"},
		"intercepts": []any{map[string]any{"cutpoint": "kernel:commit", "mode": "fault", "after": 4, "every": 5}}})
	run, results := benchRun(t, n, app, ops, map[string]any{"keep": true})
	require.Equal(t, "done", run["status"], "%v", run)
	require.Len(t, results, 1)
	res := results[0]
	assert.Equal(t, quality.UntilMet, res.Until, "%+v", res)
	g := gradeIn(t, res, "replies")
	require.Len(t, g.Checks, 2)
	for _, v := range g.Checks {
		assert.Equal(t, check.Pass, v.Status, "%s: %s", v.Name, v.Reason)
	}
	said, _ := saidIn(replaySide(t, n, res))
	assert.Contains(t, said, "Your order A1 ships Monday.")
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
