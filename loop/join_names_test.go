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
)

// A join names its children as the model does: by the names it gave them at
// the spawn, or by their ids (model.md §7.3a). Found by reading the team
// session as a story (docs/2026-11-10-design-activity.md §5, 1): the front agent spawned
// three researchers and joined them by name in the same response; the join
// kept the names, the reports arrived by id, and the join ended at its
// timeout two minutes after the last report.

// joinOf decodes a join call's result.
func joinOf(t *testing.T, out string) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &m), out)
	return m
}

// joinWakePayloads is the payloads of the join deadline wakes among sends.
func joinWakePayloads(sends []domain.Send) []domain.JoinWakePayload {
	var out []domain.JoinWakePayload
	for _, m := range messagesOf(sends) {
		if domain.IsJoinTimeout(m) {
			var p domain.JoinWakePayload
			_ = json.Unmarshal(m.Payload, &p)
			out = append(out, p)
		}
	}
	return out
}

// spawnsAndJoin is a response that spawns three named researchers and joins
// them by name, the join first or last.
func spawnsAndJoin(joinFirst bool) []domain.Item {
	spawns := []domain.Item{
		call("s1", "spawn", `{"template":"researcher","task":"When was War and Peace published?","name":"war-and-peace-date"}`),
		call("s2", "spawn", `{"template":"researcher","task":"Who translated the first English Don Quixote?","name":"don-quixote-translation"}`),
		call("s3", "spawn", `{"template":"researcher","task":"How long is Middlemarch?","name":"middlemarch-length"}`),
	}
	join := call("j1", "join", `{"child_ids":["war-and-peace-date","don-quixote-translation","middlemarch-length"],"message":"Fetching answers"}`)
	if joinFirst {
		return append([]domain.Item{join}, spawns...)
	}
	return append(spawns, join)
}

// The children spawned beside the join, joined by name: the join waits on
// their ids, the deadline wake names the ids, and the model reads back the
// names it wrote. With the join first in the response and one call at a
// time, it ran before its siblings spawned anything (the race made
// deterministic); in the team's order, beside them.
func TestAJoinByNameOfChildrenSpawnedBesideItWaitsOnTheirIDs(t *testing.T) {
	for _, tc := range []struct {
		name      string
		joinFirst bool
		parallel  int
	}{{"join last, in parallel", false, 0}, {"join first, one call at a time", true, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(c *loop.Config) { c.MaxParallelTools = tc.parallel })
			h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
			h.gw.plan = []reply{{calls: spawnsAndJoin(tc.joinFirst)}}
			res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"three questions"}`)})))
			require.Len(t, spawnsOf(res.Send), 3)
			ids := map[string]string{}
			for _, sp := range spawnsOf(res.Send) {
				ids[sp.Agent.Name] = sp.Agent.ID
			}
			want := []string{ids["war-and-peace-date"], ids["don-quixote-translation"], ids["middlemarch-length"]}
			join, ok := domain.JoinOf(res.State)
			require.True(t, ok, "the join is pending")
			assert.Equal(t, want, join.Children, "the join keeps ids")
			wakes := joinWakePayloads(res.Send)
			require.Len(t, wakes, 1)
			assert.Equal(t, want, wakes[0].Children, "the deadline wake names ids: the wake policy reads them")
			out := joinOf(t, h.resultOf("j1"))
			assert.Equal(t, []any{"war-and-peace-date", "don-quixote-translation", "middlemarch-length"}, out["waiting"],
				"the model reads back the names it wrote")
		})
	}
}

// The join completes on the last child's report: the first two pass with no
// model call, the third runs the model, and no deadline wake is taken.
func TestAJoinByNameCompletesOnTheLastReport(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
	h.gw.plan = []reply{{calls: spawnsAndJoin(false)}, {text: "Here are the three answers."}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"three questions"}`)})))
	require.Len(t, spawnsOf(res.Send), 3)
	var ids []string
	for _, sp := range spawnsOf(res.Send) {
		ids = append(ids, sp.Agent.ID)
	}
	h.settle(res)
	asked := len(h.gw.requests())
	for i, id := range ids {
		res = h.run(h.request(h.turn([]domain.Message{childReport(h, int64(10+i), id)})))
		if i < len(ids)-1 {
			assert.True(t, res.Passed, "report %d of 3 passes", i+1)
			assert.Len(t, h.gw.requests(), asked, "no model call before the last report")
			h.settle(res)
			continue
		}
		assert.False(t, res.Passed)
		assert.Len(t, h.gw.requests(), asked+1, "the last report runs the model, with no deadline wake")
		assert.Equal(t, "Here are the three answers.", res.Reply)
		_, pending := domain.JoinOf(res.State)
		assert.False(t, pending, "the join is met")
	}
}

