package loop_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// Found by the 2026-10-02 soak (session 43f0c2c7, epochs 22 and 23): after a
// fold the compacting activation sees "summary + kept window", but the next
// activation walks back to the compaction item and stops there. The kept
// span was journaled in earlier epochs, i.e. *before* the compaction item, so
// the walk (cold or through the context cache) drops it: those items are
// neither in the summary (which covered only the folded prefix), nor in the
// stored span, nor in the window. In the soak, user turns 5–13 (nameservers,
// a pasted registrar email, the launch dates) vanished from every later
// request. §14: user turns are kept verbatim or recallable, never dropped.
func TestSoakCompactionKeptSpanSurvivesTheNextActivation(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Window = 4; c.Artifacts = arts })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	h.commit(turnRow(1), true) // epoch 3
	h.commit(turnRow(2), true) // epoch 4
	h.commit(turnRow(3), true) // epoch 5
	h.commit(turnRow(4), true) // epoch 6
	h.commit(turnRow(5), true) // epoch 7: 10 items > window 4 + slack 4
	h.gw.plan = []reply{{text: "Earlier: q1..q3 were asked."}, {text: "answer6"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"q6"}`)})))
	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	compacting := strings.Join(texts(reqs[1].Items), "|")
	require.Contains(t, compacting, "q5", "the compacting activation keeps the newest turns")

	// commit what the compacting activation journaled, as the runtime would
	var all []json.RawMessage
	for _, c := range h.checkpoints {
		var raws []json.RawMessage
		require.NoError(t, json.Unmarshal(c.entries, &raws))
		all = append(all, raws...)
	}
	h.commit(string(mustJSONT(t, all)), true)
	h.checkpoints = nil

	h.gw.plan = []reply{{text: "answer7"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(10, domain.KindUserMsg, `{"text":"q7"}`)})))
	reqs = h.gw.requests()
	require.Len(t, reqs, 3)
	next := strings.Join(texts(reqs[2].Items), "|")
	assert.Contains(t, next, "q6", "the compacting turn itself is walked")
	assert.Contains(t, next, "q5", "the kept span (journaled before the compaction item) must survive the next activation")
	assert.Contains(t, next, "a5")
}

// Found by the soak (pos 571, epoch 8): a researcher reports, finishes its
// turn and stays `running` (it is not closed). On the parent's next
// activation the children block says "awaiting report" for it, because
// `reported` is per-activation state, and a join on it waits for a report
// that will never come (the soak's turn 5 sat 60 s on the join's deadline;
// turn 17, 116 s).
func TestSoakChildReportedInAnEarlierActivationIsNotAwaited(t *testing.T) {
	ten := t0.Add(-10 * time.Minute)
	rows := agentList{{ID: "c1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, TurnCount: 1, LastTurnAt: &ten, CreatedAt: t0.Add(-20 * time.Minute)}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = []byte(`{"templates":[{"template":"researcher"}]}`)
	// The report arrived and was consumed in an earlier activation (journaled
	// as a user item from c1); the child is still running.
	h.commit(`[{"type":"message","role":"user","content":[{"type":"input_text","text":"the answer is 42"}],"arbor":{"kind":"child_report","from":"c1","seq":5}},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"42"}]}]`, true)

	tail := h.engine.ChildrenTail(context.Background(), h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"anything pending?"}`)})))
	assert.NotContains(t, tail, "awaiting report", "c1 reported in an earlier activation: %s", tail)

	h.gw.plan = []reply{{calls: []domain.Item{call("j1", "join", `{"child_ids":["c1"],"timeout_seconds":60}`)}}, {text: "done"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"anything pending?"}`)})))
	out := ""
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemFunctionCallResult && it.CallID == "j1" {
			out = string(it.Output)
		}
	}
	assert.Contains(t, out, "already reported", "a join on a child that reported in an earlier activation must not wait: %s", out)
}

// Found by the soak (pos 524–530, serve.log "notice for unknown agent"): a
// researcher called send with to="dana.k@example.org" and to="billing_department";
// both returned {"sent":true}, both committed as peer_msg rows addressed to
// agent ids that do not exist, and the model believed it had contacted the
// customer and a billing department. The delivery rule (§7.3b) is checked by
// the store only when the recipient exists (all three stores skip unknown ids
// in commit_step), so the tool must refuse an id that is not its parent, a
// child, or a peer.
func TestSoakSendToAnUnknownRecipientIsNotReportedAsSent(t *testing.T) {
	h := newHarness(t)
	h.agent.ParentID = "p1" // a child: send is offered for its parent
	h.gw.plan = []reply{{calls: []domain.Item{call("s1", "send", `{"to":"billing_department","text":"please send the statement"}`)}}, {text: "done"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"find out"}`)})))
	out := ""
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemFunctionCallResult && it.CallID == "s1" {
			out = string(it.Output)
		}
	}
	assert.NotContains(t, out, `\"sent\":true`, "a send to an agent that does not exist must not report success: %s", out)
}

