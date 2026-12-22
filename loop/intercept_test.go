package loop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/jsonschema"
	"github.com/loaapp/arbor/loop"
)

// A session's table of intercepts (model.md §2.12 "Intercepts"): a row
// names a cutpoint and the mode that answers it; the loop answers the
// model's and the tools' cutpoints, marks what answered on the call's
// record, and counts calls per actor.

// A stub serves its values per call in order, the last repeated, across
// activations too (the count is read back from the actor's journal); the
// handler never runs and the result says intercepted: stub.
func TestAToolStubServesItsValuesInOrder(t *testing.T) {
	h := newHarness(t)
	var n atomic.Int32
	lookup := counter("crm_lookup", domain.ToolAnnotations{}, &n)
	h.replayParams("", `[{"cutpoint":"tool:crm_lookup","mode":"stub","values":[{"v":1},{"v":2}]}]`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_lookup", `{}`)}}, {text: "one"}}
	h.runAndCommit(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, lookup))
	h.gw.plan = []reply{{calls: []domain.Item{call("c2", "crm_lookup", `{}`), call("c3", "crm_lookup", `{}`)}}, {text: "two"}}
	res := h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)}, lookup))

	assert.Equal(t, int32(0), n.Load(), "the stub stands in for the handler")
	assert.JSONEq(t, `{"v":2}`, outputOf(h.journaled(), "c2"), "the second call, counted from the journal")
	assert.JSONEq(t, `{"v":2}`, outputOf(h.journaled(), "c3"), "the last value repeated")
	assert.Equal(t, domain.InterceptStub, resultOf(t, h, "c3").Arbor.Intercepted)
	stubs := audits(t, res, "intercept.stub")
	require.Len(t, stubs, 2)
	assert.Equal(t, "tool:crm_lookup", stubs[0]["cutpoint"])
}

// A tool the table does not name runs live in a fresh session; the
// platform's own tools are never intercepted, even by the every-tool row.
func TestTheEveryToolRowLeavesThePlatformsToolsAlone(t *testing.T) {
	var mem *memModules
	h := newHarness(t, withMemory(t, &mem, `{}`))
	var n atomic.Int32
	lookup := counter("crm_lookup", domain.ToolAnnotations{}, &n)
	h.replayParams("", `[{"cutpoint":"tool","mode":"stub","values":[{"stubbed":true}]}]`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_lookup", `{}`), call("c2", "remember", `{"key":"pet","text":"Rex"}`)}}, {text: "ok"}}
	h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, lookup))
	assert.JSONEq(t, `{"stubbed":true}`, outputOf(h.journaled(), "c1"))
	assert.Len(t, mem.notes(t), 1, "remember ran")
}

// A fault fails the calls it applies to (from the after-th, every
// every-th; counted per actor) and leaves the others to the default; its
// kind decides the failure the model reads.
func TestAToolFaultFailsTheCallsItAppliesTo(t *testing.T) {
	h := newHarness(t)
	var n atomic.Int32
	lookup := counter("crm_lookup", domain.ToolAnnotations{}, &n)
	h.replayParams("", `[{"cutpoint":"tool:crm_lookup","mode":"fault","after":2,"fault":{"kind":"error","retryable":true,"message":"the CRM is down"}}]`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_lookup", `{}`), call("c2", "crm_lookup", `{}`), call("c3", "crm_lookup", `{}`)}}, {text: "ok"}}
	h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, lookup))
	assert.Equal(t, int32(1), n.Load(), "the first call is before the fault: live")
	assert.Equal(t, `{"error":"tool.failed: the CRM is down"}`, outputOf(h.journaled(), "c2"))
	assert.Equal(t, `{"error":"tool.failed: the CRM is down"}`, outputOf(h.journaled(), "c3"))
	assert.Equal(t, domain.InterceptFault, resultOf(t, h, "c2").Arbor.Intercepted)
	assert.Empty(t, resultOf(t, h, "c1").Arbor.Intercepted, "a real call carries no mark")

	h = newHarness(t)
	h.replayParams("", `[{"cutpoint":"tool:crm_lookup","mode":"fault","fault":{"kind":"timeout"}}]`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_lookup", `{}`)}}, {text: "ok"}}
	h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, lookup))
	assert.Contains(t, outputOf(h.journaled(), "c1"), "did not answer within its timeout")

	// malformed: a result that breaks the output schema, which the node's
	// check refuses as it would a handler's
	h = newHarness(t)
	s := &shaped{ret: `{"id":"o-1","status":"open"}`}
	h.replayParams("", `[{"cutpoint":"tool:lookup_order","mode":"fault","fault":{"kind":"malformed"}}]`)
	runOneCallArgs(h, s.tool(), `{"id":"o-1"}`)
	assert.Contains(t, resultOf(t, h, "c1").OutputText(), domain.CodeToolInvalidOutput)
	ran, after := s.seen()
	assert.Empty(t, ran)
	assert.Empty(t, after, "after runs over a result that holds")
}

