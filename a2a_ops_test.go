package arbor_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
)

// The operations over the composition (docs/2026-11-07-design-a2a.md §5): a message
// with neither id opens a context and a task, which asks; the answer by
// the task's id completes it with the receipt stored as an artifact; a
// second task in the context; the task read and listed; a retried send
// lands once; a cancel the task honours; a task the actor rejects.
func TestA2AOperations(t *testing.T) {
	n, app := a2aNode(t, nil)
	ana := n.Identity("ana", "customer")
	cl := newA2AClient(t, n, app, "agents", "front", ana.Token)

	first := cl.send(a2aText("m1", "a lamp"))
	assert.Equal(t, "TASK_STATE_INPUT_REQUIRED", first.Status.State)
	assert.Equal(t, "Where should we ship it?", first.question())
	require.NotEmpty(t, first.ContextID)
	again := cl.send(a2aText("m1", "a lamp"))
	assert.Equal(t, first.ID, again.ID, "a retried send reaches the task it opened")
	assert.Equal(t, first.ContextID, again.ContextID)

	done := cl.send(map[string]any{"message": map[string]any{"messageId": "m2", "role": "ROLE_USER", "contextId": first.ContextID, "taskId": first.ID,
		"parts": []any{map[string]any{"data": map[string]any{"address": "12 Elm St"}}}}})
	assert.Equal(t, "TASK_STATE_COMPLETED", done.Status.State)
	require.Len(t, done.Artifacts, 1)
	assert.Equal(t, "Shipped a lamp to 12 Elm St", *done.Artifacts[0].Parts[0].Text)
	assert.Equal(t, "text/plain", done.Artifacts[0].Parts[0].MediaType)
	assert.Equal(t, "receipt", done.Artifacts[0].Metadata["arbor.kind"], "a real artifact of the artifacts module")
	var roles []string
	for _, h := range done.History {
		roles = append(roles, h.Role)
	}
	assert.Equal(t, []string{"ROLE_USER", "ROLE_AGENT", "ROLE_USER"}, roles, "the request, the question and the answer, once each")

	var got a2aTask
	cl.must("GetTask", map[string]any{"id": first.ID, "historyLength": 1}, &got)
	assert.Equal(t, "TASK_STATE_COMPLETED", got.Status.State)
	assert.Len(t, got.History, 1)

	_, e := cl.call("SendMessage", a2aText("m3", "more", first.ContextID, first.ID))
	require.NotNil(t, e)
	assert.Equal(t, -32004, e.Code, "a terminal task takes no more")

	second := cl.send(a2aText("m4", "a chair", first.ContextID))
	assert.Equal(t, first.ContextID, second.ContextID, "a second task in the context")
	assert.NotEqual(t, first.ID, second.ID)
	var list struct {
		Tasks     []a2aTask `json:"tasks"`
		TotalSize int       `json:"totalSize"`
	}
	cl.must("ListTasks", map[string]any{"contextId": first.ContextID}, &list)
	require.Len(t, list.Tasks, 2)
	assert.Equal(t, second.ID, list.Tasks[0].ID, "newest first")
	cl.must("ListTasks", map[string]any{"pageSize": 1}, &list)
	assert.Len(t, list.Tasks, 1)
	assert.Equal(t, 2, list.TotalSize)

	var canceled a2aTask
	cl.must("CancelTask", map[string]any{"id": second.ID}, &canceled)
	assert.Equal(t, "TASK_STATE_CANCELED", canceled.Status.State)
	_, e = cl.call("CancelTask", map[string]any{"id": second.ID})
	require.NotNil(t, e)
	assert.Equal(t, -32002, e.Code, "a terminal task is not cancelable")

	rejected := cl.send(a2aText("m5", "a dragon", first.ContextID))
	assert.Equal(t, "TASK_STATE_REJECTED", rejected.Status.State)
	assert.Equal(t, "we do not sell dragons", rejected.question())

	// another customer reaches none of it
	bo := newA2AClient(t, n, app, "agents", "front", n.Identity("bo", "customer").Token)
	_, e = bo.call("GetTask", map[string]any{"id": first.ID})
	require.NotNil(t, e)
	assert.Equal(t, -32001, e.Code)
	_, e = bo.call("SendMessage", a2aText("b1", "hi", first.ContextID))
	require.NotNil(t, e)
	assert.Equal(t, -32001, e.Code)
	cl2 := struct{ Tasks []a2aTask }{}
	bo.must("ListTasks", map[string]any{}, &cl2)
	assert.Empty(t, cl2.Tasks)
}

