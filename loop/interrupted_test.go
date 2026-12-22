package loop_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// A call in flight when its node died (started, no result recorded)
// follows its tool's interrupted setting (domain.ToolAnnotations.Interrupted,
// LoopTool.OnInterrupt): replay, unknown, ask or park. The default path
// needs nobody: read-only or idempotent replays, anything else reads
// "unknown".

// keyed records each run of its tools: the tool and the idempotency key
// (ToolCall.ID) it ran under.
type keyed struct {
	mu   sync.Mutex
	runs []string // "<tool>:<key>"
}

func (k *keyed) tool(name string, a domain.ToolAnnotations) domain.LoopTool {
	return domain.LoopTool{Name: name, Annotations: a, Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			k.mu.Lock()
			k.runs = append(k.runs, name+":"+call.ID())
			k.mu.Unlock()
			return json.RawMessage(`{"done":"` + name + `"}`), nil
		}}
}

func (k *keyed) list() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string(nil), k.runs...)
}

// lastOutput is what the model was last handed for callID.
func (h *harness) lastOutput(callID string) string {
	h.t.Helper()
	reqs := h.gw.requests()
	require.NotEmpty(h.t, reqs, "the model was called")
	return outputOf(reqs[len(reqs)-1].Items, callID)
}

// inFlight is the turn that resumes an epoch which journaled the response
// with calls and none of their results: each call was in flight.
func (h *harness) inFlight(calls ...domain.Item) domain.Activation {
	h.t.Helper()
	items := append([]domain.Item{domain.UserText("go")}, calls...)
	return h.crashed(string(mustMarshal(h.t, items)))
}

func (h *harness) withTools(tc domain.Activation, tools ...domain.LoopTool) domain.LoopRequest {
	q := h.request(tc)
	q.Tools = tools
	return q
}

// The two defaults, and an explicit setting over each.
func TestACallInFlightFollowsItsToolsSetting(t *testing.T) {
	cases := []struct {
		name   string
		ann    domain.ToolAnnotations
		replay bool
	}{
		{"destructive and idempotent: replays", domain.ToolAnnotations{Destructive: true, Idempotent: true}, true},
		{"read-only: replays", domain.ToolAnnotations{ReadOnly: true}, true},
		{"destructive, no setting: unknown", domain.ToolAnnotations{Destructive: true}, false},
		{"no annotations: unknown", domain.ToolAnnotations{}, false},
		{"idempotent, explicit unknown: does not replay", domain.ToolAnnotations{Idempotent: true, Interrupted: domain.InterruptUnknown}, false},
		{"mutative, explicit replay: replays", domain.ToolAnnotations{Interrupted: domain.InterruptReplay}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			slow := newSlowTool()
			tool := slow.tool("charge", c.ann)
			tc := crashWhileRunning(t, h, tool, slow)
			close(slow.release)
			h.gw.plan = []reply{{text: "carried on"}}
			res, err := h.engine.Run(context.Background(), h.withTools(tc, tool))
			require.NoError(t, err, "nothing parks")
			assert.Equal(t, "carried on", res.Reply)
			_, held := domain.HeldOf(res.State)
			assert.False(t, held, "nothing is held")
			if c.replay {
				assert.Equal(t, []string{"k1", "k1"}, slow.keysSeen(), "run again under the same call id and idempotency key")
				assert.JSONEq(t, `{"done":true}`, h.lastOutput("k1"), "the model reads the rerun's result")
				return
			}
			assert.Equal(t, []string{"k1"}, slow.keysSeen(), "never run again")
			out := h.lastOutput("k1")
			assert.Contains(t, out, loop.OutcomeUnknown)
			assert.Contains(t, out, "charge", "what was called")
			assert.Contains(t, out, "may or may not have taken effect")
			assert.Contains(t, out, "before", "check before repeating it")
		})
	}
}

