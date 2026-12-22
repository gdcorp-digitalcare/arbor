//go:build integration

package arbor_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// a2aCall is one JSON-RPC call of the A2A endpoint at the app's
// concierge, through the ingress agents: the result, or the error.
func (s *e2e) a2aCall(app, token, method string, params any) (json.RawMessage, *rpcErr) {
	s.t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	require.NoError(s.t, err)
	status, _, raw := s.rawCall(http.MethodPost, "/v1/apps/"+app+"/ingress/agents/roots/concierge/a2a", token, string(body),
		map[string]string{"A2A-Version": "1.0", "Content-Type": "application/json"})
	require.Equal(s.t, http.StatusOK, status, string(raw))
	var res struct {
		Result json.RawMessage `json:"result"`
		Error  *rpcErr         `json:"error"`
	}
	require.NoError(s.t, json.Unmarshal(raw, &res), string(raw))
	return res.Result, res.Error
}

func (s *e2e) a2aTask(app, token, method string, params any) a2aTask {
	s.t.Helper()
	res, e := s.a2aCall(app, token, method, params)
	require.Nil(s.t, e, "%s: %+v", method, e)
	var out struct {
		Task *a2aTask `json:"task"`
	}
	if method == "SendMessage" {
		require.NoError(s.t, json.Unmarshal(res, &out), string(res))
		require.NotNil(s.t, out.Task)
		return *out.Task
	}
	var t a2aTask
	require.NoError(s.t, json.Unmarshal(res, &t), string(res))
	return t
}

// statuses is the a2a.status states actor emitted, in order.
func (v ledgerView) statuses(actor string) []string {
	var out []string
	for _, r := range v.rows("outbox", "a2a.status") {
		if r.FromAgent != actor {
			continue
		}
		var p struct{ State string }
		_ = json.Unmarshal(r.Payload, &p)
		out = append(out, p.State)
	}
	return out
}

// 21 a2a: an A2A client of the concierge, through an ingress of kind a2a.
// A message opens a context and a task, which works and asks its question
// (input-required); the answer by the task's id completes it with the
// itinerary, a real artifact of the artifacts module; a push config set
// while it asked receives the completed event; a second task in the
// context; a cancel the task honours; a request it rejects. The concierge
// hears every transition. No model is called.
func (s *e2e) a2aSeed(app string) {
	t := s.t
	ctx := domain.WithIdentity(s.ctx, domain.ServiceIdentity(""))
	require.NoError(t, s.app.Stores.Catalog.PutIngress(ctx, catalog.Ingress{App: app, Name: "agents", Kind: catalog.IngressA2A, Public: true,
		Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest}, UpdatedBy: "e2e", UpdatedAt: s.clock.Now()}))
	tok, err := s.app.Issuer.MintUserToken(s.ctx, "cust-a2a", domain.AudienceCustomer, nil, 24*time.Hour)
	require.NoError(t, err)

	var mu sync.Mutex
	var pushed []map[string]json.RawMessage
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]json.RawMessage
		_ = json.Unmarshal(raw, &b)
		mu.Lock()
		pushed = append(pushed, b)
		mu.Unlock()
	}))
	t.Cleanup(hook.Close)

	first := s.a2aTask(app, tok, "SendMessage", a2aText("e1", "Book me a trip to Lisbon"))
	require.Equal(t, "TASK_STATE_INPUT_REQUIRED", first.Status.State)
	assert.Equal(t, "Which date would you like to travel?", first.question())
	s.opened = append(s.opened, first.ContextID)
	_, e := s.a2aCall(app, tok, "CreateTaskPushNotificationConfig", map[string]any{"taskId": first.ID, "id": "hook", "url": hook.URL + "/a2a", "token": "t"})
	require.Nil(t, e, "%+v", e)

	done := s.a2aTask(app, tok, "SendMessage", a2aText("e2", "next Friday", first.ContextID, first.ID))
	require.Equal(t, "TASK_STATE_COMPLETED", done.Status.State)
	require.Len(t, done.Artifacts, 1)
	assert.Equal(t, "# Itinerary\n\nBook me a trip to Lisbon, on next Friday.", *done.Artifacts[0].Parts[0].Text)
	assert.Equal(t, "itinerary", done.Artifacts[0].Metadata["arbor.kind"])
	assert.Equal(t, "text/markdown", done.Artifacts[0].Parts[0].MediaType)
	v := s.ledger(first.ContextID)
	assert.Equal(t, []string{"submitted", "working", "input-required", "working", "completed"}, v.statuses(first.ID))
	assert.NotEmpty(t, v.rows("event", "artifact_written"), "the itinerary is the artifacts module's")
	s.waitFor("the push of the completed event", time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, b := range pushed {
			if raw, ok := b["statusUpdate"]; ok && json.Valid(raw) && string(raw) != "" && strings.Contains(string(raw), "TASK_STATE_COMPLETED") {
				return true
			}
		}
		return false
	}, func() string { mu.Lock(); defer mu.Unlock(); b, _ := json.Marshal(pushed); return string(b) })

	second := s.a2aTask(app, tok, "SendMessage", a2aText("e3", "A trip to Kyoto", first.ContextID))
	assert.Equal(t, first.ContextID, second.ContextID)
	assert.Equal(t, "TASK_STATE_INPUT_REQUIRED", second.Status.State)
	canceled := s.a2aTask(app, tok, "CancelTask", map[string]any{"id": second.ID})
	assert.Equal(t, "TASK_STATE_CANCELED", canceled.Status.State)
	rejected := s.a2aTask(app, tok, "SendMessage", a2aText("e4", "A trip to the moon", first.ContextID))
	assert.Equal(t, "TASK_STATE_REJECTED", rejected.Status.State)

	res, e := s.a2aCall(app, tok, "ListTasks", map[string]any{"contextId": first.ContextID})
	require.Nil(t, e)
	var list struct{ Tasks []a2aTask }
	require.NoError(t, json.Unmarshal(res, &list))
	var states []string
	for _, tk := range list.Tasks {
		states = append(states, tk.Status.State)
	}
	// the scenario's clock stands still: three tasks of one instant, in no order
	assert.ElementsMatch(t, []string{"TASK_STATE_REJECTED", "TASK_STATE_CANCELED", "TASK_STATE_COMPLETED"}, states)

	v = s.ledger(first.ContextID)
	var concierge string
	for _, a := range v.Agents {
		if a.ParentID == "" && a.ID != first.ID && a.ID != second.ID && a.ID != rejected.ID {
			concierge = a.ID
		}
	}
	heard := 0
	for _, r := range v.rows("message", "task_event") {
		if r.ToAgent == concierge {
			heard++
		}
	}
	assert.GreaterOrEqual(t, heard, 11, "the concierge hears every task's transitions and artifacts")
	assert.Zero(t, v.modelCalls(concierge), "no model is called")
}
