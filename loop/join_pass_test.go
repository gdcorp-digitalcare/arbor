package loop_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// joinedHarness is an agent with a pending join over k1, k2 and k3.
func joinedHarness(t *testing.T) *harness {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.agent.State = json.RawMessage(`{"arbor":{"join":{"id":"j1","children":["k1","k2","k3"],"deadline":"2026-09-30T12:05:00Z"}}}`)
	return h
}

func childReport(h *harness, seq int64, from string) domain.Message {
	m := h.msg(seq, domain.KindChildReport, `{"text":"findings of `+from+`"}`)
	m.FromAgent = from
	return m
}

// Waiting is the behavior's (docs/2026-10-04-design-agent.md decision 1): the kernel
// wakes the parent for each child's report, and the loop passes every batch
// that does not meet the join: the report is consumed and journaled, the
// join is pruned, and the model is not called. The last report runs one
// model call that reads all three.
func TestAJoinPassesUntilEveryChildReports(t *testing.T) {
	h := joinedHarness(t)
	h.gw.plan = []reply{{text: "All three are in."}}

	res := h.run(h.request(h.turn([]domain.Message{childReport(h, 1, "k1")})))
	assert.True(t, res.Passed, "one report of three passes")
	assert.Empty(t, h.gw.requests(), "no model call")
	assert.Empty(t, res.Reply)
	join, pending := domain.JoinOf(res.State)
	require.True(t, pending)
	assert.Equal(t, []string{"k2", "k3"}, join.Children, "the join is pruned by what arrived")
	assert.Equal(t, "j1", join.ID, "and keeps its deadline wake")
	h.settle(res)

	res = h.run(h.request(h.turn([]domain.Message{childReport(h, 2, "k2")})))
	assert.True(t, res.Passed, "two of three passes")
	assert.Empty(t, h.gw.requests())
	h.settle(res)

	res = h.run(h.request(h.turn([]domain.Message{childReport(h, 3, "k3")})))
	assert.False(t, res.Passed)
	require.Len(t, h.gw.requests(), 1, "one model call")
	sent, err := json.Marshal(h.gw.requests()[0])
	require.NoError(t, err)
	for _, k := range []string{"k1", "k2", "k3"} {
		assert.Contains(t, string(sent), "findings of "+k, "the model reads every report")
	}
	assert.Equal(t, "All three are in.", res.Reply)
	_, pending = domain.JoinOf(res.State)
	assert.False(t, pending, "the join is met and cleared")
}

// Reports arriving together meet the join in one batch: no pass.
func TestReportsArrivingTogetherDoNotPass(t *testing.T) {
	h := joinedHarness(t)
	h.gw.plan = []reply{{text: "All three are in."}}
	res := h.run(h.request(h.turn([]domain.Message{childReport(h, 1, "k1"), childReport(h, 2, "k2"), childReport(h, 3, "k3")})))
	assert.False(t, res.Passed)
	require.Len(t, h.gw.requests(), 1)
	assert.Equal(t, "All three are in.", res.Reply)
}

// Anything that is not a report wakes the model under a pending join, as it
// did when the wake policy held reports back: a user message, the join's
// deadline wake.
func TestAJoinDoesNotPassAUserMessageOrItsDeadline(t *testing.T) {
	h := joinedHarness(t)
	h.gw.plan = []reply{{text: "Still waiting on two."}}
	res := h.run(h.request(h.turn([]domain.Message{childReport(h, 1, "k1"), h.msg(2, domain.KindUserMsg, `{"text":"any news?"}`)})))
	assert.False(t, res.Passed)
	require.Len(t, h.gw.requests(), 1)

	h = joinedHarness(t)
	h.gw.plan = []reply{{text: "Answering with what I have."}}
	res = h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindWake, `{"kind":"join-timeout","join":"j1"}`)})))
	assert.False(t, res.Passed)
	require.Len(t, h.gw.requests(), 1)
	_, pending := domain.JoinOf(res.State)
	assert.False(t, pending, "timed out")
}

// Found on CI (TestE2ESeedAppsInMemory/06-team, 2026-11-08): the children
// reported while the parent's turn was still running, so their reports were
// consumed in the same turn as the parent's join call. The join had nothing
// to wait for, but join is a tool that ends the turn, so the turn ended with
// no reply, and nothing ever woke the parent again: the question was never
// answered. A join that waits for nothing does not end the turn; the model
// reads its result and goes on.
func TestAJoinWithNothingToWaitForDoesNotEndTheTurn(t *testing.T) {
	rows := agentList{{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, TurnCount: 1, CreatedAt: t0.Add(-time.Minute)}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("j1", "join", `{"child_ids":["k1"]}`)}},
		{text: "k1 found it."},
	}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"ask k1"}`), childReport(h, 2, "k1")})))
	require.Len(t, h.gw.requests(), 2, "the model reads the join's result and answers")
	assert.Equal(t, "k1 found it.", res.Reply)
	_, pending := domain.JoinOf(res.State)
	assert.False(t, pending, "no join is pending")
	out := ""
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemFunctionCallResult && it.CallID == "j1" {
			out = string(it.Output)
		}
	}
	assert.Contains(t, out, "nothing to wait for", out)
}

// The same join asked with a timeout: every child reported before it was
// made, so it answers at once and sets no deadline. No wake is sent, and
// there is none to withdraw later.
func TestAJoinWithNothingToWaitForSetsNoDeadline(t *testing.T) {
	rows := agentList{{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, TurnCount: 1, CreatedAt: t0.Add(-time.Minute)}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("j1", "join", `{"child_ids":["k1"],"timeout_seconds":600}`)}},
		{text: "k1 found it."},
	}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"ask k1"}`), childReport(h, 2, "k1")})))
	assert.Equal(t, "k1 found it.", res.Reply)
	_, pending := domain.JoinOf(res.State)
	assert.False(t, pending, "no join is pending")
	assert.Empty(t, joinWakePayloads(res.Send), "no deadline wake is sent")
	assert.Empty(t, res.Withdraw, "and none is withdrawn")
}
