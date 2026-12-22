package loop_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// A tool call's idempotency key is its id (model.md §3.3), so a different
// call must carry a different id. Some providers number the calls of each
// response from zero (call_0; model/chat and model/anthropic do when the
// provider sends none): the second turn's call_0 is another call than the
// first's, and the loop stamps it with an id of its own, as it already did
// for a repeat within one activation.
func TestARepeatedProviderCallIDIsAnotherCall(t *testing.T) {
	h := newHarness(t)
	var keys []string
	tool := domain.LoopTool{Name: "book", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			keys = append(keys, call.ID())
			return json.RawMessage(`{"booked":true}`), nil
		}}
	turn := func(seq int64) {
		h.gw.plan = []reply{{calls: []domain.Item{call("call_0", "book", `{}`)}}, {text: "booked"}}
		req := h.request(h.turn([]domain.Message{h.msg(seq, domain.KindUserMsg, `{"text":"book it"}`)}))
		req.Tools = []domain.LoopTool{tool}
		assert.Equal(t, "booked", h.run(req).Reply)
		h.commitCheckpoints()
	}
	turn(1)
	turn(2)
	require.Len(t, keys, 2)
	assert.Equal(t, "call_0", keys[0], "the provider's id, when it is new to the conversation")
	assert.NotEqual(t, keys[0], keys[1], "another call, another key")
	assertPaired(t, h.gw.requests()[len(h.gw.requests())-1].Items, keys)

	// within one activation: two responses that both say call_0
	h = newHarness(t)
	keys = nil
	h.gw.plan = []reply{{calls: []domain.Item{call("call_0", "book", `{}`)}}, {calls: []domain.Item{call("call_0", "book", `{}`)}}, {text: "booked twice"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"book two"}`)}))
	req.Tools = []domain.LoopTool{tool}
	assert.Equal(t, "booked twice", h.run(req).Reply)
	require.Len(t, keys, 2)
	assert.NotEqual(t, keys[0], keys[1])
	assertPaired(t, h.gw.requests()[len(h.gw.requests())-1].Items, keys)
}

// assertPaired checks that the history pairs each call with its result by
// the id the tool was run under: keys, in order.
func assertPaired(t *testing.T, items []domain.Item, keys []string) {
	t.Helper()
	var calls, results []string
	for _, it := range items {
		switch it.Kind() {
		case domain.ItemFunctionCall:
			calls = append(calls, it.CallID)
		case domain.ItemFunctionCallResult:
			results = append(results, it.CallID)
		}
	}
	assert.Equal(t, keys, calls, "the journal's call ids are the ones the tool ran under")
	assert.Equal(t, keys, results, "each result pairs with its call")
}

// A call's id is unique in the whole conversation, not only in the window
// (defect pass P1): the ids a provider numbered from zero leave the window
// with a fold, and the next call_0 is still another call. The ids the agent
// kept as its own ride in its state (domain.CallsState), never recomputed
// from the window, so a later activation, its window holding none of them,
// still knows them.
func TestACallIDStaysUniqueAcrossACompaction(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Window = 4; c.Artifacts = memory.NewArtifactStore() })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	var keys []string
	tool := domain.LoopTool{Name: "book", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			keys = append(keys, call.ID())
			return json.RawMessage(`{"booked":true}`), nil
		}}
	turn := func(seq int64, plan ...reply) {
		h.gw.plan = plan
		req := h.request(h.turn([]domain.Message{h.msg(seq, domain.KindUserMsg, `{"text":"book it"}`)}))
		req.Tools = []domain.LoopTool{tool}
		res := h.run(req)
		assert.Equal(t, "booked", res.Reply)
		if res.State != nil {
			h.agent.State = res.State
		}
		h.commitCheckpoints()
	}
	booking := []reply{{calls: []domain.Item{call("call_0", "book", `{}`)}}, {text: "booked"}}
	turn(1, booking...)
	for i := 2; i <= 4; i++ {
		h.commit(turnRow(i), true)
	}
	// the window outgrew itself: the fold covers the first turn, call_0 with it
	turn(9, append([]reply{{text: "Earlier: a booking was made."}}, booking...)...)
	folded := false
	for _, r := range h.gw.requests() {
		folded = folded || strings.Contains(strings.ToLower(r.Instructions), "summar")
	}
	require.True(t, folded, "the conversation was compacted")
	// and a later activation, its window holding none of the provider's ids
	turn(10, booking...)
	require.Len(t, keys, 3)
	assert.Equal(t, "call_0", keys[0])
	assert.NotEqual(t, keys[0], keys[1], "a call after the fold is another call")
	assert.NotEqual(t, keys[0], keys[2], "so is one in a later activation")
	assert.NotEqual(t, keys[1], keys[2])
}
