package loop_test

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// A tool's output schema, its before and after hooks, and the mock tool
// (docs/2026-10-21-design-eval.md §5.6): the handler's result is the unit an answer
// stands in for; every result, the handler's or an answer's, is held to the
// output schema and shaped by the hooks the same way.

const orderSchema = `{"type":"object","properties":{"id":{"type":"string"},"status":{"enum":["open","shipped"]}},"required":["id","status"]}`

// shaped is a lookup tool with an output schema, a before hook that fills
// a default argument and an after hook that wraps the result and records
// what it saw; the handler answers with ret.
type shaped struct {
	mu    sync.Mutex
	ran   []string // the arguments the handler got
	after []string // the results after got
	ret   string
}

func (s *shaped) tool() domain.LoopTool {
	return domain.LoopTool{Name: "lookup_order", Description: "Look an order up by id.", Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`),
		Output: json.RawMessage(orderSchema),
		Before: func(_ context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			_ = call.RecordEvent("ext.before", json.RawMessage(`{}`))
			var in map[string]any
			_ = json.Unmarshal(args, &in)
			in["region"] = "eu"
			return json.Marshal(in)
		},
		Call: func(_ context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			_ = call.RecordEvent("ext.handled", json.RawMessage(`{}`))
			call.ReportCost(domain.Priced(10, domain.CostFromProvider, ""))
			s.mu.Lock()
			defer s.mu.Unlock()
			s.ran = append(s.ran, string(args))
			return json.RawMessage(s.ret), nil
		},
		After: func(_ context.Context, call domain.ToolCall, result, args json.RawMessage) (json.RawMessage, error) {
			_ = call.RecordEvent("ext.after", json.RawMessage(`{}`))
			call.ReportCost(domain.Priced(5, domain.CostFromProvider, ""))
			s.mu.Lock()
			defer s.mu.Unlock()
			s.after = append(s.after, string(result))
			return json.RawMessage(`{"order":` + string(result) + `,"args":` + string(args) + `}`), nil
		}}
}

func (s *shaped) seen() (ran, after []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.ran...), append([]string(nil), s.after...)
}

// The hooks run around the handler: before's arguments are the handler's,
// after's result is what the model reads, and the handler's result is kept
// on the item (ItemMeta.Handled) as the unit a replay answers with. What
// each recorded commits with the call, in order; what each reported adds up.
func TestBeforeAndAfterRunAroundTheHandler(t *testing.T) {
	h := newHarness(t)
	s := &shaped{ret: `{"id":"o-1","status":"open"}`}
	runOneCallArgs(h, s.tool(), `{"id":"o-1"}`)

	ran, after := s.seen()
	assert.Equal(t, []string{`{"id":"o-1","region":"eu"}`}, ran, "the handler gets before's arguments")
	assert.Equal(t, []string{`{"id":"o-1","status":"open"}`}, after)
	res := resultOf(t, h, "c1")
	assert.JSONEq(t, `{"order":{"id":"o-1","status":"open"},"args":{"id":"o-1","region":"eu"}}`, res.OutputText(), "the model reads after's result")
	require.NotNil(t, res.Arbor)
	assert.JSONEq(t, `{"id":"o-1","status":"open"}`, string(res.Arbor.Handled), "the handler's result, the unit of record")
	assert.Empty(t, res.Arbor.Intercepted, "the handler answered")
	require.NotNil(t, res.Arbor.Cost)
	assert.Equal(t, int64(15), res.Arbor.Cost.Total, "the handler's and the hook's reports add up")
	var kinds []string
	for _, e := range h.checkpointOf("c1").events {
		kinds = append(kinds, e.Kind)
	}
	assert.Equal(t, []string{"ext.before", "ext.handled", "ext.after"}, kinds)
	assert.Contains(t, h.gw.requests()[1].Items[len(h.gw.requests()[1].Items)-1].OutputText(), `"order"`)
}

// A result that breaks the output schema is a tool error the model reads,
// tool.invalid_output, not retryable: the tool is not tried again and
// after never sees it.
func TestAResultThatBreaksTheOutputSchemaFailsTheCall(t *testing.T) {
	h, _ := retryHarness(t)
	s := &shaped{ret: `{"id":"o-1","status":"lost"}`}
	tool := s.tool()
	tool.Retry = &domain.ToolRetry{Attempts: 3}
	runOneCallArgs(h, tool, `{"id":"o-1"}`)

	ran, after := s.seen()
	assert.Len(t, ran, 1, "not retryable: one attempt")
	assert.Empty(t, after, "after shapes a result, never an error")
	out := resultOf(t, h, "c1").OutputText()
	assert.Contains(t, out, domain.CodeToolInvalidOutput)
	assert.Contains(t, out, "status")
	assert.NotContains(t, out, "lost", "the model reads the error, never the garbage")
}

// A tool with no output schema and no hooks is as it was: its result as
// returned, nothing kept beside it.
func TestAToolWithoutAnOutputSchemaIsUnchanged(t *testing.T) {
	h := newHarness(t)
	tool := domain.LoopTool{Name: "free", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`"anything"`), nil
		}}
	runOneCallArgs(h, tool, `{}`)
	res := resultOf(t, h, "c1")
	assert.Equal(t, "anything", res.OutputText())
	if res.Arbor != nil {
		assert.Empty(t, res.Arbor.Handled)
		assert.Empty(t, res.Arbor.Intercepted)
	}
}

// A hook's error is the call's, as the handler's is.
func TestAHookErrorFailsTheCall(t *testing.T) {
	h := newHarness(t)
	s := &shaped{ret: `{"id":"o-1","status":"open"}`}
	tool := s.tool()
	tool.Before = func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
		return nil, domain.ToolFailure("tool.bad_args", "no such region", false)
	}
	runOneCallArgs(h, tool, `{"id":"o-1"}`)
	ran, _ := s.seen()
	assert.Empty(t, ran, "the handler does not run when before fails")
	assert.Contains(t, resultOf(t, h, "c1").OutputText(), "no such region")
}

// A fork's stub stands in for the handler: before and after still run
// around it, so the actor's state is derived the same way from the stub as
// from the real call, and the stub is held to the output schema.
func TestTheHooksRunAroundAForksStub(t *testing.T) {
	h := newHarness(t)
	s := &shaped{ret: `{"id":"never","status":"open"}`}
	h.replayParams(`{"from":"s0","at":10}`, `[{"cutpoint":"tool:lookup_order","mode":"stub","values":[{"id":"o-9","status":"shipped"}]}]`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "lookup_order", `{"id":"o-9"}`), call("c2", "lookup_order", `{"id":"o-9"}`)}}, {text: "done"}}
	h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, s.tool()))

	ran, after := s.seen()
	assert.Empty(t, ran, "the stub answered: the handler did not run")
	assert.Equal(t, []string{`{"id":"o-9","status":"shipped"}`, `{"id":"o-9","status":"shipped"}`}, after)
	assert.JSONEq(t, `{"order":{"id":"o-9","status":"shipped"},"args":{"id":"o-9","region":"eu"}}`, outputOf(h.journaled(), "c1"))

	// a stub that breaks the schema is held to it as the handler is
	h2 := newHarness(t)
	h2.replayParams(`{"from":"s0","at":10}`, `[{"cutpoint":"tool:lookup_order","mode":"stub","values":[{"id":"o-9"}]}]`)
	h2.gw.plan = []reply{{calls: []domain.Item{call("c1", "lookup_order", `{"id":"o-9"}`)}}, {text: "done"}}
	s2 := &shaped{}
	h2.run(h2.toolReq([]domain.Message{h2.msg(1, domain.KindUserMsg, `{}`)}, s2.tool()))
	assert.Contains(t, outputOf(h2.journaled(), "c1"), domain.CodeToolInvalidOutput)
	_, after = s2.seen()
	assert.Empty(t, after)
}

// A recorded answer replays the handler's result, not after's: after runs
// over it again and the model reads what the origin's model read.
func TestARecordedAnswerIsTheHandlersResultAndAfterRunsAgain(t *testing.T) {
	h := newHarness(t)
	s := &shaped{ret: `{"id":"o-1","status":"open"}`}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "lookup_order", `{"id":"o-1"}`)}}, {text: "found"}}
	h.runAndCommit(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, s.tool()))
	origin := `{"order":{"id":"o-1","status":"open"},"args":{"id":"o-1","region":"eu"}}`

	h.forkParams(`{"from":"s0","at":10}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c2", "lookup_order", `{"id":"o-1"}`)}}, {text: "again"}}
	h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)}, s.tool()))
	ran, after := s.seen()
	assert.Len(t, ran, 1, "answered from the record")
	assert.Equal(t, []string{`{"id":"o-1","status":"open"}`, `{"id":"o-1","status":"open"}`}, after, "after saw the handler's result both times")
	assert.JSONEq(t, origin, outputOf(h.journaled(), "c2"), "not wrapped twice")
}

