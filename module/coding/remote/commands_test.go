package remote_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/workspace/engine"
)

func TestShellFinishedIsTheEnginesResultAndFact(t *testing.T) {
	d := script(t, "shell_exited")
	r, err := do(t, d, "shell", map[string]any{"command": "echo hello", "cwd": "src", "timeout": 1.5})
	require.NoError(t, err)
	assert.JSONEq(t, `{"command":"echo hello","cwd":"src","timeout":2}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "hello\n[exit code 0]\n", res["text"])
	assert.Equal(t, "hello\n", res["output"])
	assert.Equal(t, "0", num(res["exit"]))
	assert.Equal(t, "6", num(res["chars"]))
	assert.Equal(t, "src", res["cwd"])
	assert.NotContains(t, res, "output_ref")
	assert.Equal(t, engine.FactExec, r.Fact.Kind)
	f := body(t, r.Fact)
	assert.Equal(t, "echo hello", f["command"])
	assert.Equal(t, "0", num(f["exit"]))
	assert.Equal(t, "hello\n", f["tail"])
}

func TestShellFailureKeepsItsExitCode(t *testing.T) {
	r, err := do(t, script(t, "shell_failed"), "shell", map[string]any{"command": "cat nope"})
	require.NoError(t, err)
	res := result(t, r)
	assert.Equal(t, "2", num(res["exit"]))
	assert.Equal(t, ".", res["cwd"])
	assert.Equal(t, "2", num(body(t, r.Fact)["exit"]))
}

func TestShellOutputThatWasCutPointsAtTheProcessItIsKeptAs(t *testing.T) {
	r, err := do(t, script(t, "shell_cut"), "shell", map[string]any{"command": "make"})
	require.NoError(t, err)
	res := result(t, r)
	assert.Equal(t, "p3", res["output_ref"])
	contains(t, res["text"], "[the whole output (123456 characters) is kept as p3]")
	assert.Equal(t, "p3", body(t, r.Fact)["output_ref"])
}

func TestShellThatOutlastsTheCallBoundIsAProcessThatRunsOn(t *testing.T) {
	r, err := do(t, script(t, "shell_running"), "shell", map[string]any{"command": "make"})
	require.NoError(t, err)
	res := result(t, r)
	assert.Equal(t, "p4", res["process"])
	assert.Equal(t, true, res["timed_out"])
	assert.Equal(t, "building...\nstep 1\n", res["output"])
	contains(t, res["text"], "it is now background process p4", `{action: "wait", id: "p4", until: "exit"}`)
	assert.Equal(t, engine.FactProcess, r.Fact.Kind)
	var views struct{ Processes []engine.ProcessView }
	require.NoError(t, jsonUnmarshal(r.Fact.Body, &views))
	require.Len(t, views.Processes, 1)
	assert.Equal(t, "p4", views.Processes[0].ID)
	assert.Equal(t, "make", views.Processes[0].Command)
	assert.Equal(t, "running", views.Processes[0].State)
}

func TestShellInTheBackgroundAnswersItsProcessAndFirstOutput(t *testing.T) {
	d := script(t, "shell_background")
	r, err := do(t, d, "shell", map[string]any{"command": "npm run dev", "background": true,
		"watch": []map[string]any{{"name": "ready", "pattern": "ready in"}}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"command":"npm run dev","background":true,"watch":[{"name":"ready","pattern":"ready in"}]}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "p5", res["process"])
	assert.Equal(t, "listening soon\n", res["output"])
	contains(t, res["text"], "started process p5 (npm run dev); it runs on", "its first output:\nlistening soon")
	assert.NotContains(t, res, "timed_out")
}

func TestAShellKilledAtItsTimeoutSaysSo(t *testing.T) {
	r, err := do(t, script(t, "shell_timeout_killed"), "shell", map[string]any{"command": "sleep 99", "timeout": 5})
	require.NoError(t, err)
	res := result(t, r)
	assert.Equal(t, true, res["timed_out"])
	contains(t, res["text"], "[timed out")
	assert.Equal(t, true, body(t, r.Fact)["timed_out"])
}

func TestShellSaysTheHostsTheProxyRefused(t *testing.T) {
	r, err := do(t, script(t, "shell_refused_hosts"), "shell", map[string]any{"command": "curl example.com"})
	require.NoError(t, err)
	res := result(t, r)
	assert.Equal(t, []any{"example.com:443 (not a host this workspace reaches)"}, res["network_refused"])
	contains(t, res["text"], "[the proxy refused: example.com:443")
}

func TestShellRefusalsKeepTheirCodesAndAreNeverRetriedByTheClient(t *testing.T) {
	for name, code := range map[string]string{"shell_output_flood": "limit.output", "shell_needs_approval": remote.CodeHostHolds, "shell_too_many": "limit.processes"} {
		d := script(t, name)
		_, err := do(t, d, "shell", map[string]any{"command": "x"})
		e := requireCode(t, err, code, false)
		assert.NotEmpty(t, detail(e, "next"), name)
		assert.Len(t, d.Calls, 1, name)
	}
	d := script(t)
	_, err := do(t, d, "shell", map[string]any{"command": " "})
	requireCode(t, err, "req.invalid", false)
	assert.Empty(t, d.Calls)
}

// A host that holds a command for an approval of its own is at fault: nobody on a host can answer it, and the
// agent reads that, not a request for an approval that never comes.
func TestACommandTheHostHoldsIsAFaultOfTheHostNotAnApprovalToAsk(t *testing.T) {
	d := script(t, "shell_needs_approval")
	_, err := do(t, d, "shell", map[string]any{"command": "x"})
	e := requireCode(t, err, remote.CodeHostHolds, false)
	assert.Contains(t, e.Reason, "held_commands: run")
	assert.Contains(t, e.Reason, "was not run")
}

func TestAnApprovedCommandIsNotTheClientsToJudge(t *testing.T) {
	// the caller judged the command: its approval key is not sent, and a
	// command the host itself holds is the host's refusal
	d := script(t, "shell_exited")
	_, err := doWith(t, d, remote.Request{Call: engine.Call{ID: "c1", Approved: "key"}, Op: "shell", Args: asJSON(map[string]any{"command": "rm -rf x"})})
	require.NoError(t, err)
	assert.JSONEq(t, `{"command":"rm -rf x"}`, d.argsOf(0))
	assert.NotContains(t, string(d.Calls[0].Args), "key")
	assert.NotContains(t, string(d.Calls[0].Meta[remote.MetaCall]), "key")
}

func TestProcessListIsTheEnginesViews(t *testing.T) {
	d := script(t, "process_list_1", "process_list_2")
	r, err := do(t, d, "process", map[string]any{"action": "list"})
	require.NoError(t, err)
	d.done()
	assert.JSONEq(t, `{"ended":true}`, d.argsOf(0))
	assert.JSONEq(t, `{"ended":true,"cursor":"pl1"}`, d.argsOf(1))
	require.Len(t, r.State.Processes, 3)
	assert.Equal(t, engine.ProcessView{ID: "p2", Command: "npm run dev", State: "running", Ports: []int{5173}, StartedAt: "2026-12-16T10:00:00Z"}, r.State.Processes[0])
	require.NotNil(t, r.State.Processes[1].Exit)
	assert.Equal(t, 0, *r.State.Processes[1].Exit)
	assert.Equal(t, "killed by request", r.State.Processes[2].Reason)
	text := result(t, r)["text"].(string)
	contains(t, text, "p2 running: npm run dev (listening on 5173) started 2026-12-16T10:00:00Z", "p1 exited: echo hi (exit code 0)")
}

func TestProcessListWithNoneSaysSo(t *testing.T) {
	r, err := do(t, script(t, "process_list_empty"), "process", nil) // the action defaults to list
	require.NoError(t, err)
	assert.Equal(t, "no background processes", result(t, r)["text"])
	assert.Equal(t, []any{}, result(t, r)["processes"])
}

func TestProcessOutputPagesByLineWhateverTheHostsBytesAre(t *testing.T) {
	// no offset: the last lines (default 100)
	d := script(t, "process_output_ok")
	r, err := do(t, d, "process", map[string]any{"action": "output", "id": "p3"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"process":"p3","limit":30000}`, d.argsOf(0), "the host is asked for its own tail, in bytes")
	res := result(t, r)
	assert.Equal(t, "process p3 (exited), lines 1-3 of 3:\n1: line one\n2: line two\n3: line three\n", res["text"])
	assert.Equal(t, "3", num(res["lines"]))
	assert.Equal(t, "1", num(res["from"]))
	assert.Equal(t, "3", num(res["to"]))
	assert.Equal(t, "exited", res["state"])

	// limit is lines: the last two
	r, err = do(t, script(t, "process_output_ok"), "process", map[string]any{"action": "output", "id": "p3", "limit": 2})
	require.NoError(t, err)
	assert.Equal(t, "process p3 (exited), lines 2-3 of 3:\n2: line two\n3: line three\n", result(t, r)["text"])

	// offset is a line (1-based), and what follows is said
	r, err = do(t, script(t, "process_output_ok"), "process", map[string]any{"action": "output", "id": "p3", "offset": 2, "limit": 1})
	require.NoError(t, err)
	assert.Equal(t, "process p3 (exited), lines 2-2 of 3:\n2: line two\n[showing lines 2-2; continue with offset=3]\n", result(t, r)["text"])

	// a range that ends early stops reading early: the second page is never asked for
	d = script(t, "process_output_page_1")
	r, err = do(t, d, "process", map[string]any{"action": "output", "id": "p3", "offset": 1, "limit": 1})
	require.NoError(t, err)
	d.done()
	contains(t, result(t, r)["text"], "lines 1-1:\n1: one\n[showing lines 1-1; continue with offset=2]")
	assert.NotContains(t, result(t, r), "lines")

	r, err = do(t, script(t, "process_output_empty"), "process", map[string]any{"action": "output", "id": "p9"})
	require.NoError(t, err)
	assert.Equal(t, "process p9 (running) has printed nothing", result(t, r)["text"])

	r, err = do(t, script(t, "process_output_dropped"), "process", map[string]any{"action": "output", "id": "p9"})
	require.NoError(t, err)
	contains(t, result(t, r)["text"], "[the first 100 bytes of the output are no longer kept]")

	_, err = do(t, script(t, "process_not_found"), "process", map[string]any{"action": "output", "id": "p99"})
	requireCode(t, err, "not_found.process", false)
	d = script(t)
	_, err = do(t, d, "process", map[string]any{"action": "output"})
	requireCode(t, err, "req.invalid", false)
	assert.Empty(t, d.Calls)
}

