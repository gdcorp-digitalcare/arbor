package loop_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// ran records which tools ran, in order.
type ran struct {
	mu    sync.Mutex
	calls []string
}

func (r *ran) tool(name string, ann domain.ToolAnnotations) domain.LoopTool {
	return domain.LoopTool{Name: name, Annotations: ann, Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			r.mu.Lock()
			r.calls = append(r.calls, name)
			r.mu.Unlock()
			return json.RawMessage(`{"ran":"` + name + `"}`), nil
		}}
}

func (r *ran) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

// approvalReq is a request whose bundle tools are wipe and wipe2 (each
// needing approval) and note and note2 (ordinary).
func (h *harness) approvalReq(tc domain.Activation, r *ran) domain.LoopRequest {
	req := h.request(tc)
	req.Tools = []domain.LoopTool{
		r.tool("wipe", domain.ToolAnnotations{NeedsApproval: true}),
		r.tool("wipe2", domain.ToolAnnotations{NeedsApproval: true}),
		r.tool("note", domain.ToolAnnotations{}),
		r.tool("note2", domain.ToolAnnotations{}),
	}
	return req
}

// settle commits what the last run journaled as one finished turn and
// carries its state into the next, as the runtime would.
func (h *harness) settle(res domain.LoopResult) {
	h.t.Helper()
	raw, err := json.Marshal(h.journaled())
	require.NoError(h.t, err)
	h.commit(string(raw), true)
	h.checkpoints = nil
	if res.State != nil {
		h.agent.State = res.State
	}
}

func answer(h *harness, seq int64, callID string, approved bool, note string) domain.Message {
	p, _ := json.Marshal(map[string]any{"subtype": "approval", "call_id": callID, "approved": approved, "note": note, "by": "op-1"})
	return h.msg(seq, domain.KindClientEvent, string(p))
}

// operatorAnswer is answer from an operator answering as itself: the door
// stamps it privileged (domain.CheckCallAnswer).
func operatorAnswer(h *harness, seq int64, callID string, approved bool, note string) domain.Message {
	p, _ := json.Marshal(map[string]any{"subtype": "approval", "call_id": callID, "approved": approved, "note": note, "by": "op-1", "by_privileged": true})
	return h.msg(seq, domain.KindClientEvent, string(p))
}

// eventsOf is what the turn recorded of kind: the loop's notes of it (one
// of the loop's own kinds, domain.LoopEntries), else the facts it emitted.
func eventsOf(res domain.LoopResult, h *harness, kind string) []map[string]any {
	var out []map[string]any
	loopKind, _ := domain.IsLoopKind(kind)
	var evs []domain.LedgerEventInput
	if loopKind {
		evs = noted(res.Notes, kind)
	} else {
		evs = append(evs, domain.SentEvents(res.Send)...)
	}
	for _, c := range h.checkpoints {
		if c.final { // the final commit's are the result's
			continue
		}
		if loopKind {
			evs = append(evs, noted(c.notes, kind)...)
		} else {
			evs = append(evs, c.events...)
		}
	}
	for _, e := range evs {
		if e.Kind == kind {
			var m map[string]any
			_ = json.Unmarshal(e.Payload, &m)
			out = append(out, m)
		}
	}
	return out
}

func resultsOf(items []domain.Item) map[string]string {
	out := map[string]string{}
	for _, it := range items {
		if it.Kind() == domain.ItemFunctionCallResult {
			out[it.CallID] = it.OutputText()
		}
	}
	return out
}

