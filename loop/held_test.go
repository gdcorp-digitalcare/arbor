package loop_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Held calls beyond the declared approval (model.md §7.3c): a tool that
// asks for approval at run time, a client tool, and long-running external
// work. One mechanism: the call is held, a call_waiting signal goes out,
// the turn ends, and the answer resumes it.

// refunds is a refund tool that runs under 100 and asks over it; it
// records each invocation and what its handle said about approval.
type refunds struct {
	mu    sync.Mutex
	calls []string // "ran:<amount>" or "asked:<amount>"
	by    string
}

func (f *refunds) tool() domain.LoopTool {
	return domain.LoopTool{Name: "refund", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			var in struct {
				Amount int `json:"amount"`
			}
			_ = json.Unmarshal(args, &in)
			ok, by, _ := call.Approved()
			f.mu.Lock()
			defer f.mu.Unlock()
			if in.Amount > 100 && !ok {
				f.calls = append(f.calls, "asked")
				return nil, call.NeedsApproval("refund over $100")
			}
			f.calls, f.by = append(f.calls, "ran"), by
			return json.RawMessage(`{"refunded":true}`), nil
		}}
}

func (f *refunds) list() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func callAnswer(h *harness, seq int64, payload string) domain.Message {
	return h.msg(seq, domain.KindClientEvent, payload)
}

func heldOf(t *testing.T, res domain.LoopResult) domain.HoldState {
	t.Helper()
	hs, ok := domain.HeldOf(res.State)
	require.True(t, ok, "calls are held: %s", res.State)
	return hs
}

func TestAToolAsksForApprovalAtRunTime(t *testing.T) {
	h := newHarness(t)
	f := &refunds{}
	req := func(tc domain.Activation) domain.LoopRequest {
		r := h.request(tc)
		r.Tools = []domain.LoopTool{f.tool()}
		return r
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "refund", `{"amount":40}`), call("c2", "refund", `{"amount":250}`)}}, {text: "never asked"}}
	res := h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"refund both"}`)})))
	assert.ElementsMatch(t, []string{"ran", "asked"}, f.list(), "both ran; the one over 100 asked")
	assert.Len(t, h.gw.requests(), 1, "the turn ends on the hold")
	assert.Equal(t, []string{"c1"}, resultIDs(t, res.FinalEntries), "the small refund is answered, the large one waits")
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 1)
	c := hs.Calls[0]
	assert.Equal(t, domain.HeldCall{CallID: "c2", Tool: "refund", Reason: domain.HoldApproval, Arguments: json.RawMessage(`{"amount":250}`), Prompt: "refund over $100",
		Dynamic: true, RequestedAt: t0, ExpiresAt: t0.Add(domain.DefaultApprovalTimeout), Wake: timeoutWake(t, res.Send, "c2").ID}, c, "the record keeps its timeout wake's id")
	out := outboxOf(res, domain.OutboxCallWaiting)
	require.Len(t, out, 1)
	assert.JSONEq(t, `{"call_id":"c2","tool":"refund","reason":"approval","arguments":{"amount":250},"prompt":"refund over $100","agent_id":"a1","expires_at":"2026-09-30T13:00:00Z"}`, string(out[0].Payload))
	asked := eventsOf(res, h, domain.LedgerEventApprovalRequested)
	require.Len(t, asked, 1)
	assert.Equal(t, map[string]any{"call_id": "c2", "tool": "refund", "prompt": "refund over $100"}, asked[0])
	h.settle(res)

	// approved: the tool is invoked again, sees the approval, and runs
	h.gw.plan = []reply{{text: "Both refunded."}}
	res = h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c2","kind":"approve","by":"op-1"}`)})))
	require.Len(t, f.list(), 3)
	assert.Equal(t, "ran", f.list()[2], "invoked again, and it ran")
	assert.Equal(t, "op-1", f.by, "the handle carries who approved")
	assert.JSONEq(t, `{"refunded":true}`, resultsOf(h.journaled())["c2"])
	assert.Equal(t, "Both refunded.", res.Reply)
	_, held := domain.HeldOf(res.State)
	assert.False(t, held)
}

