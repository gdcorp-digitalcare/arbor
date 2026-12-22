package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// Found by the soak rerun (2026-10-02): `views/llm?by=model` split one
// model's calls across two rows. The gateway counts an attempt under
// llm.request_model (what was asked for, "gpt-4.1-mini") and its cost,
// tokens and latency under llm.model (what served, the provider's dated
// snapshot "gpt-4.1-mini-2025-04-14"); dimAttr reads llm.model first and
// falls back to the request model, so the real node showed
// {model: gpt-4.1-mini, calls: 10, latency_p50: 0, no cost} beside
// {model: gpt-4.1-mini-2025-04-14, cost_micros: 9288, tokens, latency, no
// calls}. Neither row is right: error_rate, cost per call and latency per
// call all need the call count and the spend on one row.
func TestSoakRerunLLMViewKeepsACallAndItsCostOnOneRow(t *testing.T) {
	clock := memory.NewClock(T0)
	store := &fakeMetrics{samples: []telemetry.MetricSample{
		counter("arbor.llm.calls", 10, "llm.provider", "responses", "llm.request_model", "gpt-4.1-mini", "llm.outcome", "served"),
		counter("arbor.llm.cost_micros", 9288, "llm.provider", "responses", "llm.model", "gpt-4.1-mini-2025-04-14"),
		counter("arbor.llm.tokens", 19776, "llm.model", "gpt-4.1-mini-2025-04-14", "llm.token.direction", "input"),
		histogram("arbor.llm.latency_seconds", []float64{4, 4, 2, 0}, "llm.model", "gpt-4.1-mini-2025-04-14", "llm.outcome", "served"),
	}}
	u := usecase.ReadView{Store: store, Clock: clock, Node: "n1"}
	res, err := u.Do(context.Background(), usecase.ViewQuery{View: "llm", Window: "15m", By: "model"})
	require.NoError(t, err)
	require.Len(t, res.Rows, 1, "one model's calls, cost, tokens and latency are one row: %v", res.Rows)
	v := res.Rows[0].Values
	assert.Equal(t, 10.0, v["calls"])
	assert.Equal(t, 9288.0, v["cost_micros"])
	assert.Equal(t, 19776.0, v["tokens_in"])
	assert.Greater(t, v["latency_p50"], 0.0)
}
