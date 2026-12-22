package loop_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// The child-lifecycle backstops (model.md §7.3a, §10.2): the parent closes
// children because it knows best; budget pressure nudges it in words, and
// past wrap_up the platform closes the reported children the turn left
// alone.

// reportedState is agent state whose durable reported set holds ids.
func reportedState(ids ...string) json.RawMessage {
	cs := domain.ChildrenState{Reported: map[string]int64{}}
	for _, id := range ids {
		cs.Reported[id] = 2
	}
	return domain.WithChildren(json.RawMessage(`{}`), &cs)
}

func backstopHarness(t *testing.T, spent int64, rows agentList, reported ...string) *harness {
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.setBudget(1000, spent, domain.BudgetConfig{})
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.agent.State = reportedState(reported...)
	return h
}

func lastLine(block string) string {
	lines := strings.Split(block, "\n")
	return lines[len(lines)-1]
}

func TestConserveNudgesTheParentToCloseIdleReportedChildren(t *testing.T) {
	open := agentList{
		{ID: "c1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, CreatedAt: t0},
		{ID: "c2", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, CreatedAt: t0},
	}
	closed := agentList{
		{ID: "c1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentClosed, CreatedAt: t0},
	}
	tail := func(h *harness) string {
		return h.engine.ChildrenTail(context.Background(), h.request(h.turn(nil)))
	}

	got := tail(backstopHarness(t, 850, open, "c1"))
	assert.Equal(t, loop.IdleChildrenNudge, lastLine(got), "conserve, one reported child still open")
	assert.Equal(t, "Some children have reported and are idle; close the ones you won't need.", loop.IdleChildrenNudge)
	assert.Equal(t, 1, strings.Count(got, loop.IdleChildrenNudge))

	assert.NotContains(t, tail(backstopHarness(t, 100, open, "c1")), loop.IdleChildrenNudge, "normal mode: no nudge")
	assert.NotContains(t, tail(backstopHarness(t, 850, open)), loop.IdleChildrenNudge, "nobody has reported: they are working, not idle")
	assert.NotContains(t, tail(backstopHarness(t, 850, closed, "c1")), loop.IdleChildrenNudge, "every child is closed")
	assert.NotContains(t, tail(backstopHarness(t, 850, open, "c1")), "850", "words, never numbers")
}

func TestWrapUpClosesReportedChildrenTheTurnLeftAlone(t *testing.T) {
	rows := agentList{
		{ID: "c1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, CreatedAt: t0},
		{ID: "c2", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, CreatedAt: t0},
		{ID: "c3", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, CreatedAt: t0}, // still working
		{ID: "c4", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentClosed, CreatedAt: t0},
		{ID: "x1", SessionID: "s1", ParentID: "other", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, CreatedAt: t0},
	}
	followUp := []reply{{calls: []domain.Item{call("k1", "send", `{"to":"c1","text":"one more thing"}`)}}, {text: "ok"}}

	for _, tc := range []struct {
		name  string
		spent int64
	}{{"wrap_up", 960}, {"exhausted", 1000}} {
		t.Run(tc.name, func(t *testing.T) {
			h := backstopHarness(t, tc.spent, rows, "c1", "c2", "c4", "x1")
			h.gw.plan = followUp
			res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
			assert.Equal(t, []string{"c2"}, terminatesOf(res.Send), "c1 got a follow-up, c3 has not reported, c4 is closed, x1 is not ours")

			var lever []json.RawMessage
			for _, a := range res.Audit {
				if strings.Contains(string(a), `"budget.lever"`) {
					lever = append(lever, a)
				}
			}
			require.Len(t, lever, 1, "the record shows the platform acted")
			assert.JSONEq(t, `{"event":"budget.lever","lever":"close_idle_children","children":["c2"]}`, string(lever[0]))

			var events []domain.LedgerEventInput
			for _, ev := range domain.SentEvents(res.Send) {
				if ev.Kind == domain.LedgerEventBudgetLever {
					events = append(events, ev)
				}
			}
			require.Len(t, events, 1)
			assert.JSONEq(t, `{"lever":"close_idle_children","children":["c2"]}`, string(events[0].Payload))
		})
	}

	t.Run("normal and conserve: the parent decides", func(t *testing.T) {
		for _, spent := range []int64{100, 850} {
			h := backstopHarness(t, spent, rows, "c1", "c2")
			h.gw.plan = followUp
			res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
			assert.Empty(t, terminatesOf(res.Send))
			for _, ev := range domain.SentEvents(res.Send) {
				assert.NotEqual(t, domain.LedgerEventBudgetLever, ev.Kind)
			}
		}
	})

	t.Run("a child the model closed itself is not closed twice", func(t *testing.T) {
		h := backstopHarness(t, 960, rows, "c1", "c2")
		h.gw.plan = []reply{{calls: []domain.Item{call("k1", "close", `{"child_ids":["c2"]}`)}}, {text: "ok"}}
		res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
		assert.Equal(t, []string{"c2", "c1"}, terminatesOf(res.Send))
	})
}