// What is read of one output is bounded: a range that needs more than the bound
// is refused with the way on, and a range that ends sooner is still read.
func TestProcessOutputIsBoundedAndSaysHowToNarrow(t *testing.T) {
	page := strings.Repeat("x\n", 15000) // 30,000 bytes
	pages := 0
	host := funcDaemon(func(_ context.Context, tool string, args json.RawMessage, _ map[string]json.RawMessage) (remote.Result, error) {
		require.Equal(t, "process_output", tool)
		var a struct{ Offset int64 }
		require.NoError(t, json.Unmarshal(args, &a))
		pages++
		out := map[string]any{"process": "p1", "state": "running", "offset": a.Offset, "output": page, "next_offset": a.Offset + 30000,
			"total_bytes": 1 << 40, "dropped_bytes": 0, "cut": true}
		raw, _ := json.Marshal(out)
		return remote.Result{Structured: raw, Text: string(raw)}, nil
	})
	var err error
	r, err := doWith(t, host, remote.Request{Call: engine.Call{ID: "c"}, Op: "process", Args: asJSON(map[string]any{"action": "output", "id": "p1", "offset": 20000, "limit": 3})})
	require.NoError(t, err)
	assert.Equal(t, 2, pages, "the lines asked for are in the second page")
	contains(t, result(t, r)["text"], "20000: x\n20001: x\n20002: x\n")

	_, err = doWith(t, host, remote.Request{Call: engine.Call{ID: "c"}, Op: "process", Args: asJSON(map[string]any{"action": "output", "id": "p1", "offset": 900000, "limit": 3})})
	requireCode(t, err, remote.CodeOutputScan, false)
}