// pauseAtWipe runs the first turn: note, wipe, note2 in one response.
func pauseAtWipe(t *testing.T, h *harness, r *ran) domain.LoopResult {
	t.Helper()
	h.gw.plan = []reply{
		{text: "On it.", calls: []domain.Item{call("c1", "note", `{}`), call("c2", "wipe", `{"disk":"d1"}`), call("c3", "note2", `{}`)}},
		{text: "never asked"},
	}
	return h.run(h.approvalReq(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"wipe d1"}`)}), r))
}

func TestACallNeedingApprovalPausesTheTurn(t *testing.T) {
	h := newHarness(t)
	r := &ran{}
	res := pauseAtWipe(t, h, r)

	assert.Equal(t, []string{"note"}, r.list(), "the call before it ran; it and the later one wait")
	assert.Len(t, h.gw.requests(), 1, "the model is not asked again")
	assert.Equal(t, "", res.Reply)
	assert.Equal(t, domain.ExitCompleted, res.Exit)
	items := h.journaled()
	assert.Equal(t, []string{"user", "assistant", "function_call", "function_call", "function_call", "function_call_result"}, kinds(items))
	assert.Equal(t, "c1", items[5].CallID, "only the earlier call has a result")

	ap, ok := domain.ApprovalOf(res.State)
	require.True(t, ok)
	assert.Equal(t, "c2", ap.CallID)
	assert.Equal(t, "wipe", ap.Tool)
	assert.JSONEq(t, `{"disk":"d1"}`, string(ap.Arguments))
	assert.True(t, t0.Equal(ap.RequestedAt))
	assert.True(t, t0.Add(domain.DefaultApprovalTimeout).Equal(ap.Deadline))

	out := outboxOf(res, domain.OutboxCallWaiting)
	require.Len(t, out, 1)
	assert.JSONEq(t, `{"call_id":"c2","tool":"wipe","reason":"approval","arguments":{"disk":"d1"},"agent_id":"a1","expires_at":"2026-09-30T13:00:00Z"}`, string(out[0].Payload))
	req := eventsOf(res, h, domain.LedgerEventApprovalRequested)
	require.Len(t, req, 1)
	assert.Equal(t, map[string]any{"call_id": "c2", "tool": "wipe"}, req[0])

	var wakes []domain.Message
	for _, m := range messagesOf(res.Send) {
		if id, ok := domain.IsCallTimeout(m); ok {
			assert.Equal(t, "c2", id)
			wakes = append(wakes, m)
		}
	}
	require.Len(t, wakes, 1, "one timeout wake")
	assert.True(t, t0.Add(domain.DefaultApprovalTimeout).Equal(wakes[0].DeliverAt))
	assert.Equal(t, "a1", wakes[0].ToAgent)
}

func TestTheApprovalTimeoutIsConfigurable(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.ApprovalTimeout = 10 * time.Minute })
	res := pauseAtWipe(t, h, &ran{})
	ap, ok := domain.ApprovalOf(res.State)
	require.True(t, ok)
	assert.True(t, t0.Add(10*time.Minute).Equal(ap.Deadline))
}

func TestTheApprovalExpiryCarriesNoSubMicrosecondPart(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.ApprovalTimeout = 10*time.Minute + 1500*time.Nanosecond })
	res := pauseAtWipe(t, h, &ran{})
	ap, ok := domain.ApprovalOf(res.State)
	require.True(t, ok)
	assert.Equal(t, ap.Deadline.Truncate(time.Microsecond), ap.Deadline, "no sub-microsecond part")
	assert.True(t, t0.Add(10*time.Minute+time.Microsecond).Equal(ap.Deadline), "the timeout cut to the microsecond")
}

func TestAnApprovedCallRunsThenTheLaterOnesThenTheModel(t *testing.T) {
	h := newHarness(t)
	r := &ran{}
	h.settle(pauseAtWipe(t, h, r))

	h.gw.plan = []reply{{text: "Wiped."}}
	res := h.run(h.approvalReq(h.turn([]domain.Message{answer(h, 2, "c2", true, "")}), r))
	assert.ElementsMatch(t, []string{"note", "wipe", "note2"}, r.list(), "the pending call and the later one ran (together, as one response's calls do)")
	assert.Equal(t, "Wiped.", res.Reply)
	_, pending := domain.ApprovalOf(res.State)
	assert.False(t, pending, "the record is cleared in the turn's state")
	require.NotNil(t, res.State)

	items := h.journaled()
	assert.Equal(t, []string{"function_call_result", "function_call_result", "assistant"}, kinds(items))
	assert.Equal(t, []string{"c2", "c3"}, []string{items[0].CallID, items[1].CallID})
	assert.JSONEq(t, `{"ran":"wipe"}`, items[0].OutputText())
	assert.NotEmpty(t, h.checkpoints[0].notes, "the decision commits before the call runs: the loop's note")
	assert.Equal(t, domain.LoopNoteType(domain.LedgerEventApprovalGranted), h.checkpoints[0].notes[0].Type)
	granted := eventsOf(res, h, domain.LedgerEventApprovalGranted)
	require.Len(t, granted, 1)
	assert.Equal(t, "c2", granted[0]["call_id"])
	assert.Equal(t, "op-1", granted[0]["by"])

	// the model saw a well-formed history and not the approval event
	seen := h.gw.requests()[1]
	assert.Equal(t, []string{"user", "assistant", "function_call", "function_call", "function_call", "function_call_result", "function_call_result", "function_call_result"}, kinds(seen.Items))
}

// A denial's text, which the model reads, says who denied: the operator
// (an operator or a service, the privileged class) or the participant the
// approval was asked of.
func TestADenialSaysWhoDenied(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer func(*harness, int64, string, bool, string) domain.Message
		want   string
	}{
		{"an operator", operatorAnswer, `{"error":"denied by the operator: too risky"}`},
		{"the participant", answer, `{"error":"denied by the participant: too risky"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			r := &ran{}
			h.settle(pauseAtWipe(t, h, r))
			h.gw.plan = []reply{{text: "Not wiping."}}
			h.run(h.approvalReq(h.turn([]domain.Message{c.answer(h, 2, "c2", false, "too risky")}), r))
			assert.JSONEq(t, c.want, resultsOf(h.journaled())["c2"])
		})
	}
}