// A client's answer stands in for the handler too: held to the output
// schema, shaped by after.
func TestAClientsAnswerIsHeldToTheOutputSchemaAndShaped(t *testing.T) {
	for name, tc := range map[string]struct {
		answer string
		want   string
	}{
		"fits":   {`{"id":"o-1","status":"open"}`, `{"picked":{"id":"o-1","status":"open"}}`},
		"breaks": {`{"id":7}`, domain.CodeToolInvalidOutput},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			var afterSaw []string
			pick := slotTool(domain.ClientToolTo{}, time.Minute)
			pick.Output = json.RawMessage(orderSchema)
			pick.After = func(_ context.Context, _ domain.ToolCall, result, _ json.RawMessage) (json.RawMessage, error) {
				afterSaw = append(afterSaw, string(result))
				return json.RawMessage(`{"picked":` + string(result) + `}`), nil
			}
			req := func(tc domain.Activation) domain.LoopRequest {
				q := h.request(tc)
				q.Tools = []domain.LoopTool{pick}
				return q
			}
			h.gw.plan = []reply{{calls: []domain.Item{call("c1", "pick_delivery_slot", `{}`)}}}
			h.settle(h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"pick"}`)}))))
			assert.Empty(t, afterSaw, "nothing to shape until the client answers")

			h.gw.plan = []reply{{text: "ok"}}
			h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":`+tc.answer+`,"by":"ada"}`)})))
			got := resultsOf(h.journaled())["c1"]
			if name == "fits" {
				assert.JSONEq(t, tc.want, got)
				assert.Equal(t, []string{tc.answer}, afterSaw)
			} else {
				assert.Contains(t, got, tc.want)
				assert.Empty(t, afterSaw)
			}
		})
	}
}

