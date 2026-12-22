package loop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// The children block of the dynamic tail (§9, §7.3a): a parent sees its
// own children, oldest first, with status, turns, the time since each last
// turned, and where its report stands this turn.
func TestChildrenTailListsTheAgentsOwnChildren(t *testing.T) {
	ten := t0.Add(-10 * time.Minute)
	rows := agentList{
		{ID: "k2", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, TurnCount: 3, LastTurnAt: &ten, CreatedAt: t0.Add(-20 * time.Minute)},
		{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, TurnCount: 1, LastTurnAt: &ten, CreatedAt: t0.Add(-30 * time.Minute)},
		{ID: "k3", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:writer:1", Status: domain.AgentInitializing, CreatedAt: t0.Add(-time.Minute)},
		{ID: "k4", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:writer:1", Status: domain.AgentClosed, TurnCount: 2, LastTurnAt: &ten, CreatedAt: t0.Add(-40 * time.Minute)},
		{ID: "g1", SessionID: "s1", ParentID: "k1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, CreatedAt: t0},
		{ID: "x1", SessionID: "s2", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, CreatedAt: t0},
	}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = []byte(`{"templates":[{"template":"researcher"},{"template":"writer"}]}`)
	report := domain.Message{ID: "r", SessionID: "s1", ToAgent: "a1", FromAgent: "k2", Kind: domain.KindChildReport, Seq: 9, Payload: []byte(`{"text":"done"}`)}

	got := h.engine.ChildrenTail(context.Background(), h.request(h.turn([]domain.Message{report})))
	assert.Equal(t, strings.Join([]string{
		"Your children:",
		"- k1 · researcher — running, last turn 10m ago, awaiting report",
		"- k2 · researcher — running, last turn 10m ago; reported, send it a follow-up or close it",
		"- k3 · writer — initializing, no turn yet, awaiting report",
		"(1 closed)",
	}, "\n"), got, "a grandchild and another session's agent are not listed; a closed child is a count, not a line")
}

// A closed child is never one of the listed lines, however many there are:
// it is only the trailing count.
func TestChildrenTailCountsClosedChildrenInsteadOfListingThem(t *testing.T) {
	rows := agentList{
		{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentClosed, CreatedAt: t0},
		{ID: "k2", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentClosed, CreatedAt: t0.Add(time.Second)},
	}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = []byte(`{"templates":[{"template":"researcher"}]}`)
	got := h.engine.ChildrenTail(context.Background(), h.request(h.turn(nil)))
	assert.Equal(t, "Your children:\n(2 closed)", got)
}

func TestChildrenTailIsBoundedToTheNewestTwenty(t *testing.T) {
	var rows agentList
	for i := range 23 {
		rows = append(rows, domain.Agent{ID: fmt.Sprintf("k%02d", i), SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1",
			Status: domain.AgentRunning, CreatedAt: t0.Add(time.Duration(i) * time.Second)})
	}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = []byte(`{"templates":[{"template":"researcher"}]}`)

	lines := strings.Split(h.engine.ChildrenTail(context.Background(), h.request(h.turn(nil))), "\n")
	require.Len(t, lines, 22, "the header, the count of hidden children, twenty children")
	assert.Equal(t, "(3 earlier children not shown)", lines[1])
	assert.True(t, strings.HasPrefix(lines[2], "- k03 · researcher "), lines[2])
	assert.True(t, strings.HasPrefix(lines[21], "- k22 · researcher "), lines[21])
}

func TestChildrenTailIsEmptyWithoutChildrenOrSubagents(t *testing.T) {
	// a subagents module but no children of its own
	rows := agentList{{ID: "k1", SessionID: "s1", ParentID: "other", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = []byte(`{"templates":[{"template":"researcher"}]}`)
	assert.Empty(t, h.engine.ChildrenTail(context.Background(), h.request(h.turn(nil))))

	// children rows but no subagents module
	rows = agentList{{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning}}
	h = newHarness(t, func(c *loop.Config) { c.Agents = rows })
	assert.Empty(t, h.engine.ChildrenTail(context.Background(), h.request(h.turn(nil))))

	// no Agents reader
	h = newHarness(t, func(c *loop.Config) { c.Agents = nil })
	h.agent.Modules[domain.ModuleSubagents] = []byte(`{"templates":[{"template":"researcher"}]}`)
	assert.Empty(t, h.engine.ChildrenTail(context.Background(), h.request(h.turn(nil))))
}

// A named child shows its name, its summary and its task status with the
// status's age (model.md §7.3a): the owner's example line. A child with no
// name (a row from before names) is shown by id, its handle for send.
func TestChildrenTailShowsNamesSummariesAndTaskStatus(t *testing.T) {
	rows := agentList{
		{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Name: "dns-ttl", State: kept("Explain TTL for a small shop", domain.TaskStatus{Text: "reported", At: t0.Add(-2 * time.Minute), By: domain.TaskStatusByPlatform}),
			Status: domain.AgentRunning, CreatedAt: t0.Add(-5 * time.Minute)},
		{ID: "k2", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Name: "mx", State: kept("Find the MX records", domain.TaskStatus{Text: "reading RFC 2308", At: t0.Add(-30 * time.Second), By: domain.TaskStatusByAgent}),
			Status: domain.AgentRunning, CreatedAt: t0.Add(-4 * time.Minute)},
		{ID: "k3", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Name: "soa", State: kept("Check SOA", domain.TaskStatus{Text: "reported", At: t0.Add(-time.Hour - 5*time.Minute), By: domain.TaskStatusByPlatform}),
			Status: domain.AgentRunning, CreatedAt: t0.Add(-3 * time.Minute)},
	}
	for i := range rows {
		rows[i].Projection = domain.ProjectAgent(rows[i].State) // a read shows the projection
	}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = []byte(`{"templates":[{"template":"researcher"}]}`)
	report := domain.Message{ID: "r", SessionID: "s1", ToAgent: "a1", FromAgent: "k1", Kind: domain.KindChildReport, Seq: 9, Payload: []byte(`{"text":"done"}`)}

	got := h.engine.ChildrenTail(context.Background(), h.request(h.turn([]domain.Message{report})))
	assert.Equal(t, strings.Join([]string{
		"Your children:",
		`- dns-ttl · "Explain TTL for a small shop" · researcher — reported 2m ago; send it a follow-up or close it`,
		`- mx · "Find the MX records" · researcher — reading RFC 2308 30s ago, awaiting report`,
		// its report has not reached this agent (or it was sent a follow-up since): not "reported" here
		`- soa · "Check SOA" · researcher — running, no turn yet, awaiting report`,
	}, "\n"), got)
}

// A child whose inbox control refuses a role says so on its line (model.md
// §2.2 "The inbox control"), from its projection as its status is.
func TestChildrenTailShowsAChildsInboxControl(t *testing.T) {
	st := kept("Talk to the vendor", domain.TaskStatus{Text: "waiting on the vendor", At: t0.Add(-time.Minute), By: domain.TaskStatusByAgent})
	st = domain.UpdateAgentState(st, func(s *domain.AgentState) {
		s.Inbox = &domain.InboxState{Refuse: []string{"customer", "vendor"}, At: t0, By: domain.InboxBySelf}
	})
	rows := agentList{{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Name: "vendor", State: st,
		Projection: domain.ProjectAgent(st), Status: domain.AgentRunning, CreatedAt: t0.Add(-5 * time.Minute)}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = []byte(`{"templates":[{"template":"researcher"}]}`)
	got := h.engine.ChildrenTail(context.Background(), h.request(h.turn(nil)))
	assert.Equal(t, strings.Join([]string{
		"Your children:",
		`- vendor · "Talk to the vendor" · researcher — waiting on the vendor 1m ago, awaiting report; refuses customer, vendor`,
	}, "\n"), got)
}

// A child whose definition is a relay (model.md §3 "The relay") says so on
// its line, as the session's pinned definition says.
func TestChildrenTailMarksARelayChild(t *testing.T) {
	rows := agentList{{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:breakout:1", Name: "breakout", Status: domain.AgentRunning, CreatedAt: t0.Add(-5 * time.Minute)}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = []byte(`{"templates":[{"template":"breakout"}]}`)
	h.ses.Manifest = json.RawMessage(`{"app":"care","roots":["front"], "session": {"exposed": ["front"]},"agents":{"front":{"modules":{}},"breakout":{"kind":"actor","relay":true,"relay_kinds":{"text":{}},"modules":{}}}}`)
	got := h.engine.ChildrenTail(context.Background(), h.request(h.turn(nil)))
	assert.Equal(t, strings.Join([]string{
		"Your children:",
		`- breakout · breakout (relay) — running, no turn yet, awaiting report`,
	}, "\n"), got)
}

// kept is an agent's state keeping a summary and a task status
// (domain.AgentState).
func kept(summary string, st domain.TaskStatus) json.RawMessage {
	return domain.UpdateAgentState(nil, func(s *domain.AgentState) { s.Summary, s.Status = summary, &st })
}