func TestADeniedCallIsAnsweredWithoutRunning(t *testing.T) {
	h := newHarness(t)
	r := &ran{}
	h.settle(pauseAtWipe(t, h, r))

	h.gw.plan = []reply{{text: "Understood, not wiping."}}
	res := h.run(h.approvalReq(h.turn([]domain.Message{operatorAnswer(h, 2, "c2", false, "too risky")}), r))
	assert.Equal(t, []string{"note", "note2"}, r.list(), "wipe never ran; the later call still did")
	results := resultsOf(h.journaled())
	assert.JSONEq(t, `{"error":"denied by the operator: too risky"}`, results["c2"])
	assert.JSONEq(t, `{"ran":"note2"}`, results["c3"])
	assert.Equal(t, "Understood, not wiping.", res.Reply)
	_, pending := domain.ApprovalOf(res.State)
	assert.False(t, pending)
	denied := eventsOf(res, h, domain.LedgerEventApprovalDenied)
	require.Len(t, denied, 1)
	assert.Equal(t, map[string]any{"call_id": "c2", "by": "op-1", "note": "too risky"}, denied[0])
}

func TestATimedOutApprovalIsADenial(t *testing.T) {
	h := newHarness(t)
	r := &ran{}
	h.settle(pauseAtWipe(t, h, r))

	h.gw.plan = []reply{{text: "Nobody answered."}}
	wake := h.msg(2, domain.KindWake, `{"kind":"approval_timeout","call_id":"c2"}`)
	res := h.run(h.approvalReq(h.turn([]domain.Message{wake}), r))
	assert.Equal(t, []string{"note", "note2"}, r.list())
	assert.JSONEq(t, `{"error":"approval timed out"}`, resultsOf(h.journaled())["c2"])
	_, pending := domain.ApprovalOf(res.State)
	assert.False(t, pending)
	timedOut := eventsOf(res, h, domain.LedgerEventApprovalTimedOut)
	require.Len(t, timedOut, 1)
	assert.Equal(t, "c2", timedOut[0]["call_id"])
	for _, it := range h.gw.requests()[1].Items {
		assert.NotContains(t, it.Text(), "approval_timeout", "the wake is not shown to the model")
	}
}