// A tool that asks again once it has been approved is a failed call: the
// model reads the error, nothing loops.
func TestAToolThatAsksAgainAfterApprovalFails(t *testing.T) {
	h := newHarness(t)
	nag := domain.LoopTool{Name: "nag", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			return nil, call.NeedsApproval("again")
		}}
	req := func(tc domain.Activation) domain.LoopRequest {
		r := h.request(tc)
		r.Tools = []domain.LoopTool{nag}
		return r
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "nag", `{}`)}}}
	h.settle(h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))))
	h.gw.plan = []reply{{text: "It would not run."}}
	res := h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c1","kind":"approve","by":"op-1"}`)})))
	assert.Contains(t, resultsOf(h.journaled())["c1"], "asked for approval again after it was approved")
	_, held := domain.HeldOf(res.State)
	assert.False(t, held)
	assert.Equal(t, "It would not run.", res.Reply)
}

// slotTool is a client tool: the loop never runs it.
func slotTool(to domain.ClientToolTo, timeout time.Duration) domain.LoopTool {
	return domain.LoopTool{Name: "pick_delivery_slot", Parameters: json.RawMessage(`{"type":"object","properties":{"day":{"type":"string"}}}`),
		RunsOnClient: true, Client: domain.ClientTool{To: to, Timeout: domain.Duration(timeout)}}
}

func TestAHeldCallExpiryCarriesNoSubMicrosecondPart(t *testing.T) {
	h := newHarness(t)
	q := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"deliver it","speaker":{"participant":"p1","role":"customer"}}`)}))
	q.Tools = []domain.LoopTool{slotTool(domain.ClientToolTo{}, 10*time.Minute+1500*time.Nanosecond)}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "pick_delivery_slot", `{"day":"friday"}`)}}}
	res := h.run(q)
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 1)
	exp := hs.Calls[0].ExpiresAt
	assert.Equal(t, exp.Truncate(time.Microsecond), exp, "no sub-microsecond part")
	assert.True(t, t0.Add(10*time.Minute+time.Microsecond).Equal(exp), "the timeout cut to the microsecond")
	wake := timeoutWake(t, res.Send, "c1")
	assert.Equal(t, exp, wake.DeliverAt, "the timeout wake is due at the expiry")
}

func TestAClientToolIsHeldForTheClientAndItsAnswerIsTheResult(t *testing.T) {
	h := newHarness(t)
	r := &ran{}
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{slotTool(domain.ClientToolTo{}, 10*time.Minute), r.tool("note", domain.ToolAnnotations{})}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "pick_delivery_slot", `{"day":"friday"}`), call("c2", "note", `{}`)}}, {text: "never asked"}}
	user := h.msg(1, domain.KindUserMsg, `{"text":"deliver it","speaker":{"participant":"p1","role":"customer"}}`)
	res := h.run(req(h.turn([]domain.Message{user})))
	assert.Equal(t, []string{"note"}, r.list(), "the call beside the client tool ran")
	assert.Equal(t, []string{"c2"}, resultIDs(t, res.FinalEntries))
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 1)
	assert.Equal(t, domain.HoldClient, hs.Calls[0].Reason)
	assert.Equal(t, &domain.CallAddressee{Participant: "p1"}, hs.Calls[0].To, "addressed to the speaker who woke the turn")
	assert.True(t, t0.Add(10*time.Minute).Equal(hs.Calls[0].ExpiresAt), "the tool's own timeout")
	out := outboxOf(res, domain.OutboxCallWaiting)
	require.Len(t, out, 1)
	assert.JSONEq(t, `{"call_id":"c1","tool":"pick_delivery_slot","reason":"client","arguments":{"day":"friday"},"to":{"participant":"p1"},"params":{"type":"object","properties":{"day":{"type":"string"}}},"agent_id":"a1","expires_at":"2026-09-30T12:10:00Z"}`, string(out[0].Payload))
	req0 := eventsOf(res, h, domain.LedgerEventCallRequested)
	require.Len(t, req0, 1)
	assert.Equal(t, "client", req0[0]["reason"])
	var wakes []domain.Message
	for _, m := range messagesOf(res.Send) {
		if id, ok := domain.IsCallTimeout(m); ok && id == "c1" {
			wakes = append(wakes, m)
		}
	}
	require.Len(t, wakes, 1)
	assert.Contains(t, string(wakes[0].Payload), `"kind":"call_timeout"`)
	h.settle(res)

	h.gw.plan = []reply{{text: "Friday at nine it is."}}
	res = h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"fri-09"},"by":"ada"}`)})))
	assert.Equal(t, []string{"note"}, r.list(), "nothing runs on the answer")
	assert.JSONEq(t, `{"slot":"fri-09"}`, resultsOf(h.journaled())["c1"])
	assert.Equal(t, "Friday at nine it is.", res.Reply)
	answered := eventsOf(res, h, domain.LedgerEventCallAnswered)
	require.Len(t, answered, 1)
	assert.Equal(t, map[string]any{"call_id": "c1", "tool": "pick_delivery_slot", "reason": "client", "to": map[string]any{"participant": "p1"}, "kind": "result", "by": "ada"}, answered[0],
		"the event names whom the call waited on: a participant's read keeps it for the addressee (model.md §4 \"What a participant reads\")")
	_, held := domain.HeldOf(res.State)
	assert.False(t, held)
}