// mockTool is a mock: an output schema and no handler.
func mockTool() domain.LoopTool {
	return domain.LoopTool{Name: "lookup_order", Description: "Look an order up by id.", Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`),
		Output: json.RawMessage(orderSchema), Mock: true}
}

// A mock tool's call is answered by the agent's model in JSON mode, given
// the tool's description, the arguments and the output schema: the answer
// is validated, journaled as the call's result marked answered: generate,
// with the model call's cost, and metered as a model call.
func TestAMockToolIsAnsweredByTheModelInJSONMode(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "lookup_order", `{"id":"o-7"}`)}},
		{text: "```json\n{\"id\":\"o-7\",\"status\":\"shipped\"}\n```", usage: domain.Usage{Input: 40, Output: 9}, cost: domain.Priced(30, domain.CostFromProvider, "")},
		{text: "It shipped."},
	}
	res := runOneCallArgs(h, mockTool(), `{"id":"o-7"}`)
	assert.Equal(t, "It shipped.", res.Reply)

	reqs := h.gw.requests()
	require.Len(t, reqs, 3, "the turn's call, the generator's, the turn's next")
	gen := reqs[1]
	assert.Equal(t, model.FormatJSON, gen.Format, "JSON mode")
	assert.Empty(t, gen.Tools, "the generator is offered no tools")
	prompt := gen.Instructions + "\n" + texts(gen.Items)[0]
	for _, want := range []string{"lookup_order", "Look an order up by id.", `"o-7"`, `"required":["id","status"]`} {
		assert.Contains(t, prompt, want)
	}

	r := resultOf(t, h, "c1")
	assert.JSONEq(t, `{"id":"o-7","status":"shipped"}`, r.OutputText())
	require.NotNil(t, r.Arbor)
	assert.Equal(t, domain.InterceptGenerate, r.Arbor.Intercepted)
	require.NotNil(t, r.Arbor.Cost)
	assert.Equal(t, int64(30), r.Arbor.Cost.Total)
	m := h.checkpointOf("c1").meter
	assert.Equal(t, int64(1), m.Get(domain.CounterModelCalls), "a model call")
	assert.Equal(t, int64(1), m.Get(domain.CounterToolCalls), "and a tool call")
	assert.Equal(t, int64(40), m.Get(domain.CounterTokensIn))
}