// The unknown result says what was called, with its arguments in short.
func TestTheUnknownResultNamesTheCall(t *testing.T) {
	h := newHarness(t)
	k := &keyed{}
	tc := h.inFlight(call("k1", "charge", `{"customer":"c-42","amount":1200}`))
	h.gw.plan = []reply{{text: "checking"}}
	h.run(h.withTools(tc, k.tool("charge", domain.ToolAnnotations{})))
	out := h.lastOutput("k1")
	assert.Contains(t, out, "charge")
	assert.Contains(t, out, `\"customer\":\"c-42\"`, "the arguments, in short")
	assert.Empty(t, k.list())

	h = newHarness(t)
	long := `{"text":"` + strings.Repeat("x", 600) + `"}`
	tc = h.inFlight(call("k1", "charge", long))
	h.gw.plan = []reply{{text: "checking"}}
	h.run(h.withTools(tc, k.tool("charge", domain.ToolAnnotations{})))
	assert.Less(t, len(h.lastOutput("k1")), 600, "long arguments are cut")
}

// ---- ask -------------------------------------------------------------------------------

// askTurn crashes with charge (interrupted: ask) in flight and runs the
// resumed turn, committed as the runtime commits it: the interrupted call
// held as an approval.
func askTurn(t *testing.T, h *harness, k *keyed, ann domain.ToolAnnotations) (func(domain.Activation) domain.LoopRequest, domain.LoopResult) {
	t.Helper()
	ann.Interrupted = domain.InterruptAsk
	req := func(tc domain.Activation) domain.LoopRequest { return h.withTools(tc, k.tool("charge", ann)) }
	tc := h.inFlight(call("k1", "charge", `{"amount":1200}`))
	h.gw.plan = []reply{{text: "never asked"}}
	res := h.run(req(tc))
	h.settleAsCommitted(res)
	return req, res
}

// ask holds the interrupted call as an ordinary approval: the record, the
// approval's addressee (the tool's, else the request's default) and
// timeout, call_waiting with a reason that says why, approval_requested.
// Nothing runs and the model is not called.
func TestAnInterruptedCallThatAsksIsHeldAsAnApproval(t *testing.T) {
	for name, c := range map[string]struct {
		ann  domain.ToolAnnotations
		dflt *domain.CallAddressee
		want *domain.CallAddressee
	}{
		"the tool's addressee":     {ann: domain.ToolAnnotations{ApprovalTo: &domain.CallAddressee{Role: "gm"}}, dflt: &domain.CallAddressee{Operators: true}, want: &domain.CallAddressee{Role: "gm"}},
		"the request's default":    {dflt: &domain.CallAddressee{Operators: true}, want: &domain.CallAddressee{Operators: true}},
		"nobody named: any poster": {},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			k := &keyed{}
			ann := c.ann
			ann.Interrupted = domain.InterruptAsk
			tc := h.inFlight(call("k1", "charge", `{"amount":1200}`))
			q := h.withTools(tc, k.tool("charge", ann))
			q.ApprovalTo = c.dflt
			res := h.run(q)

			assert.Empty(t, k.list(), "not run again before anyone answers")
			assert.Empty(t, h.gw.requests(), "the model is not called")
			hs := heldOf(t, res)
			require.Len(t, hs.Calls, 1)
			hc := hs.Calls[0]
			assert.Equal(t, "k1", hc.CallID)
			assert.Equal(t, domain.HoldApproval, hc.Reason)
			assert.True(t, hc.Interrupted)
			assert.Equal(t, domain.InterruptedPrompt("charge"), hc.Prompt)
			assert.Equal(t, c.want, hc.To)
			assert.True(t, t0.Add(domain.DefaultApprovalTimeout).Equal(hc.ExpiresAt), "the approval's timeout")
			waiting := outboxOf(res, domain.OutboxCallWaiting)
			require.Len(t, waiting, 1)
			var sig map[string]any
			require.NoError(t, json.Unmarshal(waiting[0].Payload, &sig))
			assert.Equal(t, "approval", sig["reason"])
			assert.Equal(t, true, sig["interrupted"])
			assert.Contains(t, sig["prompt"], "in flight when the node restarted")
			req := eventsOf(res, h, domain.LedgerEventApprovalRequested)
			require.Len(t, req, 1)
			assert.Equal(t, true, req[0]["interrupted"])
			assert.Empty(t, resultsOf(h.journaled())["k1"], "no result is journaled")
		})
	}
}

