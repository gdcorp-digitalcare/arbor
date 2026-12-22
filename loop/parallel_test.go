package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// gate is a tool that reports it started and then blocks until released; a
// test holds every gate open to prove the calls were in flight together.
type gate struct {
	name    string
	started chan string
	release chan struct{}
}

func (g gate) tool() domain.LoopTool {
	return domain.LoopTool{Name: g.name, Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(ctx context.Context, _ domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			g.started <- g.name
			select {
			case <-g.release:
				return json.RawMessage(`"` + g.name + `"`), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}}
}

// The calls of one model response run concurrently (Promise.all): all three
// are in flight before any returns, they settle in any order, and their
// results are journaled in call order, one checkpoint each, as before.
func TestOneResponsesToolCallsRunTogetherAndJournalInCallOrder(t *testing.T) {
	h := newHarness(t)
	started := make(chan string, 3)
	gates := []gate{
		{name: "alpha", started: started, release: make(chan struct{})},
		{name: "beta", started: started, release: make(chan struct{})},
		{name: "gamma", started: started, release: make(chan struct{})},
	}
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "alpha", `{}`), call("c2", "beta", `{}`), call("c3", "gamma", `{}`)}},
		{text: "all back"},
	}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, func(tc *domain.Activation) { tc.Deltas = nil }))
	for _, g := range gates {
		req.Tools = append(req.Tools, g.tool())
	}
	done := make(chan domain.LoopResult, 1)
	go func() {
		res, err := h.engine.Run(context.Background(), req)
		require.NoError(t, err)
		done <- res
	}()
	// every call starts before any is released: they are in flight together
	inFlight := map[string]bool{}
	for range 3 {
		inFlight[<-started] = true
	}
	assert.Equal(t, map[string]bool{"alpha": true, "beta": true, "gamma": true}, inFlight)
	// settle them backwards: the journal still goes by call order
	close(gates[2].release)
	close(gates[1].release)
	close(gates[0].release)
	res := <-done

	assert.Equal(t, "all back", res.Reply)
	require.Len(t, h.checkpoints, 5, "the response, one checkpoint per result, the answer")
	items := h.journaled()
	assert.Equal(t, []string{"user", "function_call", "function_call", "function_call", "function_call_result", "function_call_result", "function_call_result", "assistant"}, kinds(items))
	assert.Equal(t, []string{"c1", "c2", "c3"}, []string{items[4].CallID, items[5].CallID, items[6].CallID})
	assert.Equal(t, []string{"alpha", "beta", "gamma"}, []string{items[4].OutputText(), items[5].OutputText(), items[6].OutputText()})
	for i := 1; i <= 3; i++ {
		require.Len(t, h.checkpoints[i].calls(), 1, "every call is costed on its own result")
		assert.Equal(t, items[3+i].Name, h.checkpoints[i].calls()[0].Name)
		assert.EqualValues(t, 1, h.checkpoints[i].meter.Get(domain.CounterToolCalls))
	}
	assert.EqualValues(t, 2, res.Meter.Get(domain.CounterModelCalls), "two model calls")
	assert.EqualValues(t, 3, res.Meter.Get(domain.CounterToolCalls), "and three tool calls")
}

// A failing call among parallel ones is journaled as its own error result;
// the others land as they did, and the guardrail counts only the failure.
func TestAFailingParallelCallIsItsOwnResult(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.MaxRepeatFailures = 1 })
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "fine", `{"n":1}`), call("c2", "boom", `{}`), call("c3", "fine", `{"n":3}`)}},
		{calls: []domain.Item{call("c4", "fine", `{"n":1}`), call("c5", "boom", `{}`)}},
		{text: "noted"},
	}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	var mu sync.Mutex
	booms := 0
	req.Tools = []domain.LoopTool{
		{Name: "fine", Parameters: json.RawMessage(`{"type":"object"}`),
			Call: func(_ context.Context, _ domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				return args, nil
			}},
		{Name: "boom", Parameters: json.RawMessage(`{"type":"object"}`),
			Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
				mu.Lock()
				booms++
				mu.Unlock()
				return nil, errors.New("kaboom")
			}},
	}
	res := h.run(req)
	assert.Equal(t, "noted", res.Reply)
	var results []domain.Item
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemFunctionCallResult {
			results = append(results, it)
		}
	}
	require.Len(t, results, 5)
	assert.Equal(t, []string{"c1", "c2", "c3", "c4", "c5"}, []string{results[0].CallID, results[1].CallID, results[2].CallID, results[3].CallID, results[4].CallID})
	assert.JSONEq(t, `{"n":1}`, results[0].OutputText())
	assert.Contains(t, results[1].OutputText(), "kaboom")
	assert.JSONEq(t, `{"n":3}`, results[2].OutputText())
	assert.JSONEq(t, `{"n":1}`, results[3].OutputText(), "a call that succeeded is never blocked")
	assert.Contains(t, results[4].OutputText(), "blocked", "the failure counted: its repeat is blocked")
	assert.Equal(t, 1, booms)
}

// MaxParallelTools bounds the calls in flight; dispatch is in call order, so
// at a bound of one the calls run one after another as they used to.
func TestMaxParallelToolsBoundsTheCallsInFlight(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.MaxParallelTools = 1 })
	var mu sync.Mutex
	var trace []string
	mark := func(s string) {
		mu.Lock()
		trace = append(trace, s)
		mu.Unlock()
	}
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "step", `{"n":"1"}`), call("c2", "step", `{"n":"2"}`), call("c3", "step", `{"n":"3"}`)}},
		{text: "done"},
	}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{{Name: "step", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, _ domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			var in struct {
				N string `json:"n"`
			}
			_ = json.Unmarshal(args, &in)
			mark("start " + in.N)
			mark("end " + in.N)
			return args, nil
		}}}
	h.run(req)
	assert.Equal(t, []string{"start 1", "end 1", "start 2", "end 2", "start 3", "end 3"}, trace)
}

// join ends the turn once every call of the response has settled: a spawn
// beside it in the same response is still staged.
func TestEndsTurnIsHonoredAfterEveryCallSettles(t *testing.T) {
	h := newHarness(t, childrenOf("k1"))
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "join", `{"child_ids":["k1"]}`), call("c2", "spawn", `{"template":"researcher","task":"alpha"}`)}},
		{text: "never asked"},
	}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1, "the spawn beside the join ran")
	_, pending := domain.JoinOf(res.State)
	assert.True(t, pending)
	assert.Len(t, h.gw.requests(), 1, "join ended the turn")
	assert.Equal(t, "", res.Reply)
	items := h.journaled()
	assert.Equal(t, []string{"c1", "c2"}, []string{items[3].CallID, items[4].CallID}, "results in call order")
}
