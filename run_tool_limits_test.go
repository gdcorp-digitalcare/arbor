package arbor_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Test 8: now() and random() return the same values on a resumed run, and
// so do the globals the program's sandbox shadows with them: the program
// runs again from the top after the step that journals its result is lost,
// an hour later by the clock, and returns what it drew the first time.
func TestRunTimeAndChanceAreTheSameOnAResumedRun(t *testing.T) {
	f := newRunFixture(t, runAppOpts{annotations: "annotations: { idempotent: true },"})
	failed := false
	f.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		if failed || c.AgentID != f.desk || !bytes.Contains(c.Out.Recorded, []byte(`function_call_result`)) || !bytes.Contains(c.Out.Recorded, []byte(`"name":"run"`)) {
			return false
		}
		failed = true
		f.n.Clock.Advance(time.Hour) // a live clock would read an hour later on the rerun
		return true
	}, errors.New("the node died here"))
	reply := f.say(t, `const t = now(); const x = random();
await tools.step_a({ n: 1 });
const d = Date.now(); const m = Math.random(); const nd = new Date().getTime();
await tools.step_b({ n: 2 });
return { t, x, d, m, nd };`)
	require.True(t, failed, "the node died")

	var got struct {
		Result struct {
			T, D, ND int64
			X, M     float64
		}
	}
	require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(reply, "ran: ")), &got), reply)
	_, entries := f.journal()
	var nows []int64
	var draws []float64
	for _, e := range entries {
		switch e.Kind {
		case "now":
			var v int64
			require.NoError(t, json.Unmarshal(e.Value, &v))
			nows = append(nows, v)
		case "random":
			var v float64
			require.NoError(t, json.Unmarshal(e.Value, &v))
			draws = append(draws, v)
		}
	}
	require.Len(t, nows, 3, "drawn once each: the rerun read the records")
	require.Len(t, draws, 2)
	assert.Equal(t, []int64{nows[0], nows[1], nows[2]}, []int64{got.Result.T, got.Result.D, got.Result.ND})
	assert.Equal(t, []float64{draws[0], draws[1]}, []float64{got.Result.X, got.Result.M})
	assert.Less(t, got.Result.ND, f.n.Clock.Now().UnixMilli()-int64(30*time.Minute/time.Millisecond), "the first run's clock, not the rerun's")
	assert.NotEqual(t, got.Result.X, got.Result.M)
	assert.Equal(t, []string{"/step_a", "/step_b"}, f.paths(), "both calls handed back their records")
}

// Test 9: past maxCalls the next inner call throws, a tool error the
// program reads; past its timeout the program is stopped and the run call
// fails with an error the model reads. Neither crashes the turn.
func TestRunMaxCallsAndTimeout(t *testing.T) {
	t.Run("maxCalls", func(t *testing.T) {
		f := newRunFixture(t, runAppOpts{run: "{ maxCalls: 2 }"})
		reply := f.say(t, `await tools.step_a({ n: 1 }); await tools.step_b({ n: 2 });
try { await tools.step_c({ n: 3 }); return 'ran c'; } catch (e) { return e.code; }`)
		assert.Equal(t, `ran: {"result":"tool.max_calls"}`, reply)
		assert.Equal(t, []string{"/step_a", "/step_b"}, f.paths())
	})
	t.Run("timeout", func(t *testing.T) {
		f := newRunFixture(t, runAppOpts{run: "{ timeout: 200 }"})
		reply := f.say(t, `await tools.step_a({ n: 1 });
console.log('spinning');
while (true) {}`)
		assert.Contains(t, reply, "ran past its timeout of 200ms")
		assert.Contains(t, reply, "spinning", "the lines it logged come with the failure")
		assert.Equal(t, []string{"/step_a"}, f.paths())
	})
}

// A run's timeout is the node's timers': under fake timers a program that
// spins is stopped when the clock passes its timeout and the timers fire,
// with no wall-clock wait (its timeout is twenty seconds, the wait for the reply
// ten seconds).
func TestRunTimeoutFollowsTheNodesTimers(t *testing.T) {
	f := newRunFixture(t, runAppOpts{run: "{ timeout: 20000 }"}, arbortest.WithFakeTimers(), arbortest.WithTimeout(10*time.Second))
	f.n.Say(f.sid, "desk", `await tools.step_a({ n: 1 });
console.log('spinning');
await tools.step_b({ n: 2 });
while (true) {}`, arbortest.ServiceCaller)
	// the program has logged once its second call has reached the service:
	// that request is sent only after the line before it ran (a program's
	// console lines stay in the VM until its result, so the test cannot wait
	// on the line itself; waiting on the first call alone raced the log)
	f.n.WaitLedger(f.sid, func(usecase.ReadLedgerResult) bool { return len(f.paths()) == 2 })
	f.n.Clock.Advance(20 * time.Second)
	assert.Positive(t, f.n.Timers.Fire(), "the run's deadline is armed on the node's timers")
	r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
	reply := arbortest.Replies(r, f.desk)[0]
	assert.Contains(t, reply, "ran past its timeout of 20s")
	assert.Contains(t, reply, "spinning")
}

// Test 10: a program cannot reach ctx, spawn, send or another agent's
// tools: its scope is the tool table, less the platform's own tools.
func TestRunAProgramReachesItsAgentsToolsOnly(t *testing.T) {
	f := newRunFixture(t, runAppOpts{extra: "\n  .subagents(agent('helper', { instructions: 'You help.' }).tool(step('helper_tool')))"})
	reply := f.say(t, `let spawned;
try { await tools['spawn']({ template: 'helper', task: 'x' }); spawned = 'spawned'; } catch (e) { spawned = e.name; }
return { ctx: typeof ctx, spawn: typeof tools.spawn, send: typeof tools.send, spawned, tools: Object.keys(tools).sort() };`)
	assert.Equal(t, `ran: {"result":{"ctx":"undefined","spawn":"undefined","send":"undefined","spawned":"TypeError","tools":["get_time","recall","step_a","step_b","step_c"]}}`, reply)
}

// Test 11: the run tool's description lists the tools a program may call
// with their TypeScript declarations; an agent without .run() has no such
// tool.
func TestRunTheDescriptionDeclaresTheCallableTools(t *testing.T) {
	f := newRunFixture(t, runAppOpts{run: "{ maxCalls: 7 }", extra: "\n  .subagents(agent('helper', { instructions: 'You help.' }))"})
	f.say(t, `return 1;`)
	var desc string
	for _, tool := range f.n.Model.Requests()[0].Tools {
		if tool.Name == domain.RunToolName {
			desc = tool.Description
		}
	}
	require.NotEmpty(t, desc, "the agent declares .run()")
	assert.Contains(t, desc, "step_a(args: { n?: number }): Promise<{ key?: string; n?: number; step?: string }>;")
	assert.Contains(t, desc, "/** Step step_b: records n and returns it. */")
	assert.Contains(t, desc, "get_time(args: {}): Promise<unknown>;")
	assert.Contains(t, desc, "At most 7 tool calls")
	for _, platform := range []string{"spawn(", "send(", "join(", "close(", "run("} {
		assert.NotContains(t, desc, platform, "no platform tool and not itself")
	}

	b := newBookingFixture(t)
	ses := b.n.Open(b.app, nil)
	b.n.Say(ses.Session.ID, "desk", "a table", arbortest.ServiceCaller)
	b.n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, ses.Roots["desk"])) == 1 })
	for _, req := range b.n.Model.Requests() {
		for _, tool := range req.Tools {
			assert.NotEqual(t, domain.RunToolName, tool.Name, "no .run(), no run tool")
		}
	}
}
