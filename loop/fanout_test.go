package loop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/responses"
)

// Found by a live run (tasks.md §7a): a parent spawned 8 children in one
// response and then called join 8 times with one id each.

// joinCalls is one response of n join calls, one child id each, the i-th
// with a timeout of (i+1)*10 seconds and extra args from extra(i).
func joinCalls(n int, extra func(i int) string) []domain.Item {
	out := make([]domain.Item, 0, n)
	for i := range n {
		args := fmt.Sprintf(`{"child_ids":["k%d"],"timeout_seconds":%d%s}`, i+1, (i+1)*10, extra(i))
		out = append(out, call(fmt.Sprintf("j%d", i+1), "join", args))
	}
	return out
}

func noExtra(int) string { return "" }

func joinWakes(msgs []domain.Message) []domain.Message {
	var out []domain.Message
	for _, m := range msgs {
		if domain.IsJoinTimeout(m) {
			out = append(out, m)
		}
	}
	return out
}

func joinOfWake(t *testing.T, m domain.Message) string {
	t.Helper()
	var p struct {
		Join string `json:"join"`
	}
	require.NoError(t, json.Unmarshal(m.Payload, &p))
	return p.Join
}

func outboxOf(res domain.LoopResult, kind string) []domain.OutboxEvent {
	var out []domain.OutboxEvent
	for _, e := range domain.SentOutbox(res.Send) {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// Joins in one response merge: one join over every listed child, one id,
// one deadline wake at the longest timeout.
func TestJoinsInOneResponseMerge(t *testing.T) {
	h := newHarness(t, childrenOf("k1", "k2", "k3", "k4", "k5", "k6", "k7", "k8"))
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{{calls: joinCalls(8, noExtra)}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))

	join, pending := domain.JoinOf(res.State)
	require.True(t, pending)
	assert.Equal(t, []string{"k1", "k2", "k3", "k4", "k5", "k6", "k7", "k8"}, join.Children, "every child, in call order")
	assert.Equal(t, t0.Add(80*time.Second), join.Deadline, "the longest timeout wins")
	wakes := joinWakes(messagesOf(res.Send))
	require.Len(t, wakes, 1, "exactly one deadline wake")
	assert.Equal(t, join.Deadline, wakes[0].DeliverAt)
	assert.Equal(t, join.ID, joinOfWake(t, wakes[0]), "the wake belongs to the merged join")

	// every join result tells the model what it is waiting for in total
	var results int
	for _, it := range h.journaled() {
		if it.Kind() != domain.ItemFunctionCallResult {
			continue
		}
		results++
		var out struct {
			Waiting []string `json:"waiting"`
		}
		require.NoError(t, json.Unmarshal([]byte(it.OutputText()), &out), it.OutputText())
		assert.Len(t, out.Waiting, 8, it.OutputText())
	}
	assert.Equal(t, 8, results)
	assert.Len(t, h.gw.requests(), 1, "join ends the turn")
}

// A join called while one is pending (a later turn) extends it: the
// children are unioned and the later deadline kept. A join that neither
// moves the deadline nor adds a child keeps the join and its wake; one that
// moves the deadline or adds a child re-ids the join and stages a new wake
// (the wake names the children it waits on, what the wake policy reads:
// field report 2026-10-28, finding 11), so the old one arrives stale.
func TestAJoinExtendsThePendingOne(t *testing.T) {
	pendingState := `{"arbor":{"join":{"id":"j-old","children":["k1","k2"],"deadline":"2026-09-30T12:05:00Z"}}}`

	h := newHarness(t, childrenOf("k1", "k2", "k3", "k4", "k5", "k6", "k7", "k8"))
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.agent.State = json.RawMessage(pendingState)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "join", `{"child_ids":["k2","k1"],"timeout_seconds":30}`)}}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	join, pending := domain.JoinOf(res.State)
	require.True(t, pending)
	assert.Equal(t, []string{"k1", "k2"}, join.Children)
	assert.Equal(t, "j-old", join.ID, "no new child, the deadline did not move: the join and its wake stand")
	assert.Equal(t, t0.Add(5*time.Minute), join.Deadline)
	assert.Empty(t, joinWakes(messagesOf(res.Send)))

	h = newHarness(t, childrenOf("k1", "k2", "k3", "k4", "k5", "k6", "k7", "k8"))
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.agent.State = json.RawMessage(pendingState)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "join", `{"child_ids":["k3","k1"],"timeout_seconds":30}`)}}}
	res = h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	join, pending = domain.JoinOf(res.State)
	require.True(t, pending)
	assert.Equal(t, []string{"k1", "k2", "k3"}, join.Children)
	assert.NotEqual(t, "j-old", join.ID, "a new child re-ids the join: its wake must name it")
	assert.Equal(t, t0.Add(5*time.Minute), join.Deadline, "the deadline did not move")
	added := joinWakes(messagesOf(res.Send))
	require.Len(t, added, 1)
	assert.Equal(t, join.Deadline, added[0].DeliverAt)
	assert.Equal(t, map[string]bool{"k1": true, "k2": true, "k3": true}, domain.JoinedChildren(added), "the new wake names every child joined")
	assert.Contains(t, h.journaled()[2].OutputText(), `"waiting":["k1","k2","k3"]`)

	h = newHarness(t, childrenOf("k1", "k2", "k3", "k4", "k5", "k6", "k7", "k8"))
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.agent.State = json.RawMessage(pendingState)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "join", `{"child_ids":["k3"],"timeout_seconds":600}`)}}}
	res = h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	join, pending = domain.JoinOf(res.State)
	require.True(t, pending)
	assert.Equal(t, []string{"k1", "k2", "k3"}, join.Children)
	assert.Equal(t, t0.Add(10*time.Minute), join.Deadline, "the later deadline")
	assert.NotEqual(t, "j-old", join.ID, "a moved deadline re-ids the join: the old wake is stale")
	wakes := joinWakes(messagesOf(res.Send))
	require.Len(t, wakes, 1)
	assert.Equal(t, join.ID, joinOfWake(t, wakes[0]))
	assert.Equal(t, join.Deadline, wakes[0].DeliverAt)
}