// fuzz draws a value from the output schema under the session's seed: the
// same seed draws the same value, the hooks run over it, and invalid draws
// one the check refuses.
func TestAToolFuzzDrawsFromTheOutputSchemaUnderTheSeed(t *testing.T) {
	draw := func(seed string, invalid bool) (string, *shaped, *harness) {
		h := newHarness(t)
		s := &shaped{ret: `{"id":"never","status":"open"}`}
		row := `{"cutpoint":"tool:lookup_order","mode":"fuzz"` + map[bool]string{true: `,"invalid":true`}[invalid] + `}`
		h.ses.Params = json.RawMessage(`{"intercepts":[` + row + `],"seed":` + seed + `}`)
		runOneCallArgs(h, s.tool(), `{"id":"o-1"}`)
		return resultOf(t, h, "c1").OutputText(), s, h
	}
	a, s, h := draw("42", false)
	b, _, _ := draw("42", false)
	assert.Equal(t, a, b, "the same seed draws the same value")
	ran, after := s.seen()
	assert.Empty(t, ran)
	require.Len(t, after, 1)
	assert.Empty(t, jsonschema.Validate(json.RawMessage(orderSchema), json.RawMessage(after[0])), "valid in shape: %s", after[0])
	assert.Equal(t, domain.InterceptFuzz, resultOf(t, h, "c1").Arbor.Intercepted)

	bad, _, _ := draw("42", true)
	assert.Contains(t, bad, domain.CodeToolInvalidOutput)
}