// Approved: the call runs again, under the same call id and idempotency
// key, and the model reads its result.
func TestAnInterruptedCallApprovedRunsAgainUnderTheSameKey(t *testing.T) {
	h := newHarness(t)
	k := &keyed{}
	req, _ := askTurn(t, h, k, domain.ToolAnnotations{})
	h.gw.plan = []reply{{text: "charged"}}
	res := h.run(req(h.turn([]domain.Message{answer(h, 2, "k1", true, "")})))
	assert.Equal(t, []string{"charge:k1"}, k.list())
	assert.JSONEq(t, `{"done":"charge"}`, h.lastOutput("k1"))
	assert.Len(t, eventsOf(res, h, domain.LedgerEventApprovalGranted), 1)
	_, held := domain.HeldOf(res.State)
	assert.False(t, held)
	assert.Equal(t, "charged", res.Reply)
}

// gated is a tool that gates itself at run time, as a script handler does
// (`if (!ctx.approved) return ctx.needsApproval(...)`): it records each run
// with who approved it, and asks for approval whenever its handle carries none.
func (k *keyed) gated(name string, a domain.ToolAnnotations) domain.LoopTool {
	return domain.LoopTool{Name: name, Annotations: a, Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			ok, by, note := call.Approved()
			if !ok {
				return nil, call.NeedsApproval("the handler's own gate")
			}
			k.mu.Lock()
			k.runs = append(k.runs, name+":"+call.ID()+":"+by+":"+note)
			k.mu.Unlock()
			return json.RawMessage(`{"done":"` + name + `"}`), nil
		}}
}

// privilegedAnswer is an approval as the door stamps it for an operator or a
// service answering (domain.CallAnswer.ByPrivileged).
func privilegedAnswer(h *harness, seq int64, callID, note string) domain.Message {
	p, _ := json.Marshal(map[string]any{"subtype": "call_answer", "kind": "approve", "call_id": callID, "note": note, "by": "op-1", "by_privileged": true})
	return h.msg(seq, domain.KindClientEvent, string(p))
}

// An operator's (or a service's) yes to the rerun carries the approval: a
// handler that gates on its own approval proceeds, once, with the approver on
// its handle, and no second approval is asked for the call it just approved.
func TestAnInterruptedCallApprovedByAnOperatorCarriesItsApprovalToTheHandler(t *testing.T) {
	h := newHarness(t)
	k := &keyed{}
	ann := domain.ToolAnnotations{Interrupted: domain.InterruptAsk}
	req := func(tc domain.Activation) domain.LoopRequest { return h.withTools(tc, k.gated("charge", ann)) }
	tc := h.inFlight(call("k1", "charge", `{"amount":1200}`))
	h.gw.plan = []reply{{text: "never asked"}}
	first := h.run(req(tc))
	h.settleAsCommitted(first)
	require.Len(t, heldOf(t, first).Calls, 1)
	assert.Empty(t, k.list())

	h.gw.plan = []reply{{text: "charged"}}
	res := h.run(req(h.turn([]domain.Message{privilegedAnswer(h, 2, "k1", "go ahead")})))
	assert.Equal(t, []string{"charge:k1:op-1:go ahead"}, k.list(), "the handler ran once, carrying the approval")
	_, held := domain.HeldOf(res.State)
	assert.False(t, held, "no second approval is held")
	assert.Empty(t, eventsOf(res, h, domain.LedgerEventApprovalRequested), "no second approval requested")
	assert.JSONEq(t, `{"done":"charge"}`, h.lastOutput("k1"))
	assert.Equal(t, "charged", res.Reply)
}

// Any other answerer (a participant of the ask's role) was judged for the
// ask's audience alone: nothing is carried, the handler's own gate asks again
// for its own audience, and the call runs only on that answer.
func TestAnInterruptedCallApprovedByARoleCarriesNothingToTheHandler(t *testing.T) {
	h := newHarness(t)
	k := &keyed{}
	support := &domain.CallAddressee{Role: "support"}
	ann := domain.ToolAnnotations{Interrupted: domain.InterruptAsk, ApprovalTo: support}
	req := func(tc domain.Activation) domain.LoopRequest { return h.withTools(tc, k.gated("charge", ann)) }
	tc := h.inFlight(call("k1", "charge", `{"amount":1200}`))
	h.gw.plan = []reply{{text: "never asked"}}
	first := h.run(req(tc))
	h.settleAsCommitted(first)
	assert.Equal(t, support, heldOf(t, first).Calls[0].To, "the ask went to support")

	h.gw.plan = []reply{{text: "waiting"}}
	second := h.run(req(h.turn([]domain.Message{answer(h, 2, "k1", true, "support says yes")})))
	assert.Empty(t, k.list(), "the role's yes does not run the gated handler")
	hs := heldOf(t, second)
	require.Len(t, hs.Calls, 1)
	assert.False(t, hs.Calls[0].Interrupted, "the handler's own approval, asked for its audience")
	assert.Len(t, eventsOf(second, h, domain.LedgerEventApprovalRequested), 1)
	h.settleAsCommitted(second)

	h.gw.plan = []reply{{text: "charged"}}
	third := h.run(req(h.turn([]domain.Message{answer(h, 3, "k1", true, "the handler's audience says yes")})))
	assert.Equal(t, []string{"charge:k1:op-1:the handler's audience says yes"}, k.list(), "run once, on that answer")
	_, held := domain.HeldOf(third.State)
	assert.False(t, held)
	assert.Equal(t, "charged", third.Reply)
}