// A generated answer that breaks the schema fails the call as a handler's
// would; the model reads the error.
func TestAGeneratedAnswerThatBreaksTheSchemaFailsTheCall(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "lookup_order", `{"id":"o-7"}`)}},
		{text: `{"id":"o-7","status":"lost"}`},
		{text: "Sorry."},
	}
	runOneCallArgs(h, mockTool(), `{"id":"o-7"}`)
	out := resultOf(t, h, "c1").OutputText()
	assert.Contains(t, out, domain.CodeToolInvalidOutput)
	for _, bad := range []string{"not json", ""} {
		h := newHarness(t)
		h.gw.plan = []reply{{calls: []domain.Item{call("c1", "lookup_order", `{}`)}}, {text: bad}, {text: "Sorry."}}
		runOneCallArgs(h, mockTool(), `{}`)
		assert.Contains(t, resultOf(t, h, "c1").OutputText(), domain.CodeToolInvalidOutput, "%q", bad)
	}
}

// The hooks run around a generated answer as around the handler's.
func TestTheHooksRunAroundAGeneratedAnswer(t *testing.T) {
	h := newHarness(t)
	s := &shaped{}
	tool := s.tool()
	tool.Call, tool.Mock = nil, true
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "lookup_order", `{"id":"o-7"}`)}}, {text: `{"id":"o-7","status":"open"}`}, {text: "ok"}}
	runOneCallArgs(h, tool, `{"id":"o-7"}`)
	assert.Contains(t, texts(h.gw.requests()[1].Items)[0], `"region":"eu"`, "the generator is asked with before's arguments")
	_, after := s.seen()
	assert.Equal(t, []string{`{"id":"o-7","status":"open"}`}, after)
	r := resultOf(t, h, "c1")
	assert.JSONEq(t, `{"order":{"id":"o-7","status":"open"},"args":{"id":"o-7","region":"eu"}}`, r.OutputText())
	assert.Equal(t, domain.InterceptGenerate, r.Arbor.Intercepted)
	assert.JSONEq(t, `{"id":"o-7","status":"open"}`, string(r.Arbor.Handled))
}

