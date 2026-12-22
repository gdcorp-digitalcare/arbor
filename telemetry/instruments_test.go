package telemetry_test

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

var t0 = time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)

func newInMemory(t *testing.T, cfg telemetry.Config) *telemetry.Telemetry {
	t.Helper()
	cfg.ServiceName, cfg.InMemory = "test", true
	tel, err := telemetry.New(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	return tel
}

func stat(t *testing.T, ws []telemetry.WindowStat, name string, match map[string]string) telemetry.WindowStat {
	t.Helper()
next:
	for _, w := range ws {
		if w.Name != name {
			continue
		}
		for k, v := range match {
			if w.Attributes[k] != v {
				continue next
			}
		}
		return w
	}
	t.Fatalf("no %s %v among %d stats", name, match, len(ws))
	return telemetry.WindowStat{}
}

// The typed instruments carry the facet dims and their own, and nothing
// recorded means nothing exported: a fresh node's metric listing is empty.
func TestInstrumentsRecordWithFacetDims(t *testing.T) {
	ctx := context.Background()
	tel := newInMemory(t, telemetry.Config{})
	ms, err := tel.Metrics(ctx)
	require.NoError(t, err)
	assert.Empty(t, ms, "instruments exist but nothing was recorded")

	m := tel.Instruments().WithNode("n1")
	d := telemetry.Dims{App: "shop", Definition: "shop:main:3"}
	m.Claimed(ctx, d)
	m.TurnEnded(ctx, d, "final", 1500*time.Millisecond)
	m.Parked(ctx, d, "stalled")
	m.Hibernated(ctx, d)
	m.LeaseLost(ctx, d)
	m.Residents(ctx, map[telemetry.Dims]int{d: 2})
	m.LLMCalled(ctx, d, telemetry.LLMCall{Provider: "anthropic", ModelProvider: "cf", Model: "m1", Outcome: "served", Input: 100, Output: 20, CacheRead: 50, Latency: 2 * time.Second})
	m.ToolCalled(ctx, d, "search", telemetry.ToolOK, 30*time.Millisecond)
	m.ToolRefused(ctx, d, "search", telemetry.ToolBlocked)
	require.NoError(t, m.Sample(ctx, t0))

	ws := m.Window(t0.Add(-time.Minute))
	dims := map[string]string{"node.id": "n1", "bundle.app": "shop", "agent.definition_urn": "shop:main:3"}
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricRuntimeClaims, dims).Value)
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricRuntimeTurns, map[string]string{"turn.exit": "final", "node.id": "n1"}).Value)
	turn := stat(t, ws, telemetry.MetricRuntimeTurnTime, map[string]string{"turn.exit": "final"})
	assert.Equal(t, telemetry.KindHistogram, turn.Kind)
	assert.Equal(t, 1.0, turn.Value)
	assert.InDelta(t, 1.5, turn.Sum, 1e-9)
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricRuntimeParks, map[string]string{"park.reason": "stalled"}).Value)
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricRuntimeHibernates, dims).Value)
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricRuntimeLeaseLost, dims).Value)
	assert.Equal(t, 2.0, stat(t, ws, telemetry.MetricRuntimeResidents, dims).Value)
	assert.Equal(t, 100.0, stat(t, ws, telemetry.MetricLLMTokens, map[string]string{"llm.token.direction": "input", "llm.model": "m1"}).Value)
	assert.Equal(t, 50.0, stat(t, ws, telemetry.MetricLLMTokens, map[string]string{"llm.token.direction": "cache_read"}).Value)
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricLLMLatency, map[string]string{"llm.outcome": "served", "llm.provider": "anthropic", "model.provider": "cf"}).Value)
	assert.Equal(t, 100.0, stat(t, ws, telemetry.MetricLLMTokens, map[string]string{"llm.token.direction": "input", "model.provider": "cf"}).Value, "the provider record rides on the samples")
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricToolCalls, map[string]string{"gen_ai.tool.name": "search", "tool.outcome": "ok"}).Value)
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricToolCalls, map[string]string{"tool.outcome": "blocked"}).Value)
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricToolLatency, map[string]string{"tool.outcome": "ok"}).Value, "a refused call has no latency")
	for _, w := range ws {
		assert.NotContains(t, w.Attributes, "session.id", w.Name)
		assert.NotContains(t, w.Attributes, "agent.id", w.Name)
	}

	// A definition that left the residents reads zero, not its last count.
	m.Residents(ctx, map[telemetry.Dims]int{})
	require.NoError(t, m.Sample(ctx, t0.Add(time.Minute)))
	assert.Equal(t, 0.0, stat(t, m.Window(t0), telemetry.MetricRuntimeResidents, dims).Value)

	var none *telemetry.Metrics
	none.Claimed(ctx, d) // nil-safe
	assert.NoError(t, none.Sample(ctx, t0))
	assert.Nil(t, none.Window(t0))
}