// What the binding refuses: no version, a part it does not take, an id
// that is no task, a method it does not have, the extended card; and an
// unauthenticated call keeps the API's status.
func TestA2ARefusals(t *testing.T) {
	n, app := a2aNode(t, nil)
	cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
	status, body := cl.post("GetTask", map[string]any{"id": "x"}, nil)
	assert.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, "-32009")
	for method, params := range map[string]any{
		"SendMessage": map[string]any{"message": map[string]any{"messageId": "r", "role": "ROLE_USER", "parts": []any{map[string]any{"url": "https://x.test/a.png"}}}},
	} {
		_, e := cl.call(method, params)
		require.NotNil(t, e)
		assert.Equal(t, -32005, e.Code)
	}
	_, e := cl.call("GetTask", map[string]any{"id": "nope"})
	require.NotNil(t, e)
	assert.Equal(t, -32001, e.Code)
	_, e = cl.call("Frobnicate", map[string]any{})
	require.NotNil(t, e)
	assert.Equal(t, -32601, e.Code)
	_, e = cl.call("GetExtendedAgentCard", map[string]any{})
	require.NotNil(t, e)
	assert.Equal(t, -32007, e.Code)

	anon := newA2AClient(t, n, app, "agents", "front", "")
	status, body = anon.post("GetTask", map[string]any{"id": "x"}, map[string]string{"A2A-Version": "1.0"})
	assert.Equal(t, http.StatusUnauthorized, status, body)
	var env map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	assert.Equal(t, "auth.unauthenticated", env["code"])
}

// A held client tool call aimed at the caller is the task's question, and
// the caller's next message on the task answers it (the edge's answer of
// the held call), after which the agent's reply completes the task.
func TestA2AMessageAnswersAHeldCall(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if strings.Contains(scripted.LastUserText(req), "Book") && !scripted.CalledSinceUser(req, "ask_seat") {
			return scripted.Calls(scripted.Call{Name: "ask_seat", Args: map[string]any{"q": "Window or aisle?"}})
		}
		return scripted.Text("Booked 12A")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(heldAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer")}}})
	n.PutIngress(app, catalog.Ingress{Name: "agents", Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest}, Kind: catalog.IngressA2A, Public: true})
	cl := newA2AClient(t, n, app, "agents", "desk", n.Identity("ana", "customer").Token)
	asked := cl.send(a2aText("s1", "Book me a seat"))
	require.Equal(t, "TASK_STATE_INPUT_REQUIRED", asked.Status.State)
	assert.Contains(t, asked.question(), "ask_seat")
	done := cl.send(a2aText("s2", "window", asked.ContextID, asked.ID))
	require.Equal(t, "TASK_STATE_COMPLETED", done.Status.State)
	require.Len(t, done.Artifacts, 1)
	assert.Equal(t, "Booked 12A", *done.Artifacts[0].Parts[0].Text)
}

// A retried SendMessage (the same messageId from the same caller) stores
// one message and reaches the same task: the message's id is derived from
// the caller and the messageId, so the second send lands nothing new and
// the behavior is never woken for it.
func TestA2ARetriedSendStoresOneMessage(t *testing.T) {
	n, app := a2aNode(t, nil)
	cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
	first := cl.send(a2aText("m1", "a lamp"))
	require.NotEmpty(t, first.ContextID)
	again := cl.send(a2aText("m1", "a lamp"))
	assert.Equal(t, first.ID, again.ID, "the same task")
	assert.Equal(t, first.Status.State, again.Status.State)
	n.WaitQuiet(first.ContextID)
	var users []int64
	for _, e := range n.Ledger(first.ContextID).Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) && e.ToAgent == first.ID {
			users = append(users, e.Seq)
		}
	}
	assert.Len(t, users, 1, "one message stored for the two sends")
}