func TestAClientToolsTimeoutIsAnErrorResult(t *testing.T) {
	h := newHarness(t)
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{slotTool(domain.ClientToolTo{Role: "customer"}, 0)}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "pick_delivery_slot", `{}`)}}}
	res := h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"deliver it"}`)})))
	hs := heldOf(t, res)
	assert.Equal(t, &domain.CallAddressee{Role: "customer"}, hs.Calls[0].To)
	assert.True(t, t0.Add(domain.DefaultHeldTimeout).Equal(hs.Calls[0].ExpiresAt))
	h.settle(res)

	h.gw.plan = []reply{{text: "I could not get a slot from you; I will pick one."}}
	res = h.run(req(h.turn([]domain.Message{h.msg(2, domain.KindWake, `{"kind":"call_timeout","call_id":"c1"}`)})))
	assert.JSONEq(t, `{"error":"timed out: the client did not answer in time"}`, resultsOf(h.journaled())["c1"])
	assert.Len(t, eventsOf(res, h, domain.LedgerEventCallTimedOut), 1)
	assert.Equal(t, "I could not get a slot from you; I will pick one.", res.Reply)
}

func TestExternalWorkIsHeldUntilItCompletes(t *testing.T) {
	h := newHarness(t)
	var token string
	export := domain.LoopTool{Name: "start_export", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			token = call.CompletionToken()
			_ = call.RecordEvent("ext.export_started", nil) // lands with the hold: a pending call keeps what it staged
			return nil, call.Pending("job-7", 30*time.Minute)
		}}
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{export}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "start_export", `{"format":"csv"}`)}}}
	res := h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"export"}`)})))
	hs := heldOf(t, res)
	c := hs.Calls[0]
	assert.Equal(t, domain.HoldExternal, c.Reason)
	assert.Equal(t, "job-7", c.Correlation)
	require.NotEmpty(t, token)
	assert.Equal(t, domain.HashCallToken(token), c.TokenHash, "the token is kept hashed")
	assert.NotContains(t, string(res.State), token)
	assert.True(t, t0.Add(30*time.Minute).Equal(c.ExpiresAt))
	out := outboxOf(res, domain.OutboxCallWaiting)
	require.Len(t, out, 1)
	assert.JSONEq(t, `{"call_id":"c1","tool":"start_export","reason":"external","correlation":"job-7","agent_id":"a1","expires_at":"2026-09-30T12:30:00Z"}`, string(out[0].Payload), "no arguments for external work")
	assert.Len(t, eventsOf(res, h, "ext.export_started"), 1, "what a pending call recorded commits with the step that holds it")
	h.settle(res)

	h.gw.plan = []reply{{text: "Your export is ready."}}
	res = h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c1","kind":"complete","result":{"url":"s3://x"},"by":"exporter"}`)})))
	assert.JSONEq(t, `{"url":"s3://x"}`, resultsOf(h.journaled())["c1"])
	assert.Equal(t, "Your export is ready.", res.Reply)
}

