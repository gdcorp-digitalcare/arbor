package telemetry_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/loaapp/arbor/telemetry"
)

// A counter recorded through a meter is readable from the in-memory sink
// with its attributes, the way the admin route and the UI read it.
func TestMetricsAreReadableInMemory(t *testing.T) {
	ctx := context.Background()
	tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	defer tel.Shutdown(ctx)
	calls, err := tel.Meter("arbor.llm").Int64Counter(telemetry.MetricLLMCalls)
	require.NoError(t, err)
	calls.Add(ctx, 2, metric.WithAttributes(telemetry.KeyLLMProvider.String("anthropic"), telemetry.KeyLLMOutcome.String("served")))
	calls.Add(ctx, 1, metric.WithAttributes(telemetry.KeyLLMProvider.String("anthropic"), telemetry.KeyLLMOutcome.String("failed")))
	spent, err := tel.Meter("arbor.llm").Int64Counter(telemetry.MetricLLMCostMicros, metric.WithUnit("{micro_usd}"))
	require.NoError(t, err)
	spent.Add(ctx, 1500, metric.WithAttributes(attribute.String("cost.source", "price_sheet")))

	ms, err := tel.Metrics(ctx)
	require.NoError(t, err)
	byKey := map[string]telemetry.Metric{}
	for _, m := range ms {
		byKey[m.Name+"|"+m.Attributes["llm.outcome"]+"|"+m.Attributes["cost.source"]] = m
	}
	assert.EqualValues(t, 2, byKey["arbor.llm.calls|served|"].Value)
	assert.EqualValues(t, 1, byKey["arbor.llm.calls|failed|"].Value)
	assert.Equal(t, "anthropic", byKey["arbor.llm.calls|served|"].Attributes["llm.provider"])
	assert.EqualValues(t, 1500, byKey["arbor.llm.cost_micros||price_sheet"].Value)
	assert.Equal(t, "{micro_usd}", byKey["arbor.llm.cost_micros||price_sheet"].Unit)

	off, err := telemetry.New(ctx, telemetry.Config{ServiceName: "test"})
	require.NoError(t, err)
	defer off.Shutdown(ctx)
	ms, err = off.Metrics(ctx)
	require.NoError(t, err)
	assert.Nil(t, ms, "no in-memory sink, nothing to read")
}
