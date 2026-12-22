package arbor

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"

	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// The views read what the instruments record, by the same names: a
// drift between telemetry's instrument names and the views' reads every
// value as zero, and this fails.
func TestViewsReadTheInstruments(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	clock := memory.NewClock(t0)
	tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(ctx) })
	m := tel.Instruments().WithNode("n1")
	require.NoError(t, m.Sample(ctx, clock.Now()))

	d := telemetry.Dims{App: "shop", Definition: "shop:main:1"}
	m.Claimed(ctx, d)
	m.TurnEnded(ctx, d, "final", 2*time.Second)
	m.Parked(ctx, d, "crash")
	m.Residents(ctx, map[telemetry.Dims]int{d: 3})
	m.LLMCalled(ctx, d, telemetry.LLMCall{Provider: "anthropic", Model: "m1", Outcome: "served", Input: 100, Output: 7, Latency: 3 * time.Second})
	m.ToolCalled(ctx, d, "search", telemetry.ToolError, 20*time.Millisecond)
	calls, _ := tel.Meter("arbor.llm").Int64Counter(telemetry.MetricLLMCalls)
	calls.Add(ctx, 1, telemetryAttrs("anthropic", "m1", "failed"))
	clock.Advance(10 * time.Second)
	require.NoError(t, m.Sample(ctx, clock.Now()))

	u := usecase.ReadView{Store: nodeMetrics{m: m, clock: clock}, Clock: clock, Node: "n1"}
	rt, err := u.Do(ctx, usecase.ViewQuery{View: "runtime", Window: "5m"})
	require.NoError(t, err)
	require.Len(t, rt.Rows, 1)
	v := rt.Rows[0].Values
	assert.Equal(t, "shop:main:1", rt.Rows[0].Key["definition"])
	assert.Equal(t, 1.0, v["claims"])
	assert.Equal(t, 1.0, v["turns.final"])
	assert.Equal(t, 1.0, v["parks.crash"])
	assert.Equal(t, 3.0, v["residents"])
	assert.Positive(t, v["turn_p50"])

	llm, err := u.Do(ctx, usecase.ViewQuery{View: "llm", Window: "5m", By: "app", App: "shop"})
	require.NoError(t, err)
	require.Len(t, llm.Rows, 1)
	assert.Equal(t, 100.0, llm.Rows[0].Values["tokens_in"])
	assert.Equal(t, 1.0, llm.Rows[0].Values["errors"], "the gateway's attempt counter, by the app from its facets")
	assert.Positive(t, llm.Rows[0].Values["latency_p50"])

	tools, err := u.Do(ctx, usecase.ViewQuery{View: "tools", Window: "5m"})
	require.NoError(t, err)
	assert.Equal(t, 1.0, tools.Rows[0].Values["error"])

	proc, err := u.Do(ctx, usecase.ViewQuery{View: "process", Window: "5m"})
	require.NoError(t, err)
	require.Len(t, proc.Rows, 1)
	assert.Positive(t, proc.Rows[0].Values["goroutines"])
	for _, s := range proc.Series {
		if s.Name == "goroutines" {
			assert.Len(t, s.Points, 2, "one point per sample")
		}
	}
}

// telemetryAttrs are the gateway's attempt attributes with the facet dims.
func telemetryAttrs(provider, model, outcome string) metric.MeasurementOption {
	return metric.WithAttributes(telemetry.KeyLLMProvider.String(provider), telemetry.KeyLLMRequestModel.String(model), telemetry.KeyLLMOutcome.String(outcome),
		telemetry.KeyNodeID.String("n1"), telemetry.KeyBundleApp.String("shop"), telemetry.KeyDefinitionURN.String("shop:main:1"))
}