func TestProcessKillAnswersWhatBecameOfIt(t *testing.T) {
	d := script(t, "kill_ok")
	r, err := do(t, d, "process", map[string]any{"action": "kill", "id": "p2"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"process":"p2"}`, d.argsOf(0))
	assert.Equal(t, "killed process p2", result(t, r)["text"])
	assert.Equal(t, engine.FactProcess, r.Fact.Kind)

	r, err = do(t, script(t, "kill_ended"), "process", map[string]any{"action": "kill", "id": "p1"})
	require.NoError(t, err)
	assert.Equal(t, "process p1 is exited already", result(t, r)["text"])
}

// A wait answers at once from the process as it is and never calls the host's
// process_wait, which blocks inside the call up to the host's bound.
func TestProcessWaitAnswersAtOnceFromTheProcessAsItIs(t *testing.T) {
	cases := []struct {
		name   string
		steps  []string
		args   map[string]any
		text   string
		fields map[string]any
	}{
		{"listening", []string{"process_list_1"}, map[string]any{"id": "p2", "until": "listening"},
			"process p2 is listening on port 5173 (http://localhost:5173)", map[string]any{"state": "running"}},
		{"running, not yet ended", []string{"process_list_1"}, map[string]any{"id": "p2", "until": "exit"},
			"process p2 is running and is not yet ended", map[string]any{"waiting": true}},
		{"ended", []string{"process_list_1", "process_output_ok"}, map[string]any{"id": "p1", "until": "exit"},
			"process p1 exited with exit code 0; its output is kept (27 bytes)", map[string]any{"exit": "0", "output_bytes": "27"}},
		{"ended before listening", []string{"process_list_1", "process_output_empty"}, map[string]any{"id": "p1", "until": "listening"},
			"process p1 exited with exit code 0, before it was listening", map[string]any{"exit": "0"}},
		{"lost", []string{"process_list_lost", "process_output_empty"}, map[string]any{"id": "p1", "until": "exit"},
			"process p1 was lost (found gone when the workspace's engine started)", map[string]any{"reason": "found gone when the workspace's engine started"}},
	}
	for _, c := range cases {
		d := script(t, c.steps...)
		args := map[string]any{"action": "wait"}
		for k, v := range c.args {
			args[k] = v
		}
		r, err := do(t, d, "process", args)
		require.NoError(t, err, c.name)
		for _, call := range d.Calls {
			assert.NotEqual(t, "process_wait", call.Tool, c.name)
		}
		res := result(t, r)
		assert.Equal(t, c.text, res["text"], c.name)
		for k, v := range c.fields {
			if sv, ok := v.(string); ok {
				assert.Equal(t, sv, num(res[k]), c.name+" "+k)
			} else {
				assert.Equal(t, v, res[k], c.name+" "+k)
			}
		}
	}
	_, err := do(t, script(t, "process_list_empty"), "process", map[string]any{"action": "wait", "id": "p9", "until": "exit"})
	requireCode(t, err, "not_found.process", false)
}

func TestAWaitOnAPatternChecksTheOutputFromTheCursorAndNeverBlocks(t *testing.T) {
	d := script(t, "output_ready")
	r, err := do(t, d, "process", map[string]any{"action": "wait", "id": "p2", "until": "output", "pattern": "ready in", "offset": 12})
	require.NoError(t, err)
	assert.JSONEq(t, `{"process":"p2","offset":12,"limit":30000}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "ready in 300ms", res["line"])
	assert.Equal(t, "20", num(res["offset"]), "the byte the line begins at")
	assert.Equal(t, "process p2 printed: ready in 300ms", res["text"])

	r, err = do(t, script(t, "output_partial"), "process", map[string]any{"action": "wait", "id": "p2", "until": "output", "pattern": "ready in"})
	require.NoError(t, err)
	assert.Equal(t, true, result(t, r)["waiting"])
	contains(t, result(t, r)["text"], "is running and is not yet printing a match")

	_, err = do(t, script(t), "process", map[string]any{"action": "wait", "id": "p2", "until": "output"})
	requireCode(t, err, "req.invalid", false)
	_, err = do(t, script(t), "process", map[string]any{"action": "wait", "id": "p2", "until": "output", "pattern": "("})
	requireCode(t, err, "req.invalid", false)
}

