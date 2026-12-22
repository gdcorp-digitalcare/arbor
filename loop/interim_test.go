package loop_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// D1 (docs/2026-10-04-report-live-rpg-kernel.md): a model's prose in a response
// that also calls tools is delivered, as an interim reply, before the tools
// run, unless the settings say loop.interim_text: drop.

// replies is every `reply` outbox entry the run sent, the checkpoints'
// first, in order: {text, interim?}.
func (h *harness) replies(res domain.LoopResult) []map[string]any {
	var sends []domain.Send
	for _, c := range h.checkpoints {
		sends = append(sends, c.sends...)
	}
	sends = append(sends, res.Send...)
	var out []map[string]any
	for _, e := range domain.SentOutbox(sends) {
		if e.Kind == "reply" {
			var p map[string]any
			_ = json.Unmarshal(e.Payload, &p)
			out = append(out, p)
		}
	}
	return out
}

// interimCheckpoint is the index of the checkpoint carrying the interim
// reply, -1 for none.
func (h *harness) interimCheckpoint() int {
	for i, c := range h.checkpoints {
		for _, e := range domain.SentOutbox(c.sends) {
			if e.Kind == "reply" {
				return i
			}
		}
	}
	return -1
}

func TestTextBesideAHeldClientCallIsDeliveredBeforeTheTurnEndsHeld(t *testing.T) {
	h := newHarness(t)
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"I open the door","speaker":{"participant":"p1","role":"player"}}`)}))
	req.Tools = []domain.LoopTool{slotTool(domain.ClientToolTo{}, 10*time.Minute)}
	h.gw.plan = []reply{{text: "The door groans open. Roll for it.", calls: []domain.Item{call("c1", "pick_delivery_slot", `{"day":"friday"}`)}}, {text: "never asked"}}
	res := h.run(req)
	heldOf(t, res)
	assert.Equal(t, []map[string]any{{"text": "The door groans open. Roll for it.", "interim": true}}, h.replies(res))
	assert.Empty(t, res.Reply, "the turn ends held, with no final reply")
	i := h.interimCheckpoint()
	require.GreaterOrEqual(t, i, 0, "the interim reply commits with a checkpoint")
	assert.True(t, h.checkpoints[i].model, "with the model response that carries it, before any call's result")
}

func TestTextBesideAToolCallIsDeliveredAndTheFinalReplyFollows(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "Let me check the time.", calls: []domain.Item{call("c1", "get_time", `{}`)}}, {text: "It is noon."}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"time?"}`)})))
	assert.Equal(t, []map[string]any{{"text": "Let me check the time.", "interim": true}}, h.replies(res))
	assert.Equal(t, "It is noon.", res.Reply, "the final reply is the host's to emit, as today")
}

func TestInterimTextDropRestoresTheOldBehaviour(t *testing.T) {
	h := newHarness(t)
	h.ses.Params = json.RawMessage(`{"loop":{"interim_text":"drop"}}`)
	h.gw.plan = []reply{{text: "Let me check the time.", calls: []domain.Item{call("c1", "get_time", `{}`)}}, {text: "It is noon."}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"time?"}`)})))
	assert.Empty(t, h.replies(res))
	assert.Equal(t, "It is noon.", res.Reply)
}

// The interim text goes through the leaked-call guard like a final reply.
func TestInterimTextIsScreenedForLeakedCalls(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: `Checking. <tool_call>{"name":"get_time"}</tool_call>`, calls: []domain.Item{call("c1", "get_time", `{}`)}}, {text: "Noon."}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"time?"}`)})))
	got := h.replies(res)
	require.Len(t, got, 1)
	assert.NotContains(t, got[0]["text"], "tool_call")
}

// A child's reply is its report: its prose beside a call is not a report,
// so nothing is delivered for it.
func TestAChildsInterimTextIsNotAReport(t *testing.T) {
	h := newHarness(t)
	h.agent.ParentID = "p1"
	h.gw.plan = []reply{{text: "Looking.", calls: []domain.Item{call("c1", "get_time", `{}`)}}, {text: "Noon."}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"time?"}`)})))
	assert.Empty(t, h.replies(res))
}

// A resumed turn does not deliver the same interim text twice: it rode the
// model response's own commit, which a resume never makes again.
func TestAResumedTurnDoesNotDeliverTheInterimTextTwice(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "Let me check the time.", calls: []domain.Item{call("c1", "get_time", `{}`)}}, {text: "never committed"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"time?"}`)})))
	require.Equal(t, 0, h.interimCheckpoint(), "the first checkpoint is the model response with its interim reply")
	tc := h.crashAfter(1)
	h.gw.plan = []reply{{text: "It is noon."}}
	res := h.run(h.request(tc))
	assert.Equal(t, "It is noon.", res.Reply)
	assert.Empty(t, h.replies(res), "the resumed turn delivers no interim text again")
}

// N6 of docs/2026-10-05-report-live-rpg-kernel-third.md (defect pass D3): a reply after
// a held call resumes repeated the reply beside the call word for word.
// The window a held call's answer resumes with ends on the call and its
// result, never on the earlier reply: answered; on the guard's retry (its
// last assistant word is the reply it discarded, then the note); and
// resumed after a crash past the result's checkpoint.
func TestTheWindowAHeldCallResumesWithDoesNotEndOnTheEarlierReply(t *testing.T) {
	const earlier = "The door groans open. Roll for it."
	for _, tc := range []struct {
		name  string
		plan  []reply
		crash bool
	}{
		{name: "answered", plan: []reply{{text: "Weak hit."}}},
		{name: "retried", plan: []reply{{text: `Rolling. <pick_delivery_slot>{"day":"x"}</pick_delivery_slot>`}, {text: "Weak hit."}}},
		{name: "crashed after the result", plan: []reply{{text: "never committed"}}, crash: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			req := func(a domain.Activation) domain.LoopRequest {
				q := h.request(a)
				q.Tools = []domain.LoopTool{slotTool(domain.ClientToolTo{}, 10*time.Minute)}
				return q
			}
			h.gw.plan = []reply{{text: earlier, calls: []domain.Item{call("c1", "pick_delivery_slot", `{"day":"friday"}`)}}}
			h.settle(h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"I open the door","speaker":{"participant":"p1","role":"player"}}`)}))))
			h.gw.plan = tc.plan
			res := h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"roll":7},"by":"ada"}`)})))
			if tc.crash {
				resumed := h.crashAfter(1) // the result's checkpoint, not the reply's
				h.gw.plan = []reply{{text: "Weak hit."}}
				res = h.run(req(resumed))
			}
			assert.Equal(t, "Weak hit.", res.Reply)
			rq := h.gw.requests()
			require.GreaterOrEqual(t, len(rq), 2)
			for k, q := range rq[1:] {
				items := q.Items
				require.GreaterOrEqual(t, len(items), 2)
				if tc.name == "retried" && k == 1 {
					var last domain.Item
					for _, it := range items {
						if it.Kind() == domain.ItemMessage && it.Role == domain.RoleAssistant {
							last = it
						}
					}
					assert.NotEqual(t, earlier, last.Text(), "the retry's last assistant word is the reply it discarded")
					assert.Equal(t, domain.RoleSystem, items[len(items)-1].Role, "then the guard's note")
					continue
				}
				assert.Equal(t, domain.ItemFunctionCallResult, items[len(items)-1].Kind(), "request %d ends on the call's result", k+1)
				assert.Equal(t, domain.ItemFunctionCall, items[len(items)-2].Kind())
			}
		})
	}
}