// Several mock calls of one response are answered one model call each,
// whatever runs beside them.
func TestMockCallsOfOneResponseEachAskTheModel(t *testing.T) {
	h := newHarness(t)
	var n atomic.Int32
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "lookup_order", `{"id":"a"}`), call("c2", "lookup_order", `{"id":"b"}`), call("c3", "count", `{}`)}},
		{text: `{"id":"x","status":"open"}`},
		{text: `{"id":"x","status":"open"}`},
		{text: "ok"},
	}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{mockTool(), counter("count", domain.ToolAnnotations{}, &n)}
	h.run(req)
	assert.Len(t, h.gw.requests(), 4)
	for _, id := range []string{"c1", "c2"} {
		assert.Equal(t, domain.InterceptGenerate, resultOf(t, h, id).Arbor.Intercepted)
	}
	assert.Equal(t, int32(1), n.Load())
}

func runOneCallArgs(h *harness, tool domain.LoopTool, args string) domain.LoopResult {
	h.gw.plan = append([]reply{{calls: []domain.Item{call("c1", tool.Name, args)}}}, h.gw.plan[min(1, len(h.gw.plan)):]...)
	if len(h.gw.plan) == 1 {
		h.gw.plan = append(h.gw.plan, reply{text: "done"})
	}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{tool}
	return h.run(req)
}

// A mock tool's answer is a generated one: in a replay whose session names
// a scenario, the generator is steered by it as an intercept's generate is
// (docs/2026-10-21-design-eval.md §5.3 "generate": the tool's description, the
// arguments, its output schema and the case's scenario note).
func TestAMockToolsAnswerIsSteeredByTheSessionsScenario(t *testing.T) {
	h := newHarness(t)
	h.ses.Params = json.RawMessage(`{"scenario":"the order shipped late"}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "lookup_order", `{"id":"o-7"}`)}}, {text: `{"id":"o-7","status":"shipped"}`}, {text: "It shipped."}}
	runOneCallArgs(h, mockTool(), `{"id":"o-7"}`)
	reqs := h.gw.requests()
	require.Len(t, reqs, 3)
	assert.Equal(t, model.FormatJSON, reqs[1].Format)
	assert.Contains(t, texts(reqs[1].Items)[0], "Scenario: the order shipped late")
	assert.Equal(t, domain.InterceptGenerate, resultOf(t, h, "c1").Arbor.Intercepted)
}

// A client tool's before runs when the client's answer arrives, not when
// the call is held: the client is handed the model's arguments unchanged,
// and after is given before's arguments with the answer.
func TestAClientToolsBeforeRunsWhenItsAnswerArrives(t *testing.T) {
	h := newHarness(t)
	var befores int
	var afterArgs []string
	pick := slotTool(domain.ClientToolTo{}, time.Minute)
	pick.Before = func(_ context.Context, _ domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
		befores++
		var in map[string]any
		_ = json.Unmarshal(args, &in)
		in["region"] = "eu"
		return json.Marshal(in)
	}
	pick.After = func(_ context.Context, _ domain.ToolCall, result, args json.RawMessage) (json.RawMessage, error) {
		afterArgs = append(afterArgs, string(args))
		return result, nil
	}
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{pick}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "pick_delivery_slot", `{"day":"friday"}`)}}}
	res := h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"pick"}`)})))
	out := outboxOf(res, domain.OutboxCallWaiting)
	require.Len(t, out, 1)
	var waiting struct {
		Arguments json.RawMessage `json:"arguments"`
	}
	require.NoError(t, json.Unmarshal(out[0].Payload, &waiting))
	assert.JSONEq(t, `{"day":"friday"}`, string(waiting.Arguments), "the client is handed the model's arguments")
	assert.Zero(t, befores, "nothing runs before until the answer arrives")
	h.settle(res)

	h.gw.plan = []reply{{text: "ok"}}
	h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"9am"},"by":"ada"}`)})))
	assert.Equal(t, 1, befores, "before ran once, over the answer")
	require.Len(t, afterArgs, 1)
	assert.JSONEq(t, `{"day":"friday","region":"eu"}`, afterArgs[0], "after is given before's arguments")
	assert.JSONEq(t, `{"slot":"9am"}`, resultsOf(h.journaled())["c1"])
}
