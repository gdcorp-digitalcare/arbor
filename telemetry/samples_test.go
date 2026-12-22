package telemetry_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

func TestMetricQuantileFromBuckets(t *testing.T) {
	// 10 observations: 4 in (0,1], 4 in (1,2], 2 in (2,4]
	h := telemetry.MetricSample{Kind: telemetry.MetricHistogram, Value: 10, Bounds: []float64{1, 2, 4}, Buckets: []float64{4, 4, 2, 0}}
	assert.InDelta(t, 1.25, h.Quantile(0.5), 1e-9, "rank 5 is a quarter into (1,2]")
	assert.InDelta(t, 3.0, h.Quantile(0.9), 1e-9, "rank 9 is halfway into (2,4]")
	assert.InDelta(t, 4.0, h.Quantile(1), 1e-9)

	inf := telemetry.MetricSample{Kind: telemetry.MetricHistogram, Bounds: []float64{1, 2}, Buckets: []float64{0, 0, 3}}
	assert.Equal(t, 2.0, inf.Quantile(0.95), "past the last bound reads as the last bound")
	assert.Zero(t, telemetry.MetricSample{Bounds: []float64{1}, Buckets: []float64{0, 0}}.Quantile(0.5), "nothing observed")

	carried := telemetry.MetricSample{Kind: telemetry.MetricHistogram, P50: 1, P95: 2, P99: 3}
	assert.Equal(t, 2.0, carried.Quantile(0.95), "no buckets: the carried quantile")
}

func TestMergeHistograms(t *testing.T) {
	a := telemetry.MetricSample{Name: "h", Kind: telemetry.MetricHistogram, Value: 2, Sum: 1, Bounds: []float64{1, 2}, Buckets: []float64{2, 0, 0}}
	b := telemetry.MetricSample{Name: "h", Kind: telemetry.MetricHistogram, Value: 2, Sum: 3, Bounds: []float64{1, 2}, Buckets: []float64{0, 2, 0}}
	m := telemetry.MergeHistograms([]telemetry.MetricSample{a, b})
	assert.Equal(t, 4.0, m.Value)
	assert.Equal(t, 4.0, m.Sum)
	assert.Equal(t, []float64{2, 2, 0}, m.Buckets, "same bounds: the buckets add, the quantiles are exact")
	assert.InDelta(t, 1.0, m.Quantile(0.5), 1e-9)

	c := telemetry.MetricSample{Name: "h", Kind: telemetry.MetricHistogram, Value: 1, P50: 7, P95: 9, P99: 9}
	m = telemetry.MergeHistograms([]telemetry.MetricSample{a, b, c})
	assert.Nil(t, m.Buckets, "a sample without buckets makes the merge approximate")
	assert.Equal(t, 7.0, m.P50, "the largest of the samples' quantiles")
	assert.Equal(t, 9.0, m.P95)
}

func TestMetricSamplesRoundTripThroughTheReflection(t *testing.T) {
	in := []telemetry.MetricSample{
		{Name: "arbor.runtime.claims", Kind: telemetry.MetricCounter, Attrs: map[string]string{"agent.definition_urn": "app:main:3", "node.id": "n1"}, Value: 4},
		{Name: "arbor.runtime.residents", Kind: telemetry.MetricGauge, Attrs: map[string]string{"node.id": "n1"}, Value: 2},
		{Name: "arbor.llm.latency_seconds", Kind: telemetry.MetricHistogram, Attrs: map[string]string{"llm.model": "a,b=c}@#"}, Value: 10, Sum: 12,
			Bounds: []float64{1, 2, 4}, Buckets: []float64{4, 4, 2, 0}},
	}
	m := map[string]float64{}
	telemetry.EncodeMetricSamples("5m", in, m)
	telemetry.EncodeMetricSamples("1h", []telemetry.MetricSample{{Name: "arbor.runtime.claims", Kind: telemetry.MetricCounter, Attrs: map[string]string{"node.id": "n1"}, Value: 40}}, m)
	m["garbage"] = 1

	out := telemetry.DecodeMetricSamples(m, "5m")
	require.Len(t, out, 3, "the 5m counter and histogram, and the gauge; not the 1h counter")
	byName := map[string]telemetry.MetricSample{}
	for _, s := range out {
		byName[s.Name] = s
	}
	assert.Equal(t, telemetry.MetricCounter, byName["arbor.runtime.claims"].Kind)
	assert.Equal(t, 4.0, byName["arbor.runtime.claims"].Value)
	assert.Equal(t, "app:main:3", byName["arbor.runtime.claims"].Attrs["agent.definition_urn"])
	assert.Equal(t, telemetry.MetricGauge, byName["arbor.runtime.residents"].Kind)
	h := byName["arbor.llm.latency_seconds"]
	assert.Equal(t, telemetry.MetricHistogram, h.Kind)
	assert.Equal(t, "a,b=c}@#", h.Attrs["llm.model"], "values are escaped")
	assert.Equal(t, 10.0, h.Value)
	assert.Zero(t, h.Sum, "a histogram's sum stays home: no reader reads it")
	for k := range m {
		assert.NotContains(t, k, "#sum")
	}
	assert.InDelta(t, 1.25, h.P50, 1e-9)
	assert.InDelta(t, 1.25, h.Quantile(0.5), 1e-9, "no buckets travel: the carried quantile")

	hour := telemetry.DecodeMetricSamples(m, "1h")
	require.Len(t, hour, 2, "the 1h counter and the gauge")
}

func TestMetricWindow(t *testing.T) {
	d, ok := telemetry.MetricWindow("15m")
	assert.True(t, ok)
	assert.Equal(t, "15m0s", d.String())
	_, ok = telemetry.MetricWindow("2h")
	assert.False(t, ok)
}

// The encoder carries exactly the series a reader decodes (ReflectedBy), and
// every reader's names are carried.
func TestTheReflectionCarriesTheSeriesTheReadersDecode(t *testing.T) {
	carried := map[string]bool{}
	for _, r := range telemetry.ReflectionReaders() {
		names := telemetry.ReflectedBy(r)
		require.NotEmpty(t, names, r)
		for _, n := range names {
			carried[n] = true
			m := map[string]float64{}
			telemetry.EncodeMetricSamples("5m", []telemetry.MetricSample{{Name: n, Kind: telemetry.MetricCounter, Value: 1}}, m)
			assert.NotEmpty(t, m, "reader %s decodes %s, so the reflection carries it", r, n)
			assert.False(t, telemetry.OmittedFromReflection(n))
		}
	}
	assert.ElementsMatch(t, telemetry.ReflectedSeries(), func() []string {
		var out []string
		for n := range carried {
			out = append(out, n)
		}
		return out
	}())
	for _, n := range []string{"arbor.runtime.step.duration_seconds", "arbor.runtime.commit.duration_seconds", "arbor.runtime.notices", "arbor.meter.unpriced_calls", "arbor.redis.pool.idle", "arbor.views.books.held", "arbor.ephemeral.call.duration_seconds", "arbor.runtime.wake.duration_seconds", "arbor.a.series.nobody.reads"} {
		m := map[string]float64{}
		telemetry.EncodeMetricSamples("5m", []telemetry.MetricSample{{Name: n, Kind: telemetry.MetricCounter, Value: 1}}, m)
		assert.Empty(t, m, "no reader decodes %s", n)
		assert.True(t, telemetry.OmittedFromReflection(n))
	}
}
