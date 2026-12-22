package loop_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A connection's hold (docs/2026-11-10-design-connections.md §6): a tool whose
// credentialed call found no token holds itself for the holder, a client
// hold addressed to them with the connection and its authorize URL; the
// callback's answer runs the tool again (with no approval on its handle),
// a refusal fails it, a timeout reads that the person did not connect it.

// jiraTool holds for jira until connected says otherwise.
type jiraTool struct {
	mu        sync.Mutex
	connected bool
	runs      int
	approved  []bool
}

func (j *jiraTool) tool() domain.LoopTool {
	return domain.LoopTool{Name: "jira_me", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			j.mu.Lock()
			defer j.mu.Unlock()
			j.runs++
			ok, _, _ := call.Approved()
			j.approved = append(j.approved, ok)
			if !j.connected {
				return nil, domain.ConnectionNeeded(domain.ConnectionHold{Connection: "jira", URL: "https://auth.example/authorize?state=S1",
					Holder: domain.HolderParticipant, To: domain.CallAddressee{Participant: "p1"}})
			}
			return json.RawMessage(`{"me":"alice@jira"}`), nil
		}}
}

func (j *jiraTool) connect() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.connected = true
}

func TestAConnectionHoldWaitsForTheHolderAndRunsAgain(t *testing.T) {
	h := newHarness(t)
	j := &jiraTool{}
	req := func(tc domain.Activation) domain.LoopRequest {
		r := h.request(tc)
		r.Tools = []domain.LoopTool{j.tool()}
		return r
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "jira_me", `{}`)}}, {text: "never asked"}}
	res := h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"who am I at jira"}`)})))
	assert.Len(t, h.gw.requests(), 1, "the turn ends on the hold")
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 1)
	assert.Equal(t, domain.HeldCall{CallID: "c1", Tool: "jira_me", Reason: domain.HoldClient, Arguments: json.RawMessage(`{}`), Prompt: "connect jira",
		To: &domain.CallAddressee{Participant: "p1"}, Connection: "jira", URL: "https://auth.example/authorize?state=S1",
		RequestedAt: t0, ExpiresAt: t0.Add(domain.DefaultHeldTimeout), Wake: timeoutWake(t, res.Send, "c1").ID}, hs.Calls[0], "the record keeps its timeout wake's id")
	out := outboxOf(res, domain.OutboxCallWaiting)
	require.Len(t, out, 1)
	assert.JSONEq(t, `{"call_id":"c1","tool":"jira_me","reason":"client","arguments":{},"prompt":"connect jira","to":{"participant":"p1"},
		"connection":"jira","url":"https://auth.example/authorize?state=S1","agent_id":"a1","expires_at":"2026-09-30T13:00:00Z"}`, string(out[0].Payload))
	asked := eventsOf(res, h, domain.LedgerEventCallRequested)
	require.Len(t, asked, 1)
	assert.Equal(t, "jira", asked[0]["connection"])
	_, hasURL := asked[0]["url"]
	assert.False(t, hasURL, "the ledger never keeps the URL: its state is a bearer for ten minutes")
	h.settle(res)

	// the callback answers it: the tool runs again, with the token now
	j.connect()
	h.gw.plan = []reply{{text: "You are alice@jira."}}
	res = h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"connected":"jira"},"by":"service:connections"}`)})))
	assert.Equal(t, 2, j.runs, "run again once answered")
	assert.Equal(t, []bool{false, false}, j.approved, "a reconnection is no approval")
	assert.JSONEq(t, `{"me":"alice@jira"}`, resultsOf(h.journaled())["c1"], "the result is the tool's, not the answer's")
	assert.Equal(t, "You are alice@jira.", res.Reply)
	_, held := domain.HeldOf(res.State)
	assert.False(t, held)
}

// The holder declines (an answer that fails): the call fails with why.
// Nobody connects in time: the call reads so.
func TestAConnectionHoldFailsOrTimesOut(t *testing.T) {
	for _, c := range []struct {
		name, answer, want string
	}{
		{"declined", `{"subtype":"call_answer","call_id":"c1","kind":"fail","note":"I would rather not","by":"p1"}`, `{"error":"I would rather not"}`},
		{"timed out", `{"kind":"call_timeout","call_id":"c1"}`, `{"error":"timed out: the person did not connect jira in time"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			j := &jiraTool{}
			req := func(tc domain.Activation) domain.LoopRequest {
				r := h.request(tc)
				r.Tools = []domain.LoopTool{j.tool()}
				return r
			}
			h.gw.plan = []reply{{calls: []domain.Item{call("c1", "jira_me", `{}`)}}}
			res := h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"who am I"}`)})))
			wakes := 0
			for _, m := range messagesOf(res.Send) {
				if _, ok := domain.IsCallTimeout(m); ok {
					wakes++
					assert.Contains(t, string(m.Payload), "nobody connected jira in time")
				}
			}
			assert.Equal(t, 1, wakes)
			h.settle(res)
			kind := domain.KindClientEvent
			if c.name == "timed out" {
				kind = domain.KindWake
			}
			h.gw.plan = []reply{{text: "No Jira, then."}}
			res = h.run(req(h.turn([]domain.Message{h.msg(2, kind, c.answer)})))
			assert.Equal(t, 1, j.runs, "never run again")
			assert.JSONEq(t, c.want, resultsOf(h.journaled())["c1"])
			assert.Equal(t, "No Jira, then.", res.Reply)
		})
	}
}

// Who may not answer the call never reads its URL.
func TestAConnectionHoldsURLIsTheAddressees(t *testing.T) {
	payload := json.RawMessage(`{"call_id":"c1","tool":"jira_me","reason":"client","to":{"participant":"p1"},"connection":"jira","url":"https://auth.example/authorize?state=S1","agent_id":"a1"}`)
	bob := domain.Caller{Identity: domain.Identity{Subject: "bob"}, Participant: &domain.Participant{ID: "p2", Subject: "bob", Role: "user"}}
	alice := domain.Caller{Identity: domain.Identity{Subject: "alice"}, Participant: &domain.Participant{ID: "p1", Subject: "alice", Role: "user"}}
	assert.NotContains(t, string(bob.OutboxPayload(domain.OutboxCallWaiting, payload)), "state=S1")
	assert.Contains(t, string(bob.OutboxPayload(domain.OutboxCallWaiting, payload)), `"connection":"jira"`, "bob reads that alice's call waits for jira")
	assert.Contains(t, string(alice.OutboxPayload(domain.OutboxCallWaiting, payload)), "state=S1")
}
