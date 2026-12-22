package loop_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// A template's close_on_report (model.md §7.3a) stamps the child's own
// report module at spawn, so whatever runs the child's turn can close it
// right after its first report instead of leaving it `running` forever.
func TestSpawnWithCloseOnReportStampsTheReportModule(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher","close_on_report":true}]}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"alpha"}`)}}, {text: "ok"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1)
	rc, err := domain.ReportOf(spawnsOf(res.Send)[0].Agent)
	require.NoError(t, err)
	assert.True(t, rc.CloseOnReport)
}

func TestSpawnWithoutCloseOnReportLeavesTheReportModuleUnset(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"alpha"}`)}}, {text: "ok"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1)
	_, has := spawnsOf(res.Send)[0].Agent.Modules[domain.ModuleReport]
	assert.False(t, has)
}

// A new task for a child is owed a new report: send clears the durable
// "reported" flag, so the children block awaits it again.
func TestSendToAChildClearsItsDurableReportedFlag(t *testing.T) {
	rows := agentList{{ID: "c1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	report := domain.Message{ID: "r", SessionID: "s1", ToAgent: "a1", FromAgent: "c1", Kind: domain.KindChildReport, Seq: 9, Payload: json.RawMessage(`{"text":"done"}`)}
	res := h.run(h.request(h.turn([]domain.Message{report})))
	cs, ok := domain.ChildrenOf(res.State)
	require.True(t, ok)
	assert.Contains(t, cs.Reported, "c1")

	h.agent.State = res.State
	h.gw.plan = []reply{{calls: []domain.Item{call("c2", "send", `{"to":"c1","text":"keep digging"}`)}}, {text: "ok"}}
	res2 := h.run(h.request(h.turn(nil)))
	cs2, ok := domain.ChildrenOf(res2.State)
	if ok {
		assert.NotContains(t, cs2.Reported, "c1", "a new task clears the durable reported flag")
	}
}

// A closed child_event drops the durable entry instead of growing it
// forever (bounded): the child never shows "reported" once it has closed,
// since its row's own status already says so.
func TestClosedChildEventDropsTheDurableReportedEntry(t *testing.T) {
	rows := agentList{{ID: "c1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentClosed}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	payload, err := json.Marshal(domain.ChildEvent{Event: domain.ChildEventClosed})
	require.NoError(t, err)
	closedMsg := domain.Message{ID: "e", SessionID: "s1", ToAgent: "a1", FromAgent: "c1", Kind: domain.KindChildEvent, Seq: 9, Payload: payload}
	res := h.run(h.request(h.turn([]domain.Message{closedMsg})))
	_, ok := domain.ChildrenOf(res.State)
	assert.False(t, ok, "a closed child's entry is dropped, not kept")
}

// close terminates the named children through the same TerminateSubtrees
// path a hook's terminate(childId) uses; it refuses an id that is not this
// agent's child, and is idempotent for one already closed.
func TestCloseTerminatesNamedChildren(t *testing.T) {
	rows := agentList{
		{ID: "c1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning},
		{ID: "c2", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentClosed},
		{ID: "x1", SessionID: "s1", ParentID: "other", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning},
	}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("k1", "close", `{"child_ids":["c1","c2"]}`)}}, {text: "ok"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Equal(t, []string{"c1"}, terminatesOf(res.Send), "c2 was already closed: idempotent, not re-terminated")
	assert.Equal(t, []string{"c1"}, h.checkpointOf("k1").terminate, "the subtree closes with the call's result (model.md §7.2), not at the end of the turn")
	out := ""
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemFunctionCallResult && it.CallID == "k1" {
			out = string(it.Output)
		}
	}
	assert.Contains(t, out, `c1`)
	assert.Contains(t, out, "already_closed")
}

func TestCloseRefusesAnIDThatIsNotThisAgentsChild(t *testing.T) {
	rows := agentList{{ID: "x1", SessionID: "s1", ParentID: "other", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("k1", "close", `{"child_ids":["x1"]}`)}}, {text: "ok"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Empty(t, terminatesOf(res.Send))
	out := ""
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemFunctionCallResult && it.CallID == "k1" {
			out = string(it.Output)
		}
	}
	assert.Contains(t, out, "not your children")
}

// model.md §7.3a, the idle close rule: a `closed` child_event of a child
// that had reported is consumed silently (no item, an audit, the durable
// entry dropped); one of a child that had not reported, and a parked or
// failed one, still reach the model.
func TestAClosedEventAfterAReportIsConsumedSilently(t *testing.T) {
	closedFrom := func(id string, seq int64, event string) domain.Message {
		payload, err := json.Marshal(domain.ChildEvent{Child: id, Template: "care:researcher:1", Event: event})
		require.NoError(t, err)
		return domain.Message{ID: "e", SessionID: "s1", ToAgent: "a1", FromAgent: id, Kind: domain.KindChildEvent, Seq: seq, Payload: payload}
	}
	setup := func(t *testing.T) *harness {
		rows := agentList{
			{ID: "c1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentClosed},
			{ID: "c2", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentClosed},
		}
		h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
		h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
		h.agent.State = reportedState("c1")
		return h
	}

	t.Run("a batch of only such closes ends the turn and drops the entry", func(t *testing.T) {
		h := setup(t)
		res := h.run(h.request(h.turn([]domain.Message{closedFrom("c1", 9, domain.ChildEventClosed)})))
		assert.Equal(t, 0, res.Calls)
		a := audits(t, res, "child.closed_after_report")
		require.Len(t, a, 1)
		assert.Equal(t, "c1", a[0]["child"])
		assert.Empty(t, audits(t, res, "join.stale_wake"))
		_, ok := domain.ChildrenOf(res.State)
		assert.False(t, ok, "the reported entry is dropped")
	})

	t.Run("beside a user message the close is not shown to the model", func(t *testing.T) {
		h := setup(t)
		res := h.run(h.request(h.turn([]domain.Message{h.msg(8, domain.KindUserMsg, `{"text":"hi"}`), closedFrom("c1", 9, domain.ChildEventClosed)})))
		assert.Equal(t, 1, res.Calls)
		for _, it := range h.gw.requests()[0].Items {
			if it.Arbor != nil {
				assert.NotEqual(t, string(domain.KindChildEvent), it.Arbor.Kind, "the close is not an item")
			}
		}
	})

	t.Run("a close of a child that never reported wakes the model", func(t *testing.T) {
		h := setup(t)
		res := h.run(h.request(h.turn([]domain.Message{closedFrom("c2", 9, domain.ChildEventClosed)})))
		assert.Equal(t, 1, res.Calls)
		assert.Empty(t, audits(t, res, "child.closed_after_report"))
	})

	t.Run("a parked event of a reported child wakes the model", func(t *testing.T) {
		h := setup(t)
		res := h.run(h.request(h.turn([]domain.Message{closedFrom("c1", 9, domain.ChildEventParked)})))
		assert.Equal(t, 1, res.Calls)
	})

	t.Run("a report and its close in one batch: the report is heard, the close is not", func(t *testing.T) {
		h := setup(t)
		report := domain.Message{ID: "r", SessionID: "s1", ToAgent: "a1", FromAgent: "c2", Kind: domain.KindChildReport, Seq: 8, Payload: json.RawMessage(`{"text":"found it"}`)}
		res := h.run(h.request(h.turn([]domain.Message{report, closedFrom("c2", 9, domain.ChildEventClosed)})))
		assert.Equal(t, 1, res.Calls)
		require.Len(t, audits(t, res, "child.closed_after_report"), 1)
	})
}
