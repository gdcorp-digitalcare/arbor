package loop_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// model.md §7.2 "The step is the only unit" (decided 2026-10-03): a step
// whose calls end the turn (join, a call held for approval) is the turn's
// final step. The loop does not checkpoint it: its results go to the host's
// final commit (LoopResult.FinalEntries) together with everything its calls
// staged, so nothing waits for "the end of the turn" after a committed step.

// resultIDs is the call ids of the function_call_result items in raws.
func resultIDs(t *testing.T, raws []json.RawMessage) []string {
	t.Helper()
	var out []string
	for _, raw := range raws {
		var it domain.Item
		require.NoError(t, json.Unmarshal(raw, &it), string(raw))
		if it.Kind() == domain.ItemFunctionCallResult {
			out = append(out, it.CallID)
		}
	}
	return out
}

// checkpointed is the call ids whose results a (non-final) checkpoint
// journaled.
func (h *harness) checkpointed() []string {
	h.t.Helper()
	var out []string
	for _, c := range h.checkpoints {
		if c.final {
			continue
		}
		var raws []json.RawMessage
		require.NoError(h.t, json.Unmarshal(c.entries, &raws))
		out = append(out, resultIDs(h.t, raws)...)
	}
	return out
}

func TestAJoinMakesItsStepFinalWithItsRecordAndWake(t *testing.T) {
	h := newHarness(t, childrenOf("k1"))
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}},
		{calls: []domain.Item{call("c2", "echo", `{"text":"y"}`), call("c3", "join", `{"child_ids":["k1"],"timeout_seconds":30}`)}},
		{text: "never asked"},
	}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))

	assert.Len(t, h.gw.requests(), 2, "the model is not asked past the join")
	assert.Equal(t, []string{"c1"}, h.checkpointed(), "step 1's result is checkpointed; the join's step is not")
	assert.Equal(t, []string{"c2", "c3"}, resultIDs(t, res.FinalEntries), "every call of the join's response runs; their results are the final step's")
	assert.EqualValues(t, 2, res.FinalMeter.Get(domain.CounterToolCalls), "the final step's calls are counted with it")
	assert.Len(t, domain.CallsOf(mustMarshal(t, res.FinalEntries)), 2, "and costed on their results")

	join, pending := domain.JoinOf(res.State)
	require.True(t, pending, "the join's record is in the final step's state")
	assert.Equal(t, []string{"k1"}, join.Children)
	wakes := joinWakes(messagesOf(res.Send))
	require.Len(t, wakes, 1, "its deadline wake is in the final step's messages")
	assert.Equal(t, join.ID, joinOfWake(t, wakes[0]))
}

func TestAHeldCallMakesItsStepFinalWithTheHold(t *testing.T) {
	h := newHarness(t)
	res := pauseAtWipe(t, h, &ran{}) // note runs, wipe is held, note2 waits

	assert.Empty(t, h.checkpointed(), "no result of the held step is checkpointed")
	assert.Equal(t, []string{"c1"}, resultIDs(t, res.FinalEntries), "the call before the held one is answered in the final step")
	_, held := domain.ApprovalOf(res.State)
	assert.True(t, held, "the hold is in the final step's state")
	require.Len(t, outboxOf(res, domain.OutboxCallWaiting), 1)
	var requested int
	for _, n := range res.Notes {
		if n.Type == domain.LoopNoteType(domain.LedgerEventApprovalRequested) {
			requested++
		}
	}
	assert.Equal(t, 1, requested, "approval_requested commits with the final step: the loop's note")
	timeouts := 0
	for _, m := range messagesOf(res.Send) {
		if _, ok := domain.IsCallTimeout(m); ok {
			timeouts++
		}
	}
	assert.Equal(t, 1, timeouts, "and its timeout wake")
}

// close does not end the turn (the model answers after it), so its step is
// not final; its terminates commit with its result, never later.
func TestACloseCommitsItsTerminatesWithItsResult(t *testing.T) {
	rows := agentList{{ID: "c1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("k1", "close", `{"child_ids":["c1"]}`)}}, {text: "closed it"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Equal(t, "closed it", res.Reply)
	cp := h.checkpointOf("k1")
	assert.False(t, cp.final)
	assert.Equal(t, []string{"c1"}, cp.terminate)
	assert.Empty(t, terminatesOf(res.Send), "nothing is left for the end of the turn")
}

// The resume rule (model.md §7.2): continue from the last committed step.

// A lost join step leaves the join call unanswered: resume answers it (join
// is idempotent), and that step ends the turn, final, with the record and
// the wake. Nothing is replayed; the model is not asked.
func TestResumingALostJoinStepAnswersTheJoinAndEndsTheTurn(t *testing.T) {
	h := newHarness(t, childrenOf("k1"))
	tc := h.crashed(`[{"type":"message","role":"user","content":"ask k1"},{"type":"function_call","callId":"j1","name":"join","status":"completed","arguments":"{\"child_ids\":[\"k1\"]}"}]`)
	tc.Agent.Modules = map[string]json.RawMessage{domain.ModuleSubagents: json.RawMessage(`{"templates":[{"template":"researcher"}]}`)}
	h.gw.plan = []reply{{text: "never asked"}}
	res := h.run(h.request(tc))
	assert.Empty(t, h.gw.requests(), "no model call")
	assert.Equal(t, []string{"j1"}, resultIDs(t, res.FinalEntries))
	assert.Empty(t, h.checkpointed())
	_, pending := domain.JoinOf(res.State)
	assert.True(t, pending)
	assert.Len(t, joinWakes(messagesOf(res.Send)), 1)
}

// A lost hold leaves the held call unanswered: resume holds it again, never
// runs it.
func TestResumingALostHoldAsksAgain(t *testing.T) {
	h := newHarness(t)
	r := &ran{}
	tc := h.crashed(`[{"type":"message","role":"user","content":"wipe d1"},{"type":"function_call","callId":"c1","name":"note","status":"completed","arguments":"{}"},{"type":"function_call","callId":"c2","name":"wipe","status":"completed","arguments":"{\"disk\":\"d1\"}"}]`)
	h.gw.plan = []reply{{text: "never asked"}}
	res := h.run(h.approvalReq(tc, r))
	assert.Empty(t, h.gw.requests(), "no model call")
	assert.Empty(t, r.list(), "note is not idempotent (outcome unknown); wipe waits")
	assert.Equal(t, []string{"c1"}, resultIDs(t, res.FinalEntries))
	ap, held := domain.ApprovalOf(res.State)
	require.True(t, held)
	assert.Equal(t, "c2", ap.CallID)
	assert.Len(t, outboxOf(res, domain.OutboxCallWaiting), 1)
}

// A lost final reply step (the model's reply journaled, its row never
// committed) is re-emitted without a model call.
func TestResumingALostReplyReemitsItWithoutAModelCall(t *testing.T) {
	h := newHarness(t)
	tc := h.crashed(`[{"type":"message","role":"user","content":"hi"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hello there"}]}]`)
	h.gw.plan = []reply{{text: "never asked"}}
	res := h.run(h.request(tc))
	assert.Empty(t, h.gw.requests(), "no model call")
	assert.Equal(t, "Hello there", res.Reply)
	assert.Empty(t, h.checkpoints, "nothing is journaled again")
}