// A denial still reads unknown, and the handler never runs.
func TestAnInterruptedCallDeniedDoesNotRunTheGatedHandler(t *testing.T) {
	h := newHarness(t)
	k := &keyed{}
	ann := domain.ToolAnnotations{Interrupted: domain.InterruptAsk}
	req := func(tc domain.Activation) domain.LoopRequest { return h.withTools(tc, k.gated("charge", ann)) }
	tc := h.inFlight(call("k1", "charge", `{"amount":1200}`))
	h.gw.plan = []reply{{text: "never asked"}}
	h.settleAsCommitted(h.run(req(tc)))
	h.gw.plan = []reply{{text: "ok"}}
	h.run(req(h.turn([]domain.Message{answer(h, 2, "k1", false, "")})))
	assert.Empty(t, k.list())
	assert.Contains(t, h.lastOutput("k1"), loop.OutcomeUnknown)
}

// Denied, or timed out (a timeout is a denial): not run; the model reads
// the unknown result, with a note of why it was not run again.
func TestAnInterruptedCallDeniedOrTimedOutReadsUnknown(t *testing.T) {
	for name, c := range map[string]struct {
		msg  func(h *harness) domain.Message
		note string
		ev   string
	}{
		"denied": {func(h *harness) domain.Message { return answer(h, 2, "k1", false, "") }, "declined", domain.LedgerEventApprovalDenied},
		"timed out": {func(h *harness) domain.Message {
			return h.msg(2, domain.KindWake, `{"kind":"approval_timeout","call_id":"k1"}`)
		}, "nobody answered", domain.LedgerEventApprovalTimedOut},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			k := &keyed{}
			req, _ := askTurn(t, h, k, domain.ToolAnnotations{})
			h.gw.plan = []reply{{text: "I will check first"}}
			res := h.run(req(h.turn([]domain.Message{c.msg(h)})))
			assert.Empty(t, k.list(), "never run again")
			out := h.lastOutput("k1")
			assert.Contains(t, out, loop.OutcomeUnknown)
			assert.Contains(t, out, c.note)
			assert.Len(t, eventsOf(res, h, c.ev), 1)
			assert.Equal(t, "I will check first", res.Reply)
		})
	}
}

// The third answer: it already completed. With a result the model reads it
// as the call's result; without one it reads that the call completed. The
// call is not run.
func TestAnInterruptedCallAnsweredCompleted(t *testing.T) {
	t.Run("with its result", func(t *testing.T) {
		h := newHarness(t)
		k := &keyed{}
		req, _ := askTurn(t, h, k, domain.ToolAnnotations{})
		h.gw.plan = []reply{{text: "it went through"}}
		res := h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"k1","kind":"result","result":{"charged":1200},"by":"op-1"}`)})))
		assert.Empty(t, k.list())
		assert.JSONEq(t, `{"charged":1200}`, h.lastOutput("k1"))
		assert.Len(t, eventsOf(res, h, domain.LedgerEventCallAnswered), 1)
	})
	t.Run("its result not given", func(t *testing.T) {
		h := newHarness(t)
		k := &keyed{}
		req, _ := askTurn(t, h, k, domain.ToolAnnotations{})
		h.gw.plan = []reply{{text: "ok"}}
		h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"k1","kind":"result","result":null,"by":"op-1"}`)})))
		assert.Empty(t, k.list())
		out := h.lastOutput("k1")
		assert.Contains(t, out, "completed")
		assert.NotContains(t, out, loop.OutcomeUnknown)
	})
}