// generate answers a real tool's call with the model in JSON mode against
// its output schema, steered by the session's scenario; the handler does
// not run.
func TestAToolGenerateAsksTheModelWithTheScenario(t *testing.T) {
	h := newHarness(t)
	s := &shaped{ret: `{"id":"never","status":"open"}`}
	h.ses.Params = json.RawMessage(`{"intercepts":[{"cutpoint":"tool:lookup_order","mode":"generate"}],"scenario":"the order shipped late"}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "lookup_order", `{"id":"o-7"}`)}}, {text: `{"id":"o-7","status":"shipped"}`}, {text: "It shipped."}}
	runOneCallArgs(h, s.tool(), `{"id":"o-7"}`)
	ran, _ := s.seen()
	assert.Empty(t, ran)
	assert.Contains(t, texts(h.gw.requests()[1].Items)[0], "Scenario: the order shipped late")
	r := resultOf(t, h, "c1")
	assert.Equal(t, domain.InterceptGenerate, r.Arbor.Intercepted)
	assert.JSONEq(t, `{"order":{"id":"o-7","status":"shipped"},"args":{"id":"o-7","region":"eu"}}`, r.OutputText())
}

// A seed makes a tool's own draws (call.Random) repeat; without one they
// are the engine's.
func TestASeedMakesAToolsDrawsRepeat(t *testing.T) {
	roll := domain.LoopTool{Name: "roll", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			var b strings.Builder
			for range 8 {
				b.WriteByte(byte('a' + call.Random().Intn(26)))
			}
			return json.Marshal(b.String())
		}}
	run := func(seed string) string {
		h := newHarness(t)
		if seed != "" {
			h.ses.Params = json.RawMessage(`{"seed":` + seed + `}`)
		}
		runOneCallArgs(h, roll, `{}`)
		return resultOf(t, h, "c1").OutputText()
	}
	assert.Equal(t, run("7"), run("7"))
	assert.NotEqual(t, run("7"), run("8"))
}

// A model stub answers the agent's own calls with its values: the text,
// the tool calls it asks for, at no cost and with no gateway call; the
// response and its exchange are marked.
func TestAModelStubAnswersTheAgentsCalls(t *testing.T) {
	h := newHarness(t)
	var n atomic.Int32
	lookup := counter("crm_lookup", domain.ToolAnnotations{}, &n)
	h.replayParams("", `[{"cutpoint":"model","mode":"stub","values":[{"calls":[{"name":"crm_lookup","arguments":{"id":1}}]},"Found it."]}]`)
	h.gw.plan = nil
	res := h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, lookup))
	assert.Equal(t, "Found it.", res.Reply)
	assert.Empty(t, h.gw.requests(), "no provider was asked")
	assert.Equal(t, int32(1), n.Load(), "the stubbed call ran the tool")
	var marked int
	for _, it := range h.journaled() {
		if it.Arbor != nil && it.Arbor.Intercepted == domain.InterceptStub {
			marked++
			require.NotNil(t, it.Arbor.Cost)
			assert.Equal(t, domain.CostStubbed, it.Arbor.Cost.Source)
		}
	}
	assert.Equal(t, 2, marked, "each stubbed response is marked")
}

// A model fault fails the agent's call as the gateway would; the turn
// fails with it.
func TestAModelFaultFailsTheCall(t *testing.T) {
	h := newHarness(t)
	h.replayParams("", `[{"cutpoint":"model","mode":"fault","fault":{"kind":"error","retryable":true}}]`)
	h.gw.plan = []reply{{text: "never"}}
	res, err := h.engine.Run(context.Background(), h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Empty(t, h.gw.requests(), "no provider was asked")
	assert.NotEqual(t, "never", res.Reply)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the model is unavailable")
}

// A fault with every applies to the multiples of n alone (counted per
// actor); the calls between run live and carry no mark.
func TestAToolFaultWithEveryFailsEveryNthCall(t *testing.T) {
	h := newHarness(t)
	var n atomic.Int32
	lookup := counter("crm_lookup", domain.ToolAnnotations{}, &n)
	h.replayParams("", `[{"cutpoint":"tool:crm_lookup","mode":"fault","every":2}]`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_lookup", `{}`), call("c2", "crm_lookup", `{}`), call("c3", "crm_lookup", `{}`), call("c4", "crm_lookup", `{}`)}}, {text: "ok"}}
	h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, lookup))
	assert.Equal(t, int32(2), n.Load(), "the first and the third ran")
	for id, faulted := range map[string]bool{"c1": false, "c2": true, "c3": false, "c4": true} {
		out := outputOf(h.journaled(), id)
		if faulted {
			assert.Contains(t, out, loop.CodeToolFault, id)
			assert.Equal(t, domain.InterceptFault, resultOf(t, h, id).Arbor.Intercepted, id)
		} else {
			assert.NotContains(t, out, "error", id)
			assert.Empty(t, resultOf(t, h, id).Arbor.Intercepted, id)
		}
	}
}

// After and every together (docs/2026-10-21-design-eval.md §5.3): from the after-th
// call on, the multiples of every; the calls before and between run live.
// The seed plays no part.
func TestAToolFaultWithAfterAndEveryFailsTheMultiplesFromTheAfterth(t *testing.T) {
	for _, seed := range []string{"", `,"seed":7`} {
		h := newHarness(t)
		var n atomic.Int32
		lookup := counter("crm_lookup", domain.ToolAnnotations{}, &n)
		h.ses.Params = json.RawMessage(`{"intercepts":[{"cutpoint":"tool:crm_lookup","mode":"fault","after":3,"every":2}]` + seed + `}`)
		var calls []domain.Item
		for i := 1; i <= 6; i++ {
			calls = append(calls, call(fmt.Sprintf("c%d", i), "crm_lookup", `{}`))
		}
		h.gw.plan = []reply{{calls: calls}, {text: "ok"}}
		h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, lookup))
		assert.Equal(t, int32(4), n.Load(), "1, 2, 3 and 5 ran")
		for i := 1; i <= 6; i++ {
			id := fmt.Sprintf("c%d", i)
			if i == 4 || i == 6 {
				assert.Contains(t, outputOf(h.journaled(), id), loop.CodeToolFault, id)
			} else {
				assert.NotContains(t, outputOf(h.journaled(), id), "error", id)
			}
		}
	}
}

// A fuzz is keyed by the seed, the actor's definition, the cutpoint and
// the call, never the session: two replays of one case under one seed draw
// alike whatever their session's id, and another call draws apart.
func TestAFuzzDrawIsTheSameInAnotherSessionUnderTheSameSeed(t *testing.T) {
	draw := func(sessionID, callID string) string {
		h := newHarness(t)
		h.ses.ID = sessionID
		s := &shaped{}
		h.ses.Params = json.RawMessage(`{"intercepts":[{"cutpoint":"tool:lookup_order","mode":"fuzz"}],"seed":42}`)
		h.gw.plan = []reply{{calls: []domain.Item{call(callID, "lookup_order", `{"id":"o-1"}`)}}, {text: "done"}}
		req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
		req.Tools = []domain.LoopTool{s.tool()}
		h.run(req)
		_, after := s.seen()
		require.Len(t, after, 1)
		return after[0]
	}
	a := draw("replay-a", "c1")
	assert.Equal(t, a, draw("replay-b", "c1"), "another session, the same draw")
	assert.NotEqual(t, a, draw("replay-a", "c9"), "another call, another draw")
}

// A model call an intercept answered is marked on its exchange
// (Exchange.Intercepted) as on its items: a stub's, and a replay's
// recorded one beside replayed and replay_of; a live call's carries none.
func TestAnInterceptedModelCallsExchangeIsMarked(t *testing.T) {
	h, arts := replayHarness(t)
	h.replayParams("", `[{"cutpoint":"model","mode":"stub","values":["stubbed"]}]`)
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)})))
	assert.Equal(t, "stubbed", res.Reply)
	own := ownExchanges(t, arts)
	require.Len(t, own, 1, "a stubbed call is recorded as an exchange")
	assert.Equal(t, domain.InterceptStub, own[0].Intercepted)

	h, arts = replayHarness(t)
	ref := recordOrigin(t, h, arts, "hi", "hello there")
	h.replayParams(`{"from":"s0","at":1}`, `[{"cutpoint":"model","mode":"recorded"}]`)
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)})))
	own = ownExchanges(t, arts)
	require.Len(t, own, 1)
	assert.True(t, own[0].Replayed)
	assert.Equal(t, ref, own[0].ReplayOf)
	assert.Equal(t, domain.InterceptRecorded, own[0].Intercepted)

	h, arts = replayHarness(t)
	h.gw.plan = []reply{{text: "live"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)})))
	own = ownExchanges(t, arts)
	require.Len(t, own, 1)
	assert.Empty(t, own[0].Intercepted, "a live call carries no mark")
}