// A join with a message emits one `status` outbox event (not a reply);
// without one, none.
func TestJoinStatusNote(t *testing.T) {
	h := newHarness(t, childrenOf("k1", "k2", "k3", "k4", "k5", "k6", "k7", "k8"))
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{{calls: joinCalls(8, func(i int) string {
		if i == 0 {
			return `,"message":"Checking 8 forecasts, this may take a minute"`
		}
		return ""
	})}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	join, _ := domain.JoinOf(res.State)
	status := outboxOf(res, "status")
	require.Len(t, status, 1)
	assert.JSONEq(t, fmt.Sprintf(`{"text":"Checking 8 forecasts, this may take a minute","join":%q,"children":8}`, join.ID), string(status[0].Payload))
	assert.Equal(t, "", res.Reply, "a status note is not a reply")
	assert.False(t, res.Streamed)

	h = newHarness(t, childrenOf("k1", "k2", "k3", "k4", "k5", "k6", "k7", "k8"))
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{{calls: joinCalls(2, noExtra)}}
	res = h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Empty(t, outboxOf(res, "status"))
}

// fanoutRow is one epoch: a question, n calls of one response, their n
// results, and an answer.
func fanoutRow(n int) string {
	items := []string{`{"type":"message","role":"user","content":"forecast"}`}
	for i := range n {
		items = append(items, fmt.Sprintf(`{"type":"function_call","callId":"c%d","name":"spawn","status":"completed","arguments":"{}"}`, i+1))
	}
	for i := range n {
		items = append(items, fmt.Sprintf(`{"type":"function_call_result","callId":"c%d","name":"spawn","status":"completed","output":"ok"}`, i+1))
	}
	items = append(items, `{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"done"}]}`)
	return "[" + strings.Join(items, ",") + "]"
}

// orphans are the results whose call is not in items ahead of them.
func orphans(items []domain.Item) []string {
	called := map[string]bool{}
	var out []string
	for _, it := range items {
		switch it.Kind() {
		case domain.ItemFunctionCall:
			called[it.CallID] = true
		case domain.ItemFunctionCallResult:
			if !called[it.CallID] {
				out = append(out, it.CallID)
			}
		}
	}
	return out
}

// acceptedByResponses sends items through the Responses adapter's request
// builder: a request it rejects never reaches the server.
func acceptedByResponses(t *testing.T, items []domain.Item) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	p, err := responses.New(model.Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
	require.NoError(t, err)
	for _, err := range p.Generate(context.Background(), model.Request{Model: "m", Items: items}) {
		if err != nil {
			assert.NotEqual(t, model.ClassInvalid, model.ClassOf(err), "the adapter rejected the request: %v", err)
		}
	}
	assert.Positive(t, hits.Load(), "the request was built and sent")
}

// The window must not strand results: a cut inside a run of calls leaves
// the results of the calls it dropped mid-window, and no provider accepts
// an answer without its question.
func TestTheWindowStrandsNoResults(t *testing.T) {
	// 18 items; a window of 13 cuts at the fifth call
	h := newHarness(t, func(c *loop.Config) { c.Window = 13 })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"no_compaction":true}`)
	h.commit(fanoutRow(8), true)
	h.run(h.request(h.turn([]domain.Message{h.msg(3, domain.KindUserMsg, `{"text":"now"}`)})))
	req := h.gw.requests()[0]
	assert.Empty(t, orphans(req.Items))
	assert.Equal(t, []string{"function_call", "function_call", "function_call", "function_call",
		"function_call_result", "function_call_result", "function_call_result", "function_call_result", "assistant", "user"}, kinds(req.Items))
	assert.Equal(t, "c5", req.Items[0].CallID)
	assert.Equal(t, "c5", req.Items[4].CallID)
	acceptedByResponses(t, req.Items)
}

// Compaction's cut obeys the same rule: what it keeps holds no result whose
// call it folded.
func TestCompactionStrandsNoResults(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Window = 14 })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":1}`)
	h.commit(fanoutRow(8), true)
	h.gw.plan = []reply{{text: "Earlier: eight forecasts."}, {text: "answer"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(3, domain.KindUserMsg, `{"text":"now"}`)})))
	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	assert.Empty(t, orphans(reqs[0].Items), "the folded span")
	main := reqs[1]
	assert.Empty(t, orphans(main.Items), "the kept window")
	acceptedByResponses(t, main.Items)
}

// A request the provider rejects as invalid is a bug in the request, not an
// outage: the loop returns it as internal.request_invalid, not retryable,
// and the provider error stays in the chain.
func TestAnInvalidRequestIsNotRetryable(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{err: model.Invalid("responses", `item 7 is a result for call "x", which the conversation never made`)}}
	_, err := h.engine.Run(context.Background(), h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Error(t, err)
	assert.Equal(t, "internal.request_invalid", domain.CodeOf(err))
	assert.True(t, domain.HasCode(err, domain.CodeInternal))
	assert.False(t, domain.IsRetryable(err))
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	assert.Contains(t, err.Error(), "never made")

	// a transient failure is left as it is: the runtime's retry wake reads it
	h = newHarness(t)
	h.gw.plan = []reply{{err: &model.Error{Provider: "responses", Class: model.ClassTransient, Message: "503"}}}
	_, err = h.engine.Run(context.Background(), h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Error(t, err)
	assert.False(t, domain.HasCode(err, "internal.request_invalid"))
	assert.Equal(t, model.ClassTransient, model.ClassOf(err))
}