// By id, by name and mixed: each resolves to the child's id; the result
// names each child as the model did.
func TestAJoinTakesIDsNamesOrBoth(t *testing.T) {
	rows := agentList{
		{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Name: "alpha", Status: domain.AgentRunning},
		{ID: "k2", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Name: "beta", Status: domain.AgentRunning},
	}
	for _, tc := range []struct {
		name string
		args string
		read []any
	}{
		{"by id", `["k1","k2"]`, []any{"k1", "k2"}},
		{"by name", `["alpha","beta"]`, []any{"alpha", "beta"}},
		{"mixed", `["alpha","k2"]`, []any{"alpha", "k2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
			h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
			h.gw.plan = []reply{{calls: []domain.Item{call("j1", "join", `{"child_ids":`+tc.args+`}`)}}}
			res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
			join, ok := domain.JoinOf(res.State)
			require.True(t, ok)
			assert.Equal(t, []string{"k1", "k2"}, join.Children)
			assert.Equal(t, tc.read, joinOf(t, h.resultOf("j1"))["waiting"])
		})
	}
}

// A name that is no child's is the tool's error, naming the children the
// agent has; nothing is joined and the turn goes on.
func TestAJoinOnANameThatIsNoChildsIsAnError(t *testing.T) {
	rows := agentList{
		{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Name: "alpha", Status: domain.AgentRunning},
		{ID: "x1", SessionID: "s1", ParentID: "other", DefinitionURN: "care:researcher:1", Name: "stranger", Status: domain.AgentRunning},
	}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
	h.gw.plan = []reply{{calls: []domain.Item{call("j1", "join", `{"child_ids":["alpha","gamma"]}`)}}, {text: "Let me check my children."}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	out := h.resultOf("j1")
	assert.Contains(t, out, "gamma")
	assert.Contains(t, out, "alpha (k1)", "the error names the children the agent has")
	assert.NotContains(t, out, "stranger", "another agent's child is not one")
	_, pending := domain.JoinOf(res.State)
	assert.False(t, pending, "nothing is joined")
	assert.Len(t, h.gw.requests(), 2, "an error does not end the turn")
	assert.Empty(t, joinWakePayloads(res.Send))
}

// A child that reported before the join was called counts as reported, by
// its name as by its id.
func TestAJoinByNameOnAChildThatReportedCountsItReported(t *testing.T) {
	ten := t0.Add(-10 * time.Minute)
	rows := agentList{{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Name: "alpha", Status: domain.AgentRunning, TurnCount: 1, LastTurnAt: &ten}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
	h.commit(`[{"type":"message","role":"user","content":[{"type":"input_text","text":"the answer is 42"}],"arbor":{"kind":"child_report","from":"k1","seq":5}},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"42"}]}]`, true)
	h.gw.plan = []reply{{calls: []domain.Item{call("j1", "join", `{"child_ids":["alpha"]}`)}}, {text: "alpha said 42."}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"what did alpha say?"}`)})))
	assert.Contains(t, h.resultOf("j1"), "nothing to wait for")
	assert.Equal(t, "alpha said 42.", res.Reply)
	_, pending := domain.JoinOf(res.State)
	assert.False(t, pending)
}

// childrenOf is a harness option: the store has a1's children ids (a join
// takes only a child, model.md §7.3a).
func childrenOf(ids ...string) func(*loop.Config) {
	rows := agentList{}
	for _, id := range ids {
		rows = append(rows, domain.Agent{ID: id, SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning})
	}
	return func(c *loop.Config) { c.Agents = rows }
}

// A workspace (the SDK's workspace, docs/2026-11-09-design-coding-tools.md §1) answers
// calls and never reports. Found by the fixer story (docs/2026-11-10-design-activity.md
// §5, 2): an agent that joined its workspace waited out the whole timeout.
// A join that names only such children answers at once, in words the model
// can act on; a join of mixed children waits only on those that report.
func workspaceHarness(t *testing.T) *harness {
	t.Helper()
	rows := agentList{
		{ID: "w1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:workspace:1", Name: "repo", Status: domain.AgentRunning},
		{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Name: "alpha", Status: domain.AgentRunning},
	}
	h := newHarness(t, func(c *loop.Config) {
		c.Agents = rows
		c.Definitions = definitions{
			"care:researcher:1": {Instructions: "research"},
			"care:workspace:1":  {Kind: domain.DefinitionActor, Workspace: true},
		}
	})
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"},{"template":"workspace"}]}`)
	return h
}

func TestAJoinOnAWorkspaceAnswersAtOnce(t *testing.T) {
	h := workspaceHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("j1", "join", `{"child_ids":["repo"]}`)}}, {text: "I will use the workspace's tools."}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	out := h.resultOf("j1")
	assert.Contains(t, out, "repo is a workspace: it does not report; use its tools", out)
	assert.NotContains(t, out, "error")
	_, pending := domain.JoinOf(res.State)
	assert.False(t, pending, "nothing is joined")
	assert.Empty(t, joinWakePayloads(res.Send), "and no deadline wake")
	assert.Len(t, h.gw.requests(), 2, "the turn goes on: the model reads the answer")
	assert.Equal(t, "I will use the workspace's tools.", res.Reply)
}