// CheckOutput is the one-shot check the module's polling calls: a match with
// the new cursor, or not yet with the cursor after the last whole line.
func TestCheckOutputIsTheOneShotCheckOfAPattern(t *testing.T) {
	c := remote.New(script(t, "output_ready"))
	chk, err := c.CheckOutput(context.Background(), "p2", "ready", 12)
	require.NoError(t, err)
	assert.True(t, chk.Matched)
	assert.Equal(t, "ready in 300ms", chk.Line)
	assert.Equal(t, int64(20), chk.LineOffset)
	assert.Equal(t, int64(35), chk.Cursor, "after the matched line")
	assert.Equal(t, "running", chk.State)

	c = remote.New(script(t, "output_partial"))
	chk, err = c.CheckOutput(context.Background(), "p2", "ready in", 12)
	require.NoError(t, err)
	assert.False(t, chk.Matched)
	assert.Equal(t, int64(20), chk.Cursor, "after the last whole line: the line under way is looked at again")

	c = remote.New(script(t, "output_ended"))
	chk, err = c.CheckOutput(context.Background(), "p2", "ready", 12)
	require.NoError(t, err)
	assert.False(t, chk.Matched)
	assert.Equal(t, "exited", chk.State)
	require.NotNil(t, chk.Exit)
	assert.Equal(t, 0, *chk.Exit)

	_, err = c.CheckOutput(context.Background(), "p2", "(", 0)
	requireCode(t, err, "req.invalid", false)
}