// Several held calls of one response are all asked; the turn resumes only
// when every one is answered, and the answers that are results commit
// together, ahead of the approved call's run.
func TestSeveralHeldCallsAreAskedTogether(t *testing.T) {
	h := newHarness(t)
	f := &refunds{}
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{f.tool(), slotTool(domain.ClientToolTo{}, 0)}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "refund", `{"amount":500}`), call("c2", "pick_delivery_slot", `{}`)}}}
	res := h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"refund and redeliver"}`)})))
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 2)
	assert.Equal(t, []string{"c1", "c2"}, []string{hs.Calls[0].CallID, hs.Calls[1].CallID}, "in call order")
	assert.Len(t, outboxOf(res, domain.OutboxCallWaiting), 2, "both are asked at once")
	h.settle(res)

	h.gw.plan = []reply{{text: "Refunded, and Friday it is."}}
	res = h.run(req(h.turn([]domain.Message{
		callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c2","kind":"result","result":{"slot":"fri"},"by":"ada"}`),
		callAnswer(h, 3, `{"subtype":"call_answer","call_id":"c1","kind":"approve","by":"op-1"}`),
	})))
	require.NotEmpty(t, h.checkpoints)
	first := h.checkpoints[0]
	assert.Contains(t, string(first.entries), `fri`, "the client's result commits first, with the decisions")
	kinds := map[string]bool{}
	for _, e := range notedFacts(first.notes) {
		kinds[e.Kind] = true
	}
	assert.True(t, kinds[domain.LedgerEventApprovalGranted] && kinds[domain.LedgerEventCallAnswered], "both decisions commit together: %v", kinds)
	results := resultsOf(h.journaled())
	assert.JSONEq(t, `{"refunded":true}`, results["c1"])
	assert.JSONEq(t, `{"slot":"fri"}`, results["c2"])
	assert.Equal(t, "Refunded, and Friday it is.", res.Reply)
}

// Waiting is the loop's (docs/2026-10-04-design-agent.md decision 1): the kernel wakes
// the agent for an answer to one of two held calls, and the turn passes. The
// answer is recorded in the state, nothing is journaled, both calls stay
// held, and the model is not asked; the second answer completes the record,
// and that turn applies both, as one claim with both answers did.
func TestAnAnswerToOneOfTwoPassesUntilTheOtherArrives(t *testing.T) {
	h := newHarness(t)
	f := &refunds{}
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{f.tool(), slotTool(domain.ClientToolTo{}, 0)}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "refund", `{"amount":500}`), call("c2", "pick_delivery_slot", `{}`)}}}
	h.settle(h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))))
	h.gw.plan = []reply{{text: "Refunded, and Friday it is."}}

	res := h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c2","kind":"result","result":{"slot":"fri"},"by":"ada"}`)})))
	assert.True(t, res.Passed, "the turn passes")
	assert.Len(t, h.gw.requests(), 1, "the model waits for every answer")
	assert.Empty(t, h.journaled(), "nothing is journaled by a pass")
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 2, "both calls stay held")
	require.Len(t, hs.Answers, 1, "the answer is recorded")
	assert.Equal(t, []string{"asked"}, f.list(), "nothing ran again")
	h.settle(res)

	res = h.run(req(h.turn([]domain.Message{callAnswer(h, 3, `{"subtype":"call_answer","call_id":"c1","kind":"approve","by":"op-1"}`)})))
	assert.False(t, res.Passed)
	results := resultsOf(h.journaled())
	assert.JSONEq(t, `{"refunded":true}`, results["c1"])
	assert.JSONEq(t, `{"slot":"fri"}`, results["c2"], "the recorded answer applies with the one that completed the record")
	assert.Len(t, h.gw.requests(), 2, "one model call, with every answer")
	assert.Equal(t, "Refunded, and Friday it is.", res.Reply)
	_, still := domain.HeldOf(res.State)
	assert.False(t, still, "the record is cleared")
}