func TestAJoinOfAWorkspaceAndAResearcherWaitsOnTheResearcher(t *testing.T) {
	h := workspaceHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("j1", "join", `{"child_ids":["repo","alpha"]}`)}}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	join, pending := domain.JoinOf(res.State)
	require.True(t, pending)
	assert.Equal(t, []string{"k1"}, join.Children, "only the child that reports is awaited")
	wakes := joinWakePayloads(res.Send)
	require.Len(t, wakes, 1)
	assert.Equal(t, []string{"k1"}, wakes[0].Children)
	out := joinOf(t, h.resultOf("j1"))
	assert.Equal(t, []any{"alpha"}, out["waiting"])
	assert.Contains(t, out["note"], "repo is a workspace: it does not report; use its tools")
	assert.Len(t, h.gw.requests(), 1, "the join ends the turn")
}

// A workspace spawned beside the join, joined by name, is known for what it
// is too.
func TestAJoinOnAWorkspaceSpawnedBesideItAnswersAtOnce(t *testing.T) {
	h := workspaceHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{
		call("s1", "spawn", `{"template":"workspace","task":"app","name":"tree"}`),
		call("j1", "join", `{"child_ids":["tree"]}`),
	}}, {text: "ok"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1)
	assert.Contains(t, h.resultOf("j1"), "tree is a workspace: it does not report")
	_, pending := domain.JoinOf(res.State)
	assert.False(t, pending)
}

// The children block does not tell the model a workspace is awaiting a
// report: it says it does not report.
func TestTheChildrenBlockSaysAWorkspaceDoesNotReport(t *testing.T) {
	h := workspaceHarness(t)
	tail := h.engine.ChildrenTail(context.Background(), h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	var repo, alpha string
	for _, line := range strings.Split(tail, "\n") {
		switch {
		case strings.HasPrefix(line, "- repo "):
			repo = line
		case strings.HasPrefix(line, "- alpha "):
			alpha = line
		}
	}
	assert.Contains(t, repo, "does not report", tail)
	assert.NotContains(t, repo, "awaiting report", tail)
	assert.Contains(t, alpha, "awaiting report", tail)
}