// A watch on a running process is polled by the module: the translation says
// so, calls nothing and keeps nothing.
func TestAWatchIsPolledNotRefusedAndCallsNothing(t *testing.T) {
	d := script(t)
	r, err := do(t, d, "process", map[string]any{"action": "watch", "id": "p2", "name": "ready", "pattern": "ready in"})
	require.NoError(t, err)
	assert.Empty(t, d.Calls)
	assert.Equal(t, true, result(t, r)["polled"])
	_, err = do(t, d, "process", map[string]any{"action": "watch", "id": "p2", "name": "ready"})
	requireCode(t, err, "req.invalid", false)
	assert.True(t, remote.ProcessDecisions()["watch"].Polled)
}

func TestReadOfAStoredOutputIsTheProcessOutputNumberedLikeAFile(t *testing.T) {
	d := script(t, "process_output_page_1", "process_output_page_2")
	r, err := do(t, d, "read", map[string]any{"path": "artifact:p3"})
	require.NoError(t, err)
	d.done()
	assert.JSONEq(t, `{"process":"p3","offset":0,"limit":30000}`, d.argsOf(0))
	assert.JSONEq(t, `{"process":"p3","offset":8,"limit":30000}`, d.argsOf(1))
	res := result(t, r)
	assert.Equal(t, "artifact:p3", res["path"])
	assert.Equal(t, "1: one\n2: two\n3: three\n", res["text"])
	assert.Equal(t, "3", num(res["lines"]))

	// a range that ends in the first page is read from it alone
	d = script(t, "process_output_page_1")
	r, err = do(t, d, "read", map[string]any{"path": "artifact:p3", "offset": 2, "limit": 1})
	require.NoError(t, err)
	d.done()
	res = result(t, r)
	assert.Equal(t, "2: two\n[showing lines 2-2; continue with offset=3]\n", res["text"])
	assert.Equal(t, "3", num(res["next"]))

	_, err = do(t, script(t, "process_not_found"), "read", map[string]any{"path": "artifact:p99"})
	requireCode(t, err, "not_found.artifact", false)
}

