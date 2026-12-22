package loop_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// Names, summaries and task status (model.md §7.3a).

const researcherModule = `{"templates":[{"template":"researcher"}]}`

func spawnResult(t *testing.T, out string) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &m), out)
	return m
}

// Without a name, a child is <template>-<n>, n counting this parent's
// children of the template (closed ones too) with the new one; parallel
// spawns of one response get distinct names. The summary defaults to the
// task's first line.
func TestSpawnGeneratesNamesPerTemplate(t *testing.T) {
	rows := agentList{
		{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentClosed},
		{ID: "k2", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:writer:1", Name: "writer-1", Status: domain.AgentRunning},
	}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
	h.gw.plan = []reply{{calls: []domain.Item{
		call("c1", "spawn", `{"template":"researcher","task":"Explain DNS TTL\nwith examples for a small shop"}`),
		call("c2", "spawn", `{"template":"researcher","task":"Find the MX records"}`),
	}}, {text: "ok"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 2)
	// the two calls run in parallel: which gets which number is theirs to race for
	var names, summaries []string
	for _, sp := range spawnsOf(res.Send) {
		names, summaries = append(names, sp.Agent.Name), append(summaries, domain.Shown(sp.Agent).Summary)
	}
	assert.ElementsMatch(t, []string{"researcher-2", "researcher-3"}, names)
	assert.ElementsMatch(t, []string{"Explain DNS TTL", "Find the MX records"}, summaries, "a summary defaults to the task's first line")
	r1, r2 := spawnResult(t, h.resultOf("c1")), spawnResult(t, h.resultOf("c2"))
	assert.ElementsMatch(t, []any{"researcher-2", "researcher-3"}, []any{r1["name"], r2["name"]}, "the spawn result names the child")
}

func TestSpawnTakesANameAndASummary(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
	h.gw.plan = []reply{{calls: []domain.Item{
		call("c1", "spawn", `{"template":"researcher","task":"Explain how DNS TTL works for a small shop's domain","name":"dns-ttl","summary":"Explain TTL for a small shop"}`),
	}}, {text: "ok"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1)
	assert.Equal(t, "dns-ttl", spawnsOf(res.Send)[0].Agent.Name)
	assert.Equal(t, "Explain TTL for a small shop", domain.Shown(spawnsOf(res.Send)[0].Agent).Summary, "the summary is the child's own state")
	out := spawnResult(t, h.resultOf("c1"))
	assert.Equal(t, "dns-ttl", out["name"])
	assert.Equal(t, spawnsOf(res.Send)[0].Agent.ID, out["child_id"])
}

// A duplicate name is refused naming the child that has it; an invalid name
// or an over-long summary is refused; nothing is spawned.
func TestSpawnRefusesABadOrDuplicateName(t *testing.T) {
	rows := agentList{{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Name: "dns-ttl", Status: domain.AgentClosed}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
	h.gw.plan = []reply{{calls: []domain.Item{
		call("c1", "spawn", `{"template":"researcher","task":"a","name":"dns-ttl"}`),
		call("c2", "spawn", `{"template":"researcher","task":"b","name":"DNS TTL"}`),
		call("c3", "spawn", `{"template":"researcher","task":"c","summary":"`+strings.Repeat("x", 121)+`"}`),
	}}, {text: "ok"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Empty(t, spawnsOf(res.Send))
	assert.Contains(t, h.resultOf("c1"), "k1", "the refusal names the existing child")
	assert.Contains(t, h.resultOf("c1"), "dns-ttl")
	assert.Contains(t, h.resultOf("c2"), "not a valid name")
	assert.Contains(t, h.resultOf("c3"), "at most 120")
}

// A deduplicated spawn answers with the existing child's name too.
func TestDeduplicatedSpawnNamesTheExistingChild(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
	h.gw.plan = []reply{{calls: []domain.Item{
		call("c1", "spawn", `{"template":"researcher","task":"same","name":"first"}`),
	}}, {calls: []domain.Item{
		call("c2", "spawn", `{"template":"researcher","task":"same"}`),
	}}, {text: "ok"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1)
	out := spawnResult(t, h.resultOf("c2"))
	assert.Equal(t, true, out["existing"])
	assert.Equal(t, "first", out["name"])
}

// send, close and join take a child's name in place of its id, for a child
// of an earlier turn (a row) and one this turn spawned.
func TestSendCloseAndJoinAcceptAChildsName(t *testing.T) {
	rows := agentList{
		{ID: "c1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Name: "dns-ttl", Status: domain.AgentRunning},
		{ID: "c2", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Name: "old-one", Status: domain.AgentRunning},
		{ID: "x1", SessionID: "s1", ParentID: "other", DefinitionURN: "care:researcher:1", Name: "stranger", Status: domain.AgentRunning},
	}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
	h.gw.plan = []reply{{calls: []domain.Item{
		call("s1", "send", `{"to":"dns-ttl","text":"also check SOA"}`),
		call("sp", "spawn", `{"template":"researcher","task":"mx","name":"mx"}`),
	}}, {calls: []domain.Item{
		call("s2", "send", `{"to":"mx","text":"hurry"}`),
		call("s3", "send", `{"to":"stranger","text":"hi"}`),
		call("k1", "close", `{"child_ids":["old-one"]}`),
		call("j1", "join", `{"child_ids":["dns-ttl","mx"]}`), // ends the turn
	}}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1)
	mx := spawnsOf(res.Send)[0].Agent.ID
	var to []string
	for _, m := range messagesOf(res.Send) {
		if m.Kind == domain.KindPeerMsg {
			to = append(to, m.ToAgent)
		}
	}
	assert.Equal(t, []string{"c1", mx}, to, "names resolve to ids; another agent's child's name does not")
	assert.Contains(t, h.resultOf("s3"), "not an agent you can message")
	join, ok := domain.JoinOf(res.State)
	require.True(t, ok)
	assert.Equal(t, []string{"c1", mx}, join.Children)
	assert.Equal(t, []string{"c2"}, terminatesOf(res.Send))
}

// set_status is offered to a child, not a root; it stages the agent's task
// status, which commits with the call's result.
func TestSetStatusStagesTheTaskStatus(t *testing.T) {
	h := newHarness(t)
	h.agent.ParentID = "p1"
	h.gw.plan = []reply{{calls: []domain.Item{
		call("t1", "set_status", `{"text":"  reading RFC 2308 "}`),
		call("t2", "set_status", `{"text":"`+strings.Repeat("x", 121)+`"}`),
	}}, {text: "ok"}}
	h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Contains(t, h.toolNames(0), "set_status")
	var got *domain.TaskStatus
	for _, c := range h.checkpoints {
		if c.taskStatus != nil {
			got = c.taskStatus
		}
	}
	require.NotNil(t, got)
	assert.Equal(t, domain.TaskStatus{Text: "reading RFC 2308", At: t0, By: domain.TaskStatusByAgent}, *got)
	assert.Contains(t, h.resultOf("t2"), "at most 120")

	root := newHarness(t)
	root.gw.plan = []reply{{text: "ok"}}
	root.run(root.request(root.turn([]domain.Message{root.msg(1, domain.KindUserMsg, `{}`)})))
	assert.NotContains(t, root.toolNames(0), "set_status", "a root has nobody to report to")
}

// Without a Checkpoint, set_status lands in the result's state for the host,
// with its status entry.
func TestSetStatusWithoutACheckpointLandsInTheResult(t *testing.T) {
	h := newHarness(t)
	h.agent.ParentID = "p1"
	h.gw.plan = []reply{{calls: []domain.Item{call("t1", "set_status", `{"text":"drafting"}`)}}, {text: "ok"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, func(tc *domain.Activation) { tc.Checkpoint = nil })))
	st := domain.AgentStateOf(res.State).Status
	require.NotNil(t, st, "the status is the agent's own state")
	assert.Equal(t, "drafting", st.Text)
	var kinds []string
	for _, e := range domain.SentEvents(res.Send) {
		kinds = append(kinds, e.Kind)
	}
	assert.Contains(t, kinds, domain.LedgerEventStatus, "and an emitted status entry")
}

// A child the model spawns acts for its parent's principal
// (docs/2026-11-10-design-connections.md §1): the model has no say in who it acts for.
func TestSpawnedChildInheritsItsParentsPrincipal(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
	h.agent.Principal = domain.ParticipantPrincipal("p2")
	h.gw.plan = []reply{{calls: []domain.Item{
		call("c1", "spawn", `{"template":"researcher","task":"look it up","for":"app"}`),
	}}, {text: "ok"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1)
	assert.Equal(t, domain.ParticipantPrincipal("p2"), spawnsOf(res.Send)[0].Agent.Principal, "inherited; a model's for is no argument")
}

// A tool call made by an actor acting for a participant says so on its
// result: acted_for is the participant's subject (docs/2026-11-10-design-connections.md
// §1); an app-principal actor's carries none.
func TestAToolCallOfABoundActorCarriesActedFor(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(researcherModule)
	h.agent.Principal = domain.ParticipantPrincipal("p2")
	h.gw.plan = []reply{{calls: []domain.Item{
		call("c1", "spawn", `{"template":"researcher","task":"look it up"}`),
	}}, {text: "ok"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Turn.Session.Participants = []domain.Participant{{ID: "p1", Subject: "a"}, {ID: "p2", Subject: "cust-2"}}
	h.runAll(req)
	var it *domain.Item
	for _, x := range h.journaled() {
		if x.Kind() == domain.ItemFunctionCallResult && x.CallID == "c1" {
			x := x
			it = &x
		}
	}
	require.NotNil(t, it)
	require.NotNil(t, it.Arbor)
	assert.Equal(t, "cust-2", it.Arbor.ActedFor)
}
