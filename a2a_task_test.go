package arbor_test

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

const seatAppTS = `import { a2a, actor, agent, bundle } from '@arbor/sdk';
const desk = actor('desk', { state: {} }).participants(['customer']).receive(() => {});
const seat = agent('seat', { instructions: 'You book seats.' }).a2aTask({ onReply: 'tool' });
const c = a2a({ context: desk, task: seat });
export default bundle({ app: 'seats', roots: [...c.roots], session: { roles: { customer: { max: 1, principal: true } }, exposed: [...c.exposed] } });
`

// statusesOf is the a2a.status states the agent emitted, in order.
func statusesOf(r usecase.ReadLedgerResult, agentID string) []string {
	var out []string
	for _, e := range r.Entries {
		if e.Kind == "a2a.status" && e.FromAgent == agentID {
			var p struct{ State string }
			_ = json.Unmarshal(e.Payload, &p)
			out = append(out, p.State)
		}
	}
	return out
}

// shownTask is the task an agent's projection shows (arbor.a2a.task).
func shownTask(t *testing.T, r usecase.ReadLedgerResult, agentID string) map[string]any {
	t.Helper()
	for _, a := range r.Agents {
		if a.ID == agentID {
			raw, ok := domain.ShownValue(a.Projection, "arbor.a2a.task")
			require.True(t, ok, string(a.Projection))
			var out map[string]any
			require.NoError(t, json.Unmarshal(raw, &out))
			return out
		}
	}
	t.Fatalf("no agent %s", agentID)
	return nil
}

// An agent task under onReply 'tool' on the node: the model's
// request_input asks, its complete_task completes with the result as the
// artifact, and the task actor closes; the projection shows each state.
func TestA2AAgentTaskByTool(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		u := scripted.LastUserText(req)
		switch {
		case strings.Contains(u, "Book") && !scripted.CalledSinceUser(req, "request_input"):
			return scripted.Calls(scripted.Call{Name: "request_input", Args: map[string]any{"question": "Window or aisle?"}})
		case strings.Contains(u, "window") && !scripted.CalledSinceUser(req, "complete_task"):
			return scripted.Calls(scripted.Call{Name: "complete_task", Args: map[string]any{"result": "Seat 12A, window"}})
		}
		return scripted.Text("ok")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(seatAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer")}}})
	ana := n.Identity("ana", "customer")
	sid := n.OpenAs(ana, app, nil).Session.ID
	ctx := ana.Context(n.Ctx)
	c, err := n.App.Callers.Session(ctx, sid)
	require.NoError(t, err)
	tgt, err := n.App.Roots.OpenInstance(ctx, c, "seat", "")
	require.NoError(t, err)
	post := func(text string) {
		b, _ := json.Marshal(map[string]any{"text": text})
		_, err := n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: tgt.Agent.ID, Payload: b})
		require.NoError(t, err)
		n.Kick()
	}
	post("Book me a seat")
	r := n.WaitQuiet(sid)
	id := tgt.Agent.ID
	assert.Equal(t, "input-required", shownTask(t, r, id)["state"])
	assert.Equal(t, map[string]any{"parts": []any{map[string]any{"text": "Window or aisle?"}}}, shownTask(t, r, id)["message"])
	post("window please")
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return arbortest.Quiet(r) && len(statusesOf(r, id)) == 5 })
	assert.Equal(t, []string{"submitted", "working", "input-required", "working", "completed"}, statusesOf(r, id))
	task := shownTask(t, r, id)
	assert.Equal(t, "completed", task["state"])
	assert.Equal(t, []any{map[string]any{"text": "Seat 12A, window"}}, task["artifacts"].([]any)[0].(map[string]any)["parts"])
	for _, a := range r.Agents {
		if a.ID == id {
			assert.Equal(t, domain.AgentClosed, a.Status, "the task actor ends at a terminal state")
		}
	}
}

const heldAppTS = `import { a2a, actor, agent, bundle, clientTool } from '@arbor/sdk';
const desk = actor('desk', { state: {} }).participants(['customer']).receive(() => {});
const seat = agent('seat', { instructions: 'You book seats.' })
  .tool(clientTool({ name: 'ask_seat', description: 'Ask the customer.', params: { type: 'object', properties: { q: { type: 'string' } } }, timeout: '10m' }))
  .a2aTask();
const c = a2a({ context: desk, task: seat });
export default bundle({ app: 'seats', roots: [...c.roots], session: { roles: { customer: { max: 1, principal: true } }, exposed: [...c.exposed] } });
`

// A held client tool call aimed at the caller moves the agent task to
// input-required with the call as its message; the answer moves it back to
// working, and the reply (onReply 'complete') completes it.
func TestA2AAgentTaskHeldCall(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		u := scripted.LastUserText(req)
		if strings.Contains(u, "Book") && !scripted.CalledSinceUser(req, "ask_seat") {
			return scripted.Calls(scripted.Call{Name: "ask_seat", Args: map[string]any{"q": "Window or aisle?"}})
		}
		return scripted.Text("Booked 12A")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(heldAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer")}}})
	ana := n.Identity("ana", "customer")
	sid := n.OpenAs(ana, app, nil).Session.ID
	ctx := ana.Context(n.Ctx)
	c, err := n.App.Callers.Session(ctx, sid)
	require.NoError(t, err)
	tgt, err := n.App.Roots.OpenInstance(ctx, c, "seat", "")
	require.NoError(t, err)
	b, _ := json.Marshal(map[string]any{"text": "Book me a seat"})
	_, err = n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: tgt.Agent.ID, Payload: b})
	require.NoError(t, err)
	n.Kick()
	r := n.WaitQuiet(sid)
	id := tgt.Agent.ID
	task := shownTask(t, r, id)
	assert.Equal(t, "input-required", task["state"])
	call, _ := task["message"].(map[string]any)["call"].(map[string]any)
	require.NotNil(t, call, "the call is the question")
	assert.Equal(t, "ask_seat", call["tool"])
	callID, _ := call["callId"].(string)
	require.NotEmpty(t, callID)
	b, _ = json.Marshal(map[string]any{"subtype": "call_answer", "call_id": callID, "result": map[string]any{"text": "window"}})
	_, err = n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: tgt.Agent.ID, Kind: domain.KindClientEvent, Payload: b})
	require.NoError(t, err)
	n.Kick()
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return arbortest.Quiet(r) && len(statusesOf(r, id)) == 5 })
	assert.Equal(t, []string{"submitted", "working", "input-required", "working", "completed"}, statusesOf(r, id))
	assert.Equal(t, []any{map[string]any{"text": "Booked 12A"}}, shownTask(t, r, id)["artifacts"].([]any)[0].(map[string]any)["parts"])
}
