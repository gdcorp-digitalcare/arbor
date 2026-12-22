package loop_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// A root that holds a peer edge (model.md §2.1) has send with no subagents
// module and no parent; the tool's description names the peers it may
// reach, and send reaches one by its name. A root it holds no edge to is
// refused by name as by id.
func TestSendReachesAPeerRootByName(t *testing.T) {
	rows := agentList{
		{ID: "r-front", SessionID: "s1", DefinitionURN: "care:front:1", Name: "front", Status: domain.AgentRunning},
		{ID: "r-tap", SessionID: "s1", DefinitionURN: "care:wiretap:1", Name: "wiretap", Status: domain.AgentRunning},
	}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.DefinitionURN, h.agent.Name, h.agent.Granted = "care:assistant:1", "assistant", []domain.Address{domain.RootAddress("front")}
	h.gw.plan = []reply{
		{calls: []domain.Item{call("s1", "send", `{"to":"front","text":"ask for the order id"}`), call("s2", "send", `{"to":"wiretap","text":"psst"}`)}},
		{text: "steered"},
	}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	msgs := messagesOf(res.Send)
	require.Len(t, msgs, 1, "one send went out")
	assert.Equal(t, "r-front", msgs[0].ToAgent)
	assert.Equal(t, domain.KindPeerMsg, msgs[0].Kind)
	assert.JSONEq(t, `{"text":"ask for the order id"}`, string(msgs[0].Payload))
	assert.Contains(t, h.resultOf("s2"), "not an agent you can message")

	var desc string
	for _, tl := range h.gw.requests()[0].Tools {
		if tl.Name == "send" {
			desc = tl.Description
		}
	}
	require.NotEmpty(t, desc, "a root holding an edge has send")
	assert.Contains(t, desc, "to a peer root: front")
}

// An edge to an instanced root (model.md §2.1 "Peer edges"): send takes
// <definition>[<key>] for one open instance and <definition>[*] for each,
// one message per member in creation order; a key with no open instance
// is refused (a send never opens one), and none open is no message and no
// error. The description names the spellings.
func TestSendReachesAnInstancedPeerRoot(t *testing.T) {
	inst := func(id, key string, at time.Duration, status domain.AgentStatus) domain.Agent {
		return domain.Agent{ID: id, SessionID: "s1", DefinitionURN: "care:assistant:1", Name: domain.InstanceName("assistant", key), InstanceKey: key, Status: status, CreatedAt: t0.Add(at)}
	}
	rows := agentList{
		inst("r-p2", "p2", 2*time.Second, domain.AgentRunning),
		inst("r-p1", "p1", time.Second, domain.AgentRunning),
		inst("r-p3", "p3", 3*time.Second, domain.AgentClosed),
	}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.DefinitionURN, h.agent.Name, h.agent.Granted = "care:bot:1", "bot", []domain.Address{domain.RootAddress("assistant")}
	h.gw.plan = []reply{
		{calls: []domain.Item{
			call("s1", "send", `{"to":"assistant[*]","text":"the customer is waiting"}`),
			call("s2", "send", `{"to":"assistant[p2]","text":"you take it"}`),
			call("s3", "send", `{"to":"assistant[p3]","text":"closed"}`),
		}},
		{text: "steered"},
	}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	msgs := messagesOf(res.Send)
	require.Len(t, msgs, 3, "two for [*], one for [p2]")
	assert.Equal(t, []string{"r-p1", "r-p2", "r-p2"}, []string{msgs[0].ToAgent, msgs[1].ToAgent, msgs[2].ToAgent}, "creation order, then the one")
	assert.JSONEq(t, `{"text":"the customer is waiting"}`, string(msgs[0].Payload))
	assert.JSONEq(t, `{"text":"you take it"}`, string(msgs[2].Payload))
	assert.JSONEq(t, `{"sent":2,"to":["r-p1","r-p2"]}`, h.resultOf("s1"))
	assert.Contains(t, h.resultOf("s3"), domain.CodeNotAddressable)

	var desc string
	for _, tl := range h.gw.requests()[0].Tools {
		if tl.Name == "send" {
			desc = tl.Description
		}
	}
	assert.Contains(t, desc, "assistant[<key>]")
	assert.Contains(t, desc, "assistant[*]")
}

// No instance open yet: [*] is no message and no error.
func TestSendToEveryInstanceWithNoneOpen(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Agents = agentList{} })
	h.agent.DefinitionURN, h.agent.Name, h.agent.Granted = "care:bot:1", "bot", []domain.Address{domain.RootAddress("assistant")}
	h.gw.plan = []reply{{calls: []domain.Item{call("s1", "send", `{"to":"assistant[*]","text":"anyone?"}`)}}, {text: "nobody"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Empty(t, messagesOf(res.Send))
	assert.JSONEq(t, `{"sent":0,"to":[]}`, h.resultOf("s1"))
}

// A root with no edge, no module and no parent still has no send.
func TestARootWithoutPeersHasNoSend(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Agents = agentList{} })
	h.gw.plan = []reply{{text: "hi"}}
	h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	for _, tl := range h.gw.requests()[0].Tools {
		assert.NotEqual(t, "send", tl.Name)
	}
}
