package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/telemetry"
)

// A model call records its tokens by direction and its latency against
// what served; a tool call records its outcome and latency; a call the
// repeat-failure guard refuses counts as blocked, with no latency. The
// node comes from the context's facets, the app and the definition from
// the agent.
func TestLoopRecordsModelAndToolMetrics(t *testing.T) {
	ctx := context.Background()
	tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(ctx) })
	h := newHarness(t, func(c *loop.Config) { c.Metrics = tel.Instruments(); c.MaxRepeatFailures = 1 })
	served := domain.Served{Provider: "anthropic", Model: "m1"}
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "lookup", `{}`), call("c2", "flaky", `{}`)}, usage: domain.Usage{Input: 100, Output: 20, CacheRead: 30}, served: served},
		{calls: []domain.Item{call("c3", "flaky", `{}`)}, usage: domain.Usage{Input: 10, Output: 5}, served: served},
		{text: "done", served: served},
	}
	obj := json.RawMessage(`{"type":"object"}`)
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{
		{Name: "lookup", Parameters: obj, Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			h.clock.Advance(250 * time.Millisecond)
			return json.RawMessage(`{"ok":true}`), nil
		}},
		{Name: "flaky", Parameters: obj, Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return nil, errors.New("down")
		}},
	}
	_, err = h.engine.Run(telemetry.WithFacets(ctx, telemetry.Facets{NodeID: "n1"}), req)
	require.NoError(t, err)

	m := tel.Instruments()
	require.NoError(t, m.Sample(ctx, h.clock.Now()))
	got := map[string]float64{}
	sums := map[string]float64{}
	for _, w := range m.Window(time.Time{}) {
		if strings.HasPrefix(w.Name, "arbor.process.") {
			continue // the sample's own
		}
		assert.Equal(t, "n1", w.Attributes["node.id"], w.Name)
		assert.Equal(t, "care", w.Attributes["bundle.app"], w.Name)
		assert.Equal(t, "care:front:1", w.Attributes["agent.definition_urn"], w.Name)
		assert.NotContains(t, w.Attributes, "session.id")
		key := w.Name + "|" + w.Attributes["llm.token.direction"] + w.Attributes["tool.outcome"] + w.Attributes["gen_ai.tool.name"]
		got[key] += w.Value
		sums[key] += w.Sum
	}
	assert.Equal(t, 110.0, got[telemetry.MetricLLMTokens+"|input"])
	assert.Equal(t, 25.0, got[telemetry.MetricLLMTokens+"|output"])
	assert.Equal(t, 30.0, got[telemetry.MetricLLMTokens+"|cache_read"])
	assert.Equal(t, 3.0, got[telemetry.MetricLLMLatency+"|"], "three model calls observed")
	assert.Equal(t, 1.0, got[telemetry.MetricToolCalls+"|oklookup"])
	assert.Equal(t, 1.0, got[telemetry.MetricToolCalls+"|errorflaky"])
	assert.Equal(t, 1.0, got[telemetry.MetricToolCalls+"|blockedflaky"], "the repeated failure is refused")
	assert.Equal(t, 1.0, got[telemetry.MetricToolLatency+"|oklookup"])
	assert.InDelta(t, 0.25, sums[telemetry.MetricToolLatency+"|oklookup"], 1e-9, "latency on the injected clock")
	assert.Zero(t, got[telemetry.MetricToolLatency+"|blockedflaky"], "a refused call has no latency")
}