// A second answer in the answering batch settles nothing: the first decides
// (docs/held-calls.md H1); the door refuses one once the decision is
// committed (usecase's TestPostMessage_ASecondAnswerToAnInterruptedCallIsRefused).
func TestAnInterruptedCallAnsweredTwiceRunsOnce(t *testing.T) {
	h := newHarness(t)
	k := &keyed{}
	req, _ := askTurn(t, h, k, domain.ToolAnnotations{})
	h.gw.plan = []reply{{text: "charged"}}
	res := h.run(req(h.turn([]domain.Message{answer(h, 2, "k1", true, ""), answer(h, 3, "k1", false, "")})))
	assert.Equal(t, []string{"charge:k1"}, k.list())
	assert.Len(t, eventsOf(res, h, domain.LedgerEventApprovalGranted), 1)
	assert.Empty(t, eventsOf(res, h, domain.LedgerEventApprovalDenied))
}

// A second crash while the interrupted call is held (a turn that passed and
// crashed: a marker step) asks nothing again and takes no approval nobody
// gave (H25): the turn passes, the call still held, asked once.
func TestAnInterruptedCallHeldAcrossASecondCrashIsAskedOnce(t *testing.T) {
	h := newHarness(t)
	k := &keyed{}
	req, first := askTurn(t, h, k, domain.ToolAnnotations{Idempotent: true})
	require.Len(t, noted(first.Notes, domain.LedgerEventApprovalRequested), 1)

	tc := h.crashed(`[]`) // the pass's crash marker
	tc.Batch = []domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"hurry"}`)}
	h.gw.plan = []reply{{text: "never asked"}}
	res := h.run(req(tc))
	assert.Empty(t, k.list(), "not run: nobody approved")
	assert.Empty(t, h.gw.requests(), "the turn passes")
	assert.True(t, res.Passed)
	assert.Empty(t, eventsOf(res, h, domain.LedgerEventApprovalRequested), "not asked a second time")
	assert.Empty(t, eventsOf(res, h, domain.LedgerEventApprovalGranted))
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 1)
	assert.True(t, hs.Calls[0].Interrupted)
}

// ---- park ------------------------------------------------------------------------------

// park, chosen: the turn parks (conflict.parked: the runtime's
// parked_resume), the model not called, the call not run. After an
// operator's unpark the next turn hands the model the unknown result for
// the call and goes on: it does not park again.
func TestAParkedInterruptedCallReadsUnknownAfterTheUnpark(t *testing.T) {
	h := newHarness(t)
	k := &keyed{}
	tool := k.tool("wipe", domain.ToolAnnotations{Destructive: true, Interrupted: domain.InterruptPark})
	tc := h.inFlight(call("k1", "wipe", `{"disk":"d1"}`))
	_, err := h.engine.Run(context.Background(), h.withTools(tc, tool))
	require.Error(t, err)
	assert.Equal(t, domain.CodeParked, domain.CodeOf(err))
	assert.False(t, domain.IsRetryable(err))
	assert.Contains(t, err.Error(), "k1 (wipe)")
	assert.Empty(t, h.gw.requests())
	assert.Empty(t, k.list())

	tc = h.parkedAndBack(domain.ParkReasonResume, h.msg(5, domain.KindUserMsg, `{"text":"are you there?"}`))
	h.gw.plan = []reply{{text: "I will check the disk first"}}
	res, err := h.engine.Run(context.Background(), h.withTools(tc, tool))
	require.NoError(t, err, "it does not park again")
	assert.Empty(t, k.list(), "never run")
	out := h.lastOutput("k1")
	assert.Contains(t, out, loop.OutcomeUnknown)
	assert.Contains(t, out, "unparked")
	assert.Equal(t, "I will check the disk first", res.Reply)
}

// Without an unpark between (another turn meets the call again: there is
// no such turn while the actor is parked, but a resumed one before the
// park committed is), park parks again.
func TestAParkedInterruptedCallParksUntilAnUnpark(t *testing.T) {
	h := newHarness(t)
	k := &keyed{}
	tool := k.tool("wipe", domain.ToolAnnotations{Interrupted: domain.InterruptPark})
	tc := h.inFlight(call("k1", "wipe", `{}`))
	for i := 0; i < 2; i++ {
		_, err := h.engine.Run(context.Background(), h.withTools(tc, tool))
		require.Error(t, err)
		assert.Equal(t, domain.CodeParked, domain.CodeOf(err))
	}
	assert.Empty(t, k.list())
}

// ---- a mix -----------------------------------------------------------------------------

// Several calls in flight in one response, each by its own setting, in
// order: an idempotent one replays, a plain one reads unknown, an ask one
// is held for approval, a client tool's is held for its client again;
// the results journaled in call order, the holds in call order.
func TestSeveralCallsInFlightEachFollowTheirSetting(t *testing.T) {
	h := newHarness(t)
	k := &keyed{}
	tools := []domain.LoopTool{
		k.tool("book", domain.ToolAnnotations{Idempotent: true}),
		k.tool("note", domain.ToolAnnotations{}),
		k.tool("charge", domain.ToolAnnotations{Interrupted: domain.InterruptAsk}),
		slotTool(domain.ClientToolTo{}, 0),
		k.tool("lookup", domain.ToolAnnotations{ReadOnly: true, Interrupted: domain.InterruptUnknown}),
	}
	tc := h.inFlight(call("c1", "book", `{}`), call("c2", "note", `{}`), call("c3", "charge", `{}`), call("c4", "pick_delivery_slot", `{}`), call("c5", "lookup", `{}`))
	h.gw.plan = []reply{{text: "never asked"}}
	res := h.run(h.withTools(tc, tools...))

	assert.Equal(t, []string{"book:c1"}, k.list(), "only the replay runs")
	assert.Empty(t, h.gw.requests(), "calls are held: no model call")
	assert.Equal(t, []string{"c1", "c2", "c5"}, resultIDs(t, res.FinalEntries), "the answered calls, in call order")
	results := resultsOf(h.journaled())
	assert.JSONEq(t, `{"done":"book"}`, results["c1"])
	assert.Contains(t, results["c2"], loop.OutcomeUnknown)
	assert.Contains(t, results["c5"], loop.OutcomeUnknown)
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 2)
	assert.Equal(t, "c3", hs.Calls[0].CallID)
	assert.Equal(t, domain.HoldApproval, hs.Calls[0].Reason)
	assert.True(t, hs.Calls[0].Interrupted)
	assert.Equal(t, "c4", hs.Calls[1].CallID)
	assert.Equal(t, domain.HoldClient, hs.Calls[1].Reason)
}

// A park among them parks the turn before anything runs: no replay, no
// result journaled.
func TestAParkAmongSeveralCallsInFlightParksFirst(t *testing.T) {
	h := newHarness(t)
	k := &keyed{}
	tools := []domain.LoopTool{
		k.tool("book", domain.ToolAnnotations{Idempotent: true}),
		k.tool("wipe", domain.ToolAnnotations{Interrupted: domain.InterruptPark}),
		k.tool("erase", domain.ToolAnnotations{Interrupted: domain.InterruptPark}),
	}
	tc := h.inFlight(call("c1", "book", `{}`), call("c2", "wipe", `{}`), call("c3", "erase", `{}`))
	_, err := h.engine.Run(context.Background(), h.withTools(tc, tools...))
	require.Error(t, err)
	assert.Equal(t, domain.CodeParked, domain.CodeOf(err))
	assert.Contains(t, err.Error(), "c2 (wipe)")
	assert.Contains(t, err.Error(), "c3 (erase)", "the park names every call it stops on")
	assert.Empty(t, k.list())
	assert.Empty(t, h.checkpoints)
}

// A client tool's setting: unknown answers its call without holding it
// for the client again.
func TestAClientToolInFlightFollowsItsSetting(t *testing.T) {
	h := newHarness(t)
	tool := slotTool(domain.ClientToolTo{}, 0)
	tool.Annotations.Interrupted = domain.InterruptUnknown
	tc := h.inFlight(call("c1", "pick_delivery_slot", `{}`))
	h.gw.plan = []reply{{text: "asking again"}}
	res := h.run(h.withTools(tc, tool))
	_, held := domain.HeldOf(res.State)
	assert.False(t, held, "not held for the client")
	assert.Contains(t, h.lastOutput("c1"), loop.OutcomeUnknown)
}