// outputHost is a host holding one process's output, answering process_output
// as the daemon does: from a byte offset, or, with none, its last bytes.
func outputHost(output string, calls *[]string) funcDaemon {
	return func(_ context.Context, tool string, args json.RawMessage, _ map[string]json.RawMessage) (remote.Result, error) {
		*calls = append(*calls, string(args))
		var a struct {
			Offset *int64
			Limit  int64
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return remote.Result{}, err
		}
		n := int64(len(output))
		off := max(0, n-a.Limit)
		if a.Offset != nil {
			off = *a.Offset
		}
		end := min(n, off+a.Limit)
		out := map[string]any{"process": "p1", "state": "running", "offset": off, "output": output[off:end], "next_offset": end, "total_bytes": n, "dropped_bytes": 0, "cut": end < n}
		raw, _ := json.Marshal(out)
		return remote.Result{Structured: raw, Text: string(raw)}, nil
	}
}

// The default read of an output is its tail, and it never needs the whole
// output: an output of more than the bound still answers its last lines, from
// the host's own tail and, for more lines than it holds, the bytes before it.
func TestTheTailOfALongOutputNeverNeedsTheWholeOutput(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 300000; i++ {
		fmt.Fprintf(&b, "L%d\n", i)
	}
	require.Greater(t, b.Len(), remote.ScanBytes*2)
	var calls []string
	host := outputHost(b.String(), &calls)

	r, err := doWith(t, host, remote.Request{Call: engine.Call{ID: "c"}, Op: "process", Args: asJSON(map[string]any{"action": "output", "id": "p1", "limit": 5})})
	require.NoError(t, err)
	assert.Equal(t, "process p1 (running), the last 5 lines:\nL299996\nL299997\nL299998\nL299999\nL300000\n", result(t, r)["text"])
	require.Len(t, calls, 1)
	assert.JSONEq(t, `{"process":"p1","limit":30000}`, calls[0])
	assert.NotContains(t, result(t, r), "lines", "the output's length was not read")

	// more lines than the host's tail holds: the bytes before it, a page at a time
	calls = nil
	r, err = doWith(t, host, remote.Request{Call: engine.Call{ID: "c"}, Op: "process", Args: asJSON(map[string]any{"action": "output", "id": "p1", "limit": 10000})})
	require.NoError(t, err)
	text := result(t, r)["text"].(string)
	got := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	require.Len(t, got, 1+10000)
	assert.Equal(t, "L290001", got[1])
	assert.Equal(t, "L300000", got[len(got)-1])
	assert.Greater(t, len(calls), 1)
	assert.LessOrEqual(t, len(calls), 6)

	// an explicit range that is out of reach is still refused, saying how to narrow
	_, err = doWith(t, host, remote.Request{Call: engine.Call{ID: "c"}, Op: "process", Args: asJSON(map[string]any{"action": "output", "id": "p1", "offset": 290000, "limit": 5})})
	requireCode(t, err, remote.CodeOutputScan, false)
}