func TestTwoApprovalsInOneResponseAreAskedOneAtATime(t *testing.T) {
	h := newHarness(t)
	r := &ran{}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "wipe", `{}`), call("c2", "wipe2", `{}`), call("c3", "note", `{}`)}}}
	res := h.run(h.approvalReq(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}), r))
	assert.Empty(t, r.list(), "the first call waits, and so does everything after it")
	ap, _ := domain.ApprovalOf(res.State)
	assert.Equal(t, "c1", ap.CallID)
	h.settle(res)

	// the first is approved: it runs, and the second asks in turn; a
	// message that waited with the answer is held for the model until then
	res = h.run(h.approvalReq(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"hurry"}`), answer(h, 3, "c1", true, "")}), r))
	assert.Equal(t, []string{"wipe"}, r.list())
	ap, ok := domain.ApprovalOf(res.State)
	require.True(t, ok)
	assert.Equal(t, "c2", ap.CallID)
	assert.Len(t, h.gw.requests(), 1, "the model waits until every call is answered")
	require.Len(t, outboxOf(res, domain.OutboxCallWaiting), 1)
	assert.Len(t, eventsOf(res, h, domain.LedgerEventApprovalGranted), 1)
	assert.Len(t, eventsOf(res, h, domain.LedgerEventApprovalRequested), 1)
	h.settle(res)

	h.gw.plan = []reply{{text: "Both done."}}
	res = h.run(h.approvalReq(h.turn([]domain.Message{answer(h, 4, "c2", true, "")}), r))
	assert.ElementsMatch(t, []string{"wipe", "wipe2", "note"}, r.list())
	assert.Equal(t, "Both done.", res.Reply)
	_, pending := domain.ApprovalOf(res.State)
	assert.False(t, pending)
	seen := h.gw.requests()[1]
	k := kinds(seen.Items)
	assert.Equal(t, []string{"function_call_result", "function_call_result", "function_call_result", "user"}, k[len(k)-4:])
	assert.Contains(t, seen.Items[len(seen.Items)-1].Text(), "hurry", "the held message reaches the model once every call is answered")
}

func TestMessagesThatWaitedFollowTheAnsweredCalls(t *testing.T) {
	h := newHarness(t)
	r := &ran{}
	h.settle(pauseAtWipe(t, h, r))

	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.approvalReq(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"hurry"}`), answer(h, 3, "c2", true, "")}), r))
	seen := h.gw.requests()[1]
	k := kinds(seen.Items)
	assert.Equal(t, []string{"function_call_result", "function_call_result", "user"}, k[len(k)-3:], "every call is answered before the waiting message")
	assert.Contains(t, seen.Items[len(seen.Items)-1].Text(), "hurry")
}

func TestAStaleApprovalTimeoutEndsTheTurnQuietly(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "never asked"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(5, domain.KindWake, `{"kind":"approval_timeout","call_id":"c2"}`)})))
	assert.Empty(t, h.gw.requests(), "the approval was answered before its deadline: nothing to say")
	assert.Equal(t, "", res.Reply)
}

// A crash after the decision committed (approved) and before the call's
// result did: the answer was consumed, so the reclaim treats the call as
// in flight under the ordinary resume rule, and the record is cleared.
func TestACrashWhileRunningAnApprovedCallResumesLikeAnyCrash(t *testing.T) {
	h := newHarness(t)
	r := &ran{}
	first := pauseAtWipe(t, h, r)
	h.settle(first)
	// the decision's checkpoint, as the runtime commits it: no entries, the
	// approval's note
	tc := h.crashedWithNotes(`[]`, decisionNote(domain.LedgerEventApprovalGranted, `{"call_id":"c2","by":"op-1"}`))
	tc.Agent.State = first.State
	h.gw.plan = []reply{{text: "after the crash"}}
	res := h.run(h.approvalReq(tc, r))
	assert.Equal(t, []string{"note"}, r.list(), "a mutative call in flight is never run twice")
	results := resultsOf(h.journaled())
	assert.Contains(t, results["c2"], loop.OutcomeUnknown)
	assert.Contains(t, results["c3"], loop.OutcomeUnknown)
	_, pending := domain.ApprovalOf(res.State)
	assert.False(t, pending)
	assert.Equal(t, "after the crash", res.Reply)
}