// Found by the soak (epoch 47, the turn "Remind me what callback window I
// told you I prefer?"): between folds the window slides (windowKeep keeps the
// newest Window items), and the compaction item is the oldest item, so once
// the history passes the window it is the first thing dropped. The model then
// has neither the summary nor the items that slid out (they fold only at
// window + slack). In the soak the summary held "Tuesdays 3-5pm Pacific"; the
// request at epoch 47 began with an ordinary user turn and the model said
// "I do not see a callback window preference". The summary must head the
// history for as long as it is the newest fold.
func TestSoakSummaryStaysInTheWindowUntilTheNextFold(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Window = 4; c.Artifacts = arts })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	for i := 1; i <= 5; i++ {
		h.commit(turnRow(i), true)
	}
	h.gw.plan = []reply{{text: "Earlier: the callback window is Tuesdays."}, {text: "answer6"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"q6"}`)})))
	var all []json.RawMessage
	for _, c := range h.checkpoints {
		var raws []json.RawMessage
		require.NoError(t, json.Unmarshal(c.entries, &raws))
		all = append(all, raws...)
	}
	h.commit(string(mustJSONT(t, all)), true)
	h.checkpoints = nil
	// One more turn: the history after the summary is the 4 items the fold
	// kept, q6/a6 and q7/a7 = 8 items, past the window (4) and not past
	// window + slack (8). (This test first committed two more turns, counting
	// on the walk that #2 fixed, which dropped the kept 4; with them restored
	// a second turn makes 10 > 8 items, which is a fold, not a slide.)
	h.commit(turnRow(7), true)
	h.gw.plan = []reply{{text: "answer9"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(10, domain.KindUserMsg, `{"text":"q9"}`)})))
	reqs := h.gw.requests()
	last := reqs[len(reqs)-1]
	require.NotEmpty(t, last.Items)
	assert.Contains(t, last.Items[0].Text(), "callback window is Tuesdays", "the newest summary must head the request until the next fold: %v", texts(last.Items))
}

// Found by the soak (kill #4, session efeb4295, pos 2000–2018): the node was
// killed after the spawn results were journaled (e7s2–s4: {"child":"1078…"})
// but before the turn's final commit, which is the only commit that carries
// spawn effects (LoopResult.Spawns; CheckpointOpts has no effects). On
// reclaim the calls are answered, so nothing re-runs them: the three children
// never existed (no spawn event, no boot, no agent row), the model joined
// their ids, the join waited out its 2-minute deadline, and the model then
// claimed "partial information" it never received. §7.2: "effects land at the
// step boundary"; a resumed turn must not lose a journaled spawn.
func TestSoakResumedSpawnIsNotLost(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = []byte(`{"templates":[{"template":"researcher"}]}`)
	tc := h.crashed(`[{"type":"message","role":"user","content":"research x"},` +
		`{"type":"function_call","callId":"k1","name":"spawn","status":"completed","arguments":"{\"template\":\"researcher\",\"task\":\"x\"}"},` +
		`{"type":"function_call_result","callId":"k1","name":"spawn","status":"completed","output":"{\"child\":\"c-lost\"}"}]`)
	h.gw.plan = []reply{{calls: []domain.Item{call("j1", "join", `{"child_ids":["c-lost"],"timeout_seconds":60}`)}}, {text: "waiting"}}
	res := h.run(h.request(tc))
	var spawned []string
	for _, s := range spawnsOf(res.Send) {
		spawned = append(spawned, s.Agent.ID)
	}
	assert.Contains(t, spawned, "c-lost", "the journaled spawn's child must still be created after the resume (spawns: %v)", spawned)
}
