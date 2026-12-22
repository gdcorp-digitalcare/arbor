package loop_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The loop withdraws the wakes it set once they can only arrive stale
// (Step.Withdraw): a held call's timeout when its answer is taken, an
// approval's when it is answered, a join's deadline when the join is met
// or moved. The ids are the loop's own, kept with the hold (HeldCall.Wake)
// and the join (JoinState.Wake).

// withdrawnBy is every id the turn withdrew: its checkpoints' and its
// final step's.
func withdrawnBy(h *harness, res domain.LoopResult) []string {
	var out []string
	for _, c := range h.checkpoints {
		out = append(out, c.withdraw...)
	}
	return append(out, res.Withdraw...)
}

// timeoutWake is the timeout wake of callID among sends.
func timeoutWake(t *testing.T, sends []domain.Send, callID string) domain.Message {
	t.Helper()
	for _, m := range messagesOf(sends) {
		if id, ok := domain.IsCallTimeout(m); ok && id == callID {
			return m
		}
	}
	t.Fatalf("no timeout wake for %s", callID)
	return domain.Message{}
}

func TestAnAnsweredClientCallWithdrawsItsTimeout(t *testing.T) {
	h := newHarness(t)
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{slotTool(domain.ClientToolTo{}, 10*time.Minute)}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "pick_delivery_slot", `{}`)}}}
	res := h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"deliver it"}`)})))
	wake := timeoutWake(t, res.Send, "c1")
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 1)
	assert.Equal(t, wake.ID, hs.Calls[0].Wake, "the hold keeps its wake's id")
	assert.Empty(t, withdrawnBy(h, res), "the asking turn withdraws nothing")
	h.settle(res)

	h.gw.plan = []reply{{text: "Friday."}}
	res = h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"fri"},"by":"ada"}`)})))
	assert.Equal(t, "Friday.", res.Reply)
	assert.Equal(t, []string{wake.ID}, withdrawnBy(h, res), "the answer's turn withdraws the call's timeout")
}

func TestAnAnsweredApprovalWithdrawsItsTimeout(t *testing.T) {
	for _, approved := range []bool{true, false} {
		h := newHarness(t)
		r := &ran{}
		first := pauseAtWipe(t, h, r)
		wake := timeoutWake(t, first.Send, "c2")
		h.settle(first)
		h.gw.plan = []reply{{text: "Done."}}
		res := h.run(h.approvalReq(h.turn([]domain.Message{answer(h, 2, "c2", approved, "")}), r))
		assert.Equal(t, []string{wake.ID}, withdrawnBy(h, res), "approved %v: the approval's timeout is withdrawn", approved)
	}
}

// A timed-out call withdraws its wake too: the wake is consumed in the same
// step, which makes the withdrawal nothing (the kernel's rule), and the
// timeout is what the model reads.
func TestATimedOutCallStillTimesOut(t *testing.T) {
	h := newHarness(t)
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{slotTool(domain.ClientToolTo{}, 0)}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "pick_delivery_slot", `{}`)}}}
	first := h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	wake := timeoutWake(t, first.Send, "c1")
	h.settle(first)
	h.gw.plan = []reply{{text: "I will pick one."}}
	wake.Seq = 2
	res := h.run(req(h.turn([]domain.Message{wake})))
	assert.JSONEq(t, `{"error":"timed out: the client did not answer in time"}`, resultsOf(h.journaled())["c1"])
	assert.Equal(t, "I will pick one.", res.Reply)
}

// A pass that records one answer of two withdraws that call's timeout and
// keeps the other's.
func TestAPassWithdrawsTheAnsweredCallsTimeoutOnly(t *testing.T) {
	h := newHarness(t)
	f := &refunds{}
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{f.tool(), slotTool(domain.ClientToolTo{}, 0)}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "refund", `{"amount":500}`), call("c2", "pick_delivery_slot", `{}`)}}}
	first := h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	w1, w2 := timeoutWake(t, first.Send, "c1"), timeoutWake(t, first.Send, "c2")
	h.settle(first)
	h.gw.plan = []reply{{text: "Both."}}
	res := h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c2","kind":"result","result":{"slot":"fri"},"by":"ada"}`)})))
	require.True(t, res.Passed)
	assert.Equal(t, []string{w2.ID}, withdrawnBy(h, res), "the answered call's timeout goes; the other's stays")
	h.settle(res)
	res = h.run(req(h.turn([]domain.Message{callAnswer(h, 3, `{"subtype":"call_answer","call_id":"c1","kind":"approve","by":"op-1"}`)})))
	assert.ElementsMatch(t, []string{w1.ID, w2.ID}, withdrawnBy(h, res), "the completing turn withdraws every call's (the recorded one's again: nothing)")
}

// A met join withdraws its deadline wake.
func TestAMetJoinWithdrawsItsDeadline(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
	h.gw.plan = []reply{{calls: spawnsAndJoin(false)}, {text: "Here are the three answers."}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"three questions"}`)})))
	var deadline domain.Message
	for _, m := range messagesOf(res.Send) {
		if domain.IsJoinTimeout(m) {
			deadline = m
		}
	}
	require.NotEmpty(t, deadline.ID)
	join, pending := domain.JoinOf(res.State)
	require.True(t, pending)
	assert.Equal(t, deadline.ID, join.Wake, "the join keeps its wake's id")
	var ids []string
	for _, sp := range spawnsOf(res.Send) {
		ids = append(ids, sp.Agent.ID)
	}
	h.settle(res)
	for i, id := range ids {
		res = h.run(h.request(h.turn([]domain.Message{childReport(h, int64(10+i), id)})))
		if i < len(ids)-1 {
			assert.Empty(t, withdrawnBy(h, res), "a report that leaves the join pending withdraws nothing")
			h.settle(res)
			continue
		}
		assert.Equal(t, []string{deadline.ID}, withdrawnBy(h, res), "the report that meets the join withdraws its deadline")
	}
}

// A join pushed later, or one that gains a child, takes a new wake: the
// old one is withdrawn with the step that sets the new one.
func TestAMovedJoinWithdrawsItsOldDeadline(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
	h.gw.plan = []reply{{calls: []domain.Item{
		call("s1", "spawn", `{"template":"researcher","task":"one","name":"one"}`),
		call("j1", "join", `{"child_ids":["one"]}`),
	}}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"one"}`)})))
	first, _ := domain.JoinOf(res.State)
	require.NotEmpty(t, first.Wake)
	h.settle(res)
	h.gw.plan = []reply{{calls: []domain.Item{
		call("s2", "spawn", `{"template":"researcher","task":"two","name":"two"}`),
		call("j2", "join", `{"child_ids":["two"]}`),
	}}}
	res = h.runAll(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"and two"}`)})))
	moved, pending := domain.JoinOf(res.State)
	require.True(t, pending)
	require.NotEqual(t, first.Wake, moved.Wake, "a new wake")
	assert.Equal(t, []string{first.Wake}, withdrawnBy(h, res), "the old one is withdrawn")
}