// Policy first: a call a guardrail blocks is refused before anyone is asked
// to approve it.
func TestAGuardrailBlockWinsOverApproval(t *testing.T) {
	h := newHarness(t)
	h.ses.Params = json.RawMessage(`{"guardrails":{"front":{"rules":[{"match":"wipe","action":"block","reason":"never wipe"}]}}}`)
	r := &ran{}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "wipe", `{}`), call("c2", "note", `{}`)}}, {text: "ok"}}
	res := h.run(h.approvalReq(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}), r))
	assert.Equal(t, []string{"note"}, r.list())
	assert.Contains(t, resultsOf(h.journaled())["c1"], "never wipe")
	_, pending := domain.ApprovalOf(res.State)
	assert.False(t, pending, "no approval is asked for")
	assert.Empty(t, outboxOf(res, domain.OutboxCallWaiting))
	assert.Empty(t, eventsOf(res, h, domain.LedgerEventApprovalRequested))
	assert.Equal(t, "ok", res.Reply)
}

// Guardrails judge a call once (model.md §6, §7.3c): a call that waited for
// approval was judged when the model made it (its warn is on the record with
// the approval request); the answering turn runs the approved call without
// judging it again, but the call counts against the turn's per-turn cap once.
func TestAnApprovedCallIsNotJudgedAgain(t *testing.T) {
	h := newHarness(t)
	h.ses.Params = json.RawMessage(`{"guardrails":{"front":{"rules":[{"match":"wipe","action":"warn","reason":"wipes are watched"}],"per_turn_cap":{"wipe":1}}}}`)
	r := &ran{}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "wipe", `{"disk":"d1"}`)}}}
	first := h.run(h.approvalReq(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}), r))
	w := audits(t, first, "guardrail.warn")
	require.Len(t, w, 1, "judged when the model made the call")
	assert.Equal(t, "c1", w[0]["call_id"])
	_, pending := domain.ApprovalOf(first.State)
	require.True(t, pending)
	h.settle(first)

	// approved: it runs unjudged; a second wipe the model then asks for is
	// over the cap of one, so the approved call counted once
	h.gw.plan = []reply{{calls: []domain.Item{call("c2", "wipe", `{"disk":"d2"}`)}}, {text: "done"}}
	res := h.run(h.approvalReq(h.turn([]domain.Message{answer(h, 2, "c1", true, "")}), r))
	assert.Equal(t, []string{"wipe"}, r.list(), "the approved call ran, the second did not")
	assert.Empty(t, audits(t, res, "guardrail.warn"), "the approved call is not warned again")
	assert.JSONEq(t, `{"ran":"wipe"}`, resultsOf(h.journaled())["c1"])
	assert.Contains(t, resultsOf(h.journaled())["c2"], "wipe may be called at most 1 times per turn")
	_, pending = domain.ApprovalOf(res.State)
	assert.False(t, pending, "the capped call is refused, not sent for approval")
	assert.Equal(t, "done", res.Reply)
}

// A rule the call already passed never blocks it once approved: here the
// registry tool's signature changed between the request and the answer.
func TestAnApprovedCallIsNotReblocked(t *testing.T) {
	pin := domain.SchemaHash(json.RawMessage(`{"type":"object"}`))
	g := domain.GuardrailsConfig{PinSignatures: true, Rules: []domain.GuardrailRule{{Match: "x.count", Action: domain.GuardApprove}}}
	h, n := guarded(t, g, map[string]string{"x.count": pin})
	first := h.guardedRun(reply{calls: []domain.Item{call("c1", "x.count", `{}`)}})
	_, pending := domain.ApprovalOf(first.State)
	require.True(t, pending)
	h.settle(first)
	raw, err := json.Marshal(domain.SessionParams{Guardrails: map[string]domain.GuardrailsConfig{"front": g}, Tools: map[string]string{"x.count": "0123456789abcdef"}})
	require.NoError(t, err)
	h.ses.Params = raw

	h.gw.plan = []reply{{text: "counted"}}
	req := h.request(h.turn([]domain.Message{answer(h, 2, "c1", true, "")}))
	req.ToolSelectors = []string{"x.*"}
	res := h.run(req)
	assert.Equal(t, 1, *n, "the approved call ran")
	assert.JSONEq(t, `{"n":1}`, resultsOf(h.journaled())["c1"])
	assert.Empty(t, audits(t, res, "guardrail.block"))
	assert.Equal(t, "counted", res.Reply)
}
