package loop_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// toolModules is a loop.Modules that gives a fixed list of tools, as the
// root's module host does for the modules an app declares.
type toolModules struct{ tools []domain.LoopTool }

func (m toolModules) Tools(context.Context, domain.Agent, []string) ([]domain.LoopTool, error) {
	return m.tools, nil
}
func (toolModules) Context(context.Context, domain.Agent) (string, error) { return "", nil }
func (toolModules) CallMethod(context.Context, domain.Agent, string, string, string, json.RawMessage) (json.RawMessage, error) {
	return nil, nil
}

func withModuleTools(tools ...domain.LoopTool) func(*loop.Config) {
	return func(c *loop.Config) { c.Modules = toolModules{tools: tools} }
}

// A module's tool that declares itself recorded (the coding module's ws_
// tools: its effects are outside the session) is answered from the origin's
// record in a fork and does not run; one that does not declare it acts on
// the session's own state and runs, as it always did.
func TestForkAnswersAModulesRecordedToolFromTheOrigin(t *testing.T) {
	var recordedRuns, plainRuns atomic.Int32
	recorded := counter("ws_read", domain.ToolAnnotations{}, &recordedRuns)
	recorded.Recorded = true
	plain := counter("note_it", domain.ToolAnnotations{}, &plainRuns)
	h := newHarness(t, withModuleTools(recorded, plain))
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "ws_read", `{"path":"a"}`), call("c2", "note_it", `{"k":1}`)}}, {text: "done"}}
	h.runAndCommit(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Equal(t, int32(1), recordedRuns.Load())
	require.Equal(t, int32(1), plainRuns.Load())

	h.forkParams(`{"from":"s0","at":10}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("f1", "ws_read", `{"path":"a"}`), call("f2", "note_it", `{"k":1}`)}}, {text: "again"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)})))

	assert.Equal(t, int32(1), recordedRuns.Load(), "answered from the record, not run")
	assert.Equal(t, `{"n":1}`, outputOf(h.journaled(), "f1"))
	assert.Equal(t, int32(2), plainRuns.Load(), "an unmarked module's tool still runs in the fork")
	assert.Equal(t, `{"n":2}`, outputOf(h.journaled(), "f2"))
	replayed := h.events(domain.LedgerEventForkReplayed)
	require.Len(t, replayed, 1)
	assert.JSONEq(t, `{"agent_id":"a1","tool":"ws_read","call_id":"f1","origin_call_id":"c1"}`, string(replayed[0].Payload))
	assert.Len(t, audits(t, res, "fork.recorded"), 1)
}

// A recorded module tool that holds (the ws_ tools stage a send and wait for
// the workspace) is answered from the record before it runs, so the fork
// stages no send and holds nothing.
func TestForkAnswersAHeldRecordedModuleToolWithoutStagingOrHolding(t *testing.T) {
	var runs atomic.Int32
	ws := domain.LoopTool{Name: "ws_shell", Parameters: json.RawMessage(`{"type":"object"}`), Recorded: true,
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			runs.Add(1)
			if sc, ok := call.(domain.SendingCall); ok {
				sc.StageSend(domain.Send{To: "workspace", Type: "workspace_op", Body: json.RawMessage(`{"op":"shell"}`)})
			}
			return nil, call.Pending("ws-1", 30*time.Minute)
		}}
	h := newHarness(t, withModuleTools(ws))
	req := func(due []domain.Message) domain.LoopRequest { return h.request(h.turn(due)) }

	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "ws_shell", `{"command":"ls"}`)}}}
	res := h.run(req([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"list"}`)}))
	require.Equal(t, int32(1), runs.Load())
	assert.Equal(t, domain.HoldExternal, heldOf(t, res).Calls[0].Reason)
	h.settle(res)
	h.gw.plan = []reply{{text: "listed"}}
	res = h.run(req([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"out":"a b"},"by":"workspace"}`)}))
	assert.JSONEq(t, `{"out":"a b"}`, outputOf(h.journaled(), "c1"))
	h.settle(res)

	h.forkParams(`{"from":"s0","at":10}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("f1", "ws_shell", `{"command":"ls"}`)}}, {text: "again"}}
	res = h.run(req([]domain.Message{h.msg(3, domain.KindUserMsg, `{"text":"list again"}`)}))

	assert.Equal(t, int32(1), runs.Load(), "the fork's call did not run: no send staged")
	assert.JSONEq(t, `{"out":"a b"}`, outputOf(h.journaled(), "f1"))
	_, held := domain.HeldOf(res.State)
	assert.False(t, held, "nothing is held")
	assert.Empty(t, outboxOf(res, domain.OutboxCallWaiting))
	assert.Len(t, h.events(domain.LedgerEventForkReplayed), 1)
}

// A destructive tool runs in a live fork only where an intercept row names
// it exactly (tool:<name>): a probe that puts every tool live (the
// every-tool row) still refuses the coding module's ws_push, which reaches
// the outside world, and so does a row that looks like a pattern
// (tool:ws_*); the row that names it lets it run.
func TestALiveForkRunsADestructiveToolOnlyWhereARowNamesIt(t *testing.T) {
	var pushes atomic.Int32
	push := counter("ws_push", domain.ToolAnnotations{Destructive: true}, &pushes)
	push.Recorded = true
	h := newHarness(t, withModuleTools(push))
	h.gw.plan = []reply{{text: "nothing yet"}}
	h.runAndCommit(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))

	h.replayParams(`{"from":"s0","at":10}`, `[{"cutpoint":"tool","mode":"live"}]`)
	h.gw.plan = []reply{{calls: []domain.Item{call("f1", "ws_push", `{"workspace":"repo"}`)}}, {text: "refused"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)})))
	assert.Equal(t, int32(0), pushes.Load(), "every tool live, the push unnamed: refused")
	assert.Equal(t, `{"error":"destructive tools do not run in a fork"}`, outputOf(h.journaled(), "f1"))
	blocks := audits(t, res, "guardrail.block")
	require.Len(t, blocks, 1)
	assert.Equal(t, "ws_push", blocks[0]["tool"])

	// a tool's row matches its name exactly (only http rows take a pattern):
	// tool:ws_* is refused as a cutpoint, and a table that held it anyway
	// would open nothing
	_, err := domain.ParseCutpoint("tool:ws_*")
	require.Error(t, err, "a tool's cutpoint is a name, not a pattern")
	h.replayParams(`{"from":"s0","at":10}`, `[{"cutpoint":"tool","mode":"live"},{"cutpoint":"tool:ws_*","mode":"live"}]`)
	h.gw.plan = []reply{{calls: []domain.Item{call("f3", "ws_push", `{"workspace":"repo"}`)}}, {text: "refused"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(3, domain.KindUserMsg, `{}`)})))
	assert.Equal(t, int32(0), pushes.Load(), "a pattern never opens a destructive tool")
	assert.Equal(t, `{"error":"destructive tools do not run in a fork"}`, outputOf(h.journaled(), "f3"))

	h.replayParams(`{"from":"s0","at":10}`, `[{"cutpoint":"tool","mode":"live"},{"cutpoint":"tool:ws_push","mode":"live"}]`)
	h.gw.plan = []reply{{calls: []domain.Item{call("f2", "ws_push", `{"workspace":"repo"}`)}}, {text: "pushed"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(4, domain.KindUserMsg, `{}`)})))
	assert.Equal(t, int32(1), pushes.Load(), "the row that names it lets it run")
	assert.Equal(t, `{"n":1}`, outputOf(h.journaled(), "f2"))
}
