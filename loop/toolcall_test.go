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
)

// The loop hands each tool call its own handle: the call's id, the agent it
// runs for, and the node's injected Random.
func TestEachCallGetsItsOwnHandle(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Random = domain.SeededRandom(5) })
	var ids []string
	var refs []domain.AgentRef
	var draws []int
	probe := domain.LoopTool{Name: "probe", Parameters: json.RawMessage(`{"type":"object"}`), Annotations: domain.ToolAnnotations{ReadOnly: true},
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			ids = append(ids, call.ID())
			refs = append(refs, call.Agent())
			draws = append(draws, call.Random().Intn(1000))
			return json.RawMessage(`{}`), nil
		}}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "probe", `{}`)}}, {calls: []domain.Item{call("c2", "probe", `{}`)}}, {text: "done"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{probe}
	h.run(req)

	assert.Equal(t, []string{"c1", "c2"}, ids)
	require.Len(t, refs, 2)
	assert.Equal(t, domain.AgentRef{SessionID: "s1", AgentID: "a1", DefinitionURN: "care:front:1", Epoch: 3}, refs[0])
	want := domain.SeededRandom(5)
	assert.Equal(t, []int{want.Intn(1000), want.Intn(1000)}, draws, "the node's Random, not a fresh one")
}

// A tool's progress is a frame on the agent's live stream (DeltaSink) with
// the call's id and the tool's name: never journaled, never on the ledger,
// never in the outbox. Frames closer together than ToolProgressInterval
// are dropped, and the text is capped.
func TestToolProgressIsALiveFrameOnly(t *testing.T) {
	h := newHarness(t)
	search := domain.LoopTool{Name: "web_search", Parameters: json.RawMessage(`{"type":"object"}`), Annotations: domain.ToolAnnotations{ReadOnly: true},
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			call.Progress("searching…")
			call.Progress("still searching") // within the interval: dropped
			h.clock.Advance(domain.ToolProgressInterval)
			call.Progress(strings.Repeat("x", domain.MaxToolProgressChars+10))
			return json.RawMessage(`{"hits":0}`), nil
		}}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "web_search", `{}`)}}, {text: "nothing found"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{search}
	res := h.run(req)

	h.mu.Lock()
	got := append([]domain.ToolProgress(nil), h.progress...)
	h.mu.Unlock()
	require.Len(t, got, 2)
	assert.Equal(t, domain.ToolProgress{CallID: "c1", Tool: "web_search", Text: "searching…"}, got[0])
	assert.Len(t, got[1].Text, domain.MaxToolProgressChars)
	for _, c := range h.checkpoints {
		assert.NotContains(t, string(c.entries), "searching", "progress is not journaled")
		for _, e := range c.events {
			assert.NotContains(t, string(e.Payload), "searching", "nor on the ledger")
		}
	}
	for _, o := range domain.SentOutbox(res.Send) {
		assert.NotEqual(t, domain.StreamKindToolProgress, o.Kind, "nor in the outbox")
	}
}

// Who sees progress is the surface's decision: a customer-facing one does
// not pass it on unless it says so; an operators' one does.
func TestToolProgressFollowsTheSurfacesExposure(t *testing.T) {
	yes := true
	for name, tc := range map[string]struct {
		http domain.HTTPConfig
		want int
	}{
		"customer surface":         {domain.HTTPConfig{Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceCustomer)}}, 0},
		"customer surface, opt in": {domain.HTTPConfig{Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceCustomer)}, Events: &domain.EventExposure{ToolProgress: &yes}}, 1},
		"operators' surface":       {domain.HTTPConfig{Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)}}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			raw, err := json.Marshal(tc.http)
			require.NoError(t, err)
			h.agent.Modules = map[string]json.RawMessage{domain.ModuleHTTP: raw}
			tool := domain.LoopTool{Name: "web_search", Parameters: json.RawMessage(`{"type":"object"}`), Annotations: domain.ToolAnnotations{ReadOnly: true},
				Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
					call.Progress("searching…")
					return json.RawMessage(`{}`), nil
				}}
			h.gw.plan = []reply{{calls: []domain.Item{call("c1", "web_search", `{}`)}}, {text: "done"}}
			req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
			req.Tools = []domain.LoopTool{tool}
			h.run(req)
			h.mu.Lock()
			defer h.mu.Unlock()
			assert.Len(t, h.progress, tc.want)
		})
	}
}