// A user message while calls are held wakes the agent (the kernel holds
// nothing back) and the turn passes: the message waits with the record, and
// the model reads it once every call is answered.
func TestAMessageWhileCallsAreHeldPasses(t *testing.T) {
	h := newHarness(t)
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{slotTool(domain.ClientToolTo{}, 0)}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "pick_delivery_slot", `{}`)}}}
	h.settle(h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"deliver"}`)}))))
	h.gw.plan = []reply{{text: "Friday, and noted."}}
	res := h.run(req(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"also, ring the bell"}`)})))
	assert.True(t, res.Passed)
	assert.Len(t, h.gw.requests(), 1, "no model call")
	hs := heldOf(t, res)
	require.Len(t, hs.Items, 1, "the message waits with the record")
	h.settle(res)
	res = h.run(req(h.turn([]domain.Message{callAnswer(h, 3, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"fri"},"by":"ada"}`)})))
	require.Len(t, h.gw.requests(), 2)
	sent, err := json.Marshal(h.gw.requests()[1])
	require.NoError(t, err)
	assert.Contains(t, string(sent), "ring the bell", "the model reads the message once the call is answered")
	assert.Equal(t, "Friday, and noted.", res.Reply)
}

// A lost hold of a client tool's call leaves it unanswered: resume holds it
// for the client again, never runs it.
func TestResumingALostClientHoldAsksAgain(t *testing.T) {
	h := newHarness(t)
	tc := h.crashed(`[{"type":"message","role":"user","content":"deliver"},{"type":"function_call","callId":"c1","name":"pick_delivery_slot","status":"completed","arguments":"{}"}]`)
	h.gw.plan = []reply{{text: "never asked"}}
	q := h.request(tc)
	q.Tools = []domain.LoopTool{slotTool(domain.ClientToolTo{}, 0)}
	res := h.run(q)
	assert.Empty(t, h.gw.requests(), "no model call")
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 1)
	assert.Equal(t, domain.HoldClient, hs.Calls[0].Reason)
	assert.Len(t, outboxOf(res, domain.OutboxCallWaiting), 1)
}

// D8 (docs/2026-10-04-report-live-rpg-kernel.md): the timeout wake of a call that
// was answered arrives later, stale; it is consumed without a model call
// and without a reply.
func TestAStaleCallTimeoutWakeRunsNoModelCall(t *testing.T) {
	h := newHarness(t)
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{slotTool(domain.ClientToolTo{}, 10*time.Minute)}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "pick_delivery_slot", `{"day":"friday"}`)}}}
	user := h.msg(1, domain.KindUserMsg, `{"text":"deliver it","speaker":{"participant":"p1","role":"customer"}}`)
	res := h.run(req(h.turn([]domain.Message{user})))
	var wake domain.Message
	for _, m := range messagesOf(res.Send) {
		if id, ok := domain.IsCallTimeout(m); ok && id == "c1" {
			wake = m
		}
	}
	require.NotEmpty(t, wake.Kind, "the call's timeout wake was staged")
	h.settle(res)

	h.gw.plan = []reply{{text: "Friday at nine it is."}}
	res = h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"fri-09"},"by":"ada"}`)})))
	require.Equal(t, "Friday at nine it is.", res.Reply)
	h.settle(res)
	calls := len(h.gw.requests())

	h.clock.Advance(11 * time.Minute)
	wake.Seq = 3
	res = h.run(req(h.turn([]domain.Message{wake})))
	assert.Equal(t, calls, len(h.gw.requests()), "no model call for a stale timeout")
	assert.Empty(t, res.Reply)
	assert.Empty(t, h.replies(res), "and nothing said")
	assert.Equal(t, domain.ExitCompleted, res.Exit)
}

// settleWithState commits the run's journal as one final step with the
// state it ended with (the claimed state when it changed none), so the next
// claim reads it as the runtime's would: a held record a turn ended on is
// in the claimed state.
func (h *harness) settleWithState(res domain.LoopResult) {
	h.t.Helper()
	raw, err := json.Marshal(h.journaled())
	require.NoError(h.t, err)
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0)
	require.NoError(h.t, err)
	require.True(h.t, ok)
	st := res.State
	if st == nil {
		st = c.Agent.State
	}
	require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: domain.Step{Recorded: raw, Done: true, State: st}}, t0))
	require.NoError(h.t, h.coord.ReleaseLease(ctx, "a1", c.Agent.Epoch))
	h.agent.Epoch, h.agent.State, h.checkpoints = c.Agent.Epoch+1, st, nil
}

