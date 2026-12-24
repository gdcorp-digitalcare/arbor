package loop_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// heldEvents are the child_event sends of a result whose event is "held".
func heldEvents(t *testing.T, res domain.LoopResult) []domain.ChildEvent {
	t.Helper()
	var out []domain.ChildEvent
	for _, s := range res.Send {
		if s.Type != string(domain.KindChildEvent) {
			continue
		}
		var ev domain.ChildEvent
		require.NoError(t, json.Unmarshal(s.Body, &ev))
		if ev.Event == domain.ChildEventHeld {
			assert.Equal(t, domain.ToNoOne, s.To, "a hold is a fact of the child's own; its spawn binding delivers it to the parent")
			out = append(out, ev)
		}
	}
	return out
}

func parentHoldRequest(h *harness, parent string, to *domain.CallAddressee) domain.LoopRequest {
	tool := domain.LoopTool{Name: "wipe", Annotations: domain.ToolAnnotations{NeedsApproval: true, ApprovalTo: to}, Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{"wiped":true}`), nil
		}}
	h.agent.ParentID = parent
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "wipe", `{"disk":"d1"}`)}}, {text: "never asked"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"wipe d1"}`)}))
	req.Tools = []domain.LoopTool{tool}
	return req
}

// A hold addressed to the parent tells the parent, in the step that holds
// it: one child_event "held" naming the call, its tool, the prompt and the
// arguments, so the parent can ask whoever it answers to.
func TestAHoldAddressedToTheParentIsToldToIt(t *testing.T) {
	h := newHarness(t)
	res := h.run(parentHoldRequest(h, "boss", &domain.CallAddressee{Parent: true}))

	require.Equal(t, &domain.CallAddressee{Parent: true}, heldTo(t, res.State))
	evs := heldEvents(t, res)
	require.Len(t, evs, 1)
	assert.Equal(t, "a1", evs[0].Child)
	require.NotNil(t, evs[0].Hold)
	assert.Equal(t, "c1", evs[0].Hold.CallID)
	assert.Equal(t, "wipe", evs[0].Hold.Tool)
	for _, s := range res.Send {
		if s.Type == string(domain.KindChildEvent) {
			assert.NotContains(t, string(s.Body), "d1", "the event carries no argument of the call")
			assert.NotContains(t, string(s.Body), "arguments")
			assert.NotContains(t, string(s.Body), "prompt")
		}
	}
}

// What is not addressed to the parent is not told to it: another
// addressee, none, and a root, which has no parent to tell (its hold
// waits for the operators).
func TestOnlyAHoldAddressedToTheParentIsToldToIt(t *testing.T) {
	for name, c := range map[string]struct {
		parent string
		to     *domain.CallAddressee
	}{
		"the operators": {"boss", &domain.CallAddressee{Operators: true}},
		"a role":        {"boss", &domain.CallAddressee{Role: "gm"}},
		"unaddressed":   {"boss", nil},
		"a root":        {"", &domain.CallAddressee{Parent: true}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			res := h.run(parentHoldRequest(h, c.parent, c.to))
			_, held := domain.HeldOf(res.State)
			require.True(t, held, "the call is held")
			assert.Empty(t, heldEvents(t, res))
		})
	}
}