// A line longer than what is read is shown cut, as the engine cuts a long line
// (2,000 characters and a marker), and the output is never "nothing".
func TestALineLongerThanTheBoundIsShownCutNotLost(t *testing.T) {
	var calls []string
	host := outputHost(strings.Repeat("y", 2_500_000), &calls)
	r, err := doWith(t, host, remote.Request{Call: engine.Call{ID: "c"}, Op: "process", Args: asJSON(map[string]any{"action": "output", "id": "p1"})})
	require.NoError(t, err)
	text := result(t, r)["text"].(string)
	assert.NotContains(t, text, "printed nothing")
	contains(t, text, strings.Repeat("y", 2000)+" … [line cut at 2000 characters]")
	assert.NotContains(t, text, strings.Repeat("y", 2001))

	calls = nil
	r, err = doWith(t, host, remote.Request{Call: engine.Call{ID: "c"}, Op: "process", Args: asJSON(map[string]any{"action": "output", "id": "p1", "offset": 1, "limit": 1})})
	require.NoError(t, err)
	contains(t, result(t, r)["text"], "1: "+strings.Repeat("y", 2000)+" … [line cut at 2000 characters]")
	assert.LessOrEqual(t, len(calls)*30000, remote.ScanBytes+30000)
}

// A final line with no newline is never matched, whether the process runs or has
// ended: a local engine's wait reads whole lines only, and the two must not
// differ. (It was matched once the process had ended; changed in slice 7.)
func TestCheckOutputNeverMatchesTheUnterminatedLastLine(t *testing.T) {
	c := remote.New(script(t, "output_partial_ended"))
	chk, err := c.CheckOutput(context.Background(), "p2", "read", 12)
	require.NoError(t, err)
	assert.False(t, chk.Matched, "an ended process's last line with no newline is not a line")
	assert.Equal(t, int64(20), chk.Cursor)

	c = remote.New(script(t, "output_partial"))
	chk, err = c.CheckOutput(context.Background(), "p2", "read", 12)
	require.NoError(t, err)
	assert.False(t, chk.Matched, "while it runs the line under way is held back")
	assert.Equal(t, int64(20), chk.Cursor)
}

// A daemon's hints name its own tools and the agent is told its own; a
// reason, which can quote a file, is left as the daemon said it.
func TestAHostsHintsNameTheAgentsToolsAndItsReasonIsLeftAlone(t *testing.T) {
	for host, ws := range map[string]string{
		"call git_status again": "call ws_status again", "git_diff then git_commit": "ws_diff then ws_commit", "git_log, git_push": "ws_log, ws_push",
		"process_output or process_kill":          `ws_process action="output" or ws_process action="kill"`,
		"then add the rest with edit.":            "then add the rest with ws_edit.",
		"inspect it with a command through shell": "inspect it with a command through ws_shell",
	} {
		assert.Equal(t, ws, remote.HostWords(host))
	}
}

// What a file holds, and what a command prints, is content: a host's answer
// that mentions a tool's name comes back as it was, never as the agent's tool.
func TestAHostsContentIsNeverReworded(t *testing.T) {
	const content = "git_status git_diff git_log git_commit git_push process_output process_list process_kill then add the rest with edit inspect it with a command through shell"
	read := remote.Result{Text: "path: a.txt\nversion: 9f2c41d07a3b\nlines: 1-1\ntotal_lines: 1\ncut: false\n---\n" + content + "\n"}
	d := (&fake{t: t}).then(step{tool: "read", res: read})
	r, err := do(t, d, "read", map[string]any{"path": "a.txt"})
	require.NoError(t, err)
	assert.Equal(t, content+"\n", result(t, r)["text"])

	shell := remote.Result{Text: "process: p1\nstate: exited\nexit: 0\n---\n" + content + "\n"}
	d = (&fake{t: t}).then(step{tool: "shell", res: shell})
	r, err = do(t, d, "shell", map[string]any{"command": "cat a.txt"})
	require.NoError(t, err)
	assert.Contains(t, string(r.Result), content)
}