// docs/2026-10-04-design-agent.md §4 3c (defect pass D3): a mid-turn checkpoint's
// state starts from the claimed state (stepStateBase), so it carries the
// held record as claimed until the final step. That is what a crash in the
// answering turn resumes from (answerHeld: the calls left unanswered were
// approved and run, never asked again), and it is kept; but the messages
// that waited with the record were added to the window again even when the
// answering turn had journaled them before it crashed, so the model read
// them twice. A crash at each checkpoint of the answering turn (the
// answer's result; the waited message; a set_status result, which commits
// the state with the held record still in it): the message is read once.
func TestACrashInTheAnsweringTurnReadsTheWaitedMessagesOnce(t *testing.T) {
	for _, crashAt := range []int{1, 2, 3} {
		t.Run(strconv.Itoa(crashAt), func(t *testing.T) {
			h := newHarness(t)
			h.agent.ParentID = "p1" // set_status is a child's
			req := func(tc domain.Activation) domain.LoopRequest {
				q := h.request(tc)
				q.Tools = []domain.LoopTool{slotTool(domain.ClientToolTo{}, 10*time.Minute)}
				return q
			}
			h.gw.plan = []reply{{text: "Roll.", calls: []domain.Item{call("c1", "pick_delivery_slot", `{"day":"friday"}`)}}}
			h.settleWithState(h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"go"}`)}))))
			h.settleWithState(h.run(req(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"also, ring the bell"}`)}))))
			h.gw.plan = []reply{{calls: []domain.Item{call("t1", "set_status", `{"text":"rolling"}`)}}, {text: "never committed"}}
			h.run(req(h.turn([]domain.Message{callAnswer(h, 3, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"roll":7},"by":"ada"}`)})))
			require.Len(t, h.checkpoints, 4, "the answer's result, the waited message, set_status's result, the reply")
			_, held := domain.HeldOf(h.checkpoints[2].state)
			assert.True(t, held, "a mid-turn checkpoint carries the held record as claimed")

			tc := h.crashAfterAsCommitted(crashAt)
			h.gw.plan = []reply{{text: "Weak hit."}}
			res := h.run(req(tc))
			assert.Equal(t, "Weak hit.", res.Reply)
			rq := h.gw.requests()
			sent, err := json.Marshal(rq[len(rq)-1].Items)
			require.NoError(t, err)
			assert.Equal(t, 1, strings.Count(string(sent), "ring the bell"), "the waited message, once")
			_, held = domain.HeldOf(res.State)
			assert.False(t, held, "the final step clears the record")
		})
	}
}

// A beforeTurn that answers the turn whose batch completes a held record
// (defect pass P2): the batch never reached the loop, so the answer was
// journaled and never applied, and the call stayed unanswered. The SDK hands
// such a batch to the loop to settle (LoopRequest.Settle): the record is
// answered as on any turn, the result journaled with what waited, and the
// turn ends with no model call, the hook's answer its reply. The next model
// call sees the call with its result.
func TestASettleAppliesAHeldAnswerAndCallsNoModel(t *testing.T) {
	h := newHarness(t)
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{slotTool(domain.ClientToolTo{}, 0)}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "pick_delivery_slot", `{}`)}}}
	h.settle(h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"deliver"}`)}))))
	h.settle(h.run(req(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"also, ring the bell"}`)}))))
	require.Len(t, h.gw.requests(), 1)

	q := req(h.turn([]domain.Message{callAnswer(h, 3, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"fri"},"by":"ada"}`)}))
	q.Settle = true
	res := h.run(q)
	assert.Len(t, h.gw.requests(), 1, "no model call: the hook answered the turn")
	assert.False(t, res.Passed, "a turn, not a pass")
	assert.Empty(t, res.Reply, "the hook's answer is the reply, not the loop's")
	assert.JSONEq(t, `{"slot":"fri"}`, resultsOf(h.journaled())["c1"], "the call is settled with its result")
	assert.Contains(t, string(mustJSONT(t, h.journaled())), "ring the bell", "what waited with the record is journaled")
	_, held := domain.HeldOf(res.State)
	assert.False(t, held, "the record is cleared")
	assert.Len(t, eventsOf(res, h, domain.LedgerEventCallAnswered), 1)
	h.settle(res)

	h.gw.plan = []reply{{text: "Friday it is."}}
	res = h.run(req(h.turn([]domain.Message{h.msg(4, domain.KindUserMsg, `{"text":"and?"}`)})))
	assert.Equal(t, "Friday it is.", res.Reply)
	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, `{"slot":"fri"}`, outputOf(reqs[1].Items, "c1"), "the next model call sees the call with its result")
}