// Sampling reads the process without error; what the platform supplies is
// recorded (CPU and RSS where it can, heap and goroutines everywhere).
func TestProcessGaugesSample(t *testing.T) {
	ctx := context.Background()
	tel := newInMemory(t, telemetry.Config{})
	m := tel.Instruments().WithNode("n1")
	require.NoError(t, m.Sample(ctx, t0))
	busy := 0
	for i := 0; i < 2_000_000; i++ {
		busy += i % 7
	}
	_ = busy
	require.NoError(t, m.Sample(ctx, t0.Add(10*time.Second)))
	ws := m.Window(t0.Add(-time.Second))
	assert.Positive(t, stat(t, ws, telemetry.MetricProcessHeap, map[string]string{"node.id": "n1"}).Value)
	assert.Positive(t, stat(t, ws, telemetry.MetricProcessGoroutines, nil).Value)
	if runtime.GOOS != "windows" && runtime.GOOS != "plan9" && runtime.GOOS != "js" && runtime.GOOS != "wasip1" {
		// every Unix reports the peak resident set (getrusage), in bytes
		assert.Greater(t, stat(t, ws, telemetry.MetricProcessMaxRSS, nil).Value, float64(1<<20), "the peak resident set, in bytes")
	}
	if runtime.GOOS == "linux" {
		assert.Positive(t, stat(t, ws, telemetry.MetricProcessRSS, nil).Value)
		assert.Positive(t, stat(t, ws, telemetry.MetricProcessFDs, nil).Value)
		assert.Positive(t, stat(t, ws, telemetry.MetricProcessCPU, nil).Value)
	}
	series := m.Series(telemetry.MetricProcessGoroutines, t0.Add(-time.Second))
	require.Len(t, series, 1)
	assert.Len(t, series[0].Points, 2, "one point per sample")
	assert.Equal(t, t0.Add(10*time.Second), series[0].Points[1].At, "stamped with the sampler's clock")
}

// A step's wall time and a commit's are histograms of the runtime (the load
// test's per-step latency, docs/model.md §2.4): fine bounds below a
// millisecond, the node's dims, never a session; the in-memory listing
// (GET /v1/admin/metrics) carries a histogram's bounds and per-bucket counts
// beside its count and sum, so a reader can take its quantiles.
func TestStepAndCommitDurationsAreHistogramsWithBuckets(t *testing.T) {
	ctx := context.Background()
	tel := newInMemory(t, telemetry.Config{})
	m := tel.Instruments().WithNode("n1")
	d := telemetry.Dims{App: "shop", Definition: "shop:main:3"}
	m.StepEnded(ctx, d, 3*time.Millisecond)
	m.StepEnded(ctx, d, 40*time.Millisecond)
	m.Committed(ctx, d, 300*time.Microsecond)

	ms, err := tel.Metrics(ctx)
	require.NoError(t, err)
	byName := map[string]telemetry.Metric{}
	for _, x := range ms {
		byName[x.Name] = x
	}
	step := byName[telemetry.MetricRuntimeStepTime]
	assert.EqualValues(t, 2, step.Count)
	assert.InDelta(t, 0.043, step.Value, 1e-9, "a histogram's value is its sum")
	assert.Equal(t, "n1", step.Attributes["node.id"])
	assert.NotContains(t, step.Attributes, "session.id")
	require.NotEmpty(t, step.Bounds)
	require.Len(t, step.Buckets, len(step.Bounds)+1, "one count per bound and the +Inf bucket")
	assert.Less(t, step.Bounds[0], 0.001, "bounds fine enough for a step on a scripted model")
	var total uint64
	for _, c := range step.Buckets {
		total += c
	}
	assert.EqualValues(t, 2, total)
	sample := telemetry.MetricSample{Kind: telemetry.MetricHistogram, Bounds: step.Bounds, Buckets: toFloats(step.Buckets)}
	assert.InDelta(t, 0.0025, sample.Quantile(0.25), 0.0025, "the lower observation's bucket")

	commit := byName[telemetry.MetricRuntimeCommitTime]
	assert.EqualValues(t, 1, commit.Count)
	assert.InDelta(t, 0.0003, commit.Value, 1e-9)
	require.Len(t, commit.Buckets, len(commit.Bounds)+1)

	// a counter carries no buckets
	m.Claimed(ctx, d)
	ms, err = tel.Metrics(ctx)
	require.NoError(t, err)
	for _, x := range ms {
		if x.Name == telemetry.MetricRuntimeClaims {
			assert.Nil(t, x.Bounds)
			assert.Nil(t, x.Buckets)
		}
	}
}

func toFloats(xs []uint64) []float64 {
	out := make([]float64, len(xs))
	for i, x := range xs {
		out[i] = float64(x)
	}
	return out
}

// The renewal histogram's buckets resolve the deadline (LeaseTTL/12, 2.5 s at
// the defaults) and end at the lease (30 s).
func TestRenewBoundsResolveTheDeadlineAndTheLease(t *testing.T) {
	b := telemetry.RenewBounds()
	assert.Contains(t, b, 2.5)
	assert.Contains(t, b, 2.0)
	assert.Contains(t, b, 5.0)
	assert.Equal(t, 30.0, b[len(b)-1])
	assert.IsIncreasing(t, b)
}