// A tool that asks for approval itself (ws_push: its prompt says what the
// push carries) is addressed by the rule that allows it: `allow` with a `to`
// does not hold the call before it runs, and says whom its own approval
// waits on. Here the parent.
func TestAnAllowRuleAddressesTheApprovalAToolAsksFor(t *testing.T) {
	h := newHarness(t)
	h.agent.ParentID = "boss"
	h.ses.Params = json.RawMessage(`{"guardrails":{"front":{"rules":[{"match":"push","action":"allow","to":{"parent":true}}]}}}`)
	tool := domain.LoopTool{Name: "push", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			if ok, _, _ := call.Approved(); !ok {
				return nil, call.NeedsApproval("push branch b1 (3 files)")
			}
			return json.RawMessage(`{"pushed":true}`), nil
		}}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "push", `{}`)}}, {text: "never asked"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"push it"}`)}))
	req.Tools = []domain.LoopTool{tool}
	req.ApprovalTo = &domain.CallAddressee{Operators: true}
	res := h.run(req)

	assert.Equal(t, &domain.CallAddressee{Parent: true}, heldTo(t, res.State), "the rule's addressee, not the request's default")
	evs := heldEvents(t, res)
	require.Len(t, evs, 1)
	for _, s := range res.Send {
		if s.Type == string(domain.KindChildEvent) {
			assert.NotContains(t, string(s.Body), "b1 (3 files)", "the prompt is read through the relay, never in the event")
		}
	}
}

// heldEventFrom is a child's "held" child_event, as its spawn binding delivers it to the parent.
func heldEventFrom(h *harness, seq int64, from string) domain.Message {
	child := domain.Agent{ID: from, SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning}
	m := h.msg(seq, domain.KindChildEvent, string(domain.ChildEventPayload(child, domain.ChildEvent{Event: domain.ChildEventHeld,
		Hold: &domain.ChildHold{CallID: "c1", Tool: "ws_push"}})))
	m.FromAgent = from
	return m
}

// A child that holds a call addressed to its parent has not reported and has not failed: the event neither
// satisfies a pending join nor fails it, it is not what the parent's model reads as the child's end, and the
// child's real report afterwards still lands.
func TestAHeldEventNeitherSatisfiesNorFailsAJoin(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.agent.State = json.RawMessage(`{"arbor":{"join":{"id":"j1","children":["k1","k2"],"deadline":"2026-09-30T12:05:00Z"}}}`)

	res := h.run(h.request(h.turn([]domain.Message{heldEventFrom(h, 9, "k1")})))
	assert.Empty(t, h.gw.requests(), "the hold starts no model call")
	state := res.State
	if state == nil {
		state = h.agent.State // a turn that passed leaves the state as it was
	}
	join, pending := domain.JoinOf(state)
	require.True(t, pending, "the join is still pending")
	assert.Equal(t, []string{"k1", "k2"}, join.Children, "k1 is still awaited: it holds a call, it has not reported")
	cs, _ := domain.ChildrenOf(state)
	assert.Empty(t, cs.Reported, "no child is marked reported")
	assert.False(t, domain.WakesJoin(heldEventFrom(h, 9, "k1"), map[string]bool{"k1": true}), "a hold does not wake a join")
	h.settle(res)

	// its real report afterwards lands
	rep := h.msg(10, domain.KindChildReport, `{"text":"pushed"}`)
	rep.FromAgent = "k1"
	h.gw.plan = []reply{{text: "k1 is done; waiting for k2"}}
	res = h.run(h.request(h.turn([]domain.Message{rep})))
	join, pending = domain.JoinOf(res.State)
	require.True(t, pending)
	assert.Equal(t, []string{"k2"}, join.Children, "k1's report satisfied its place in the join")
}

// An allow rule's `to` fills in what a tool leaves open and overrides nothing: a tool whose own declaration
// names who answers its approval keeps that addressee, whatever an allow rule says. The rule cannot hand the
// tool's approval to someone the tool did not name (fail closed).
func TestAnAllowRuleDoesNotOverrideAToolsOwnAddressee(t *testing.T) {
	h := newHarness(t)
	h.agent.ParentID = "boss"
	h.ses.Params = json.RawMessage(`{"guardrails":{"front":{"rules":[{"match":"push","action":"allow","to":{"parent":true}}]}}}`)
	tool := domain.LoopTool{Name: "push", Parameters: json.RawMessage(`{"type":"object"}`),
		Annotations: domain.ToolAnnotations{ApprovalTo: &domain.CallAddressee{Operators: true}},
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			if ok, _, _ := call.Approved(); !ok {
				return nil, call.NeedsApproval("push branch b1")
			}
			return json.RawMessage(`{"pushed":true}`), nil
		}}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "push", `{}`)}}, {text: "never asked"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"push it"}`)}))
	req.Tools = []domain.LoopTool{tool}
	res := h.run(req)
	assert.Equal(t, &domain.CallAddressee{Operators: true}, heldTo(t, res.State), "the tool's own addressee stands")
	assert.Empty(t, heldEvents(t, res), "the parent is not told of a hold that is not its own")
}
