package telemetry_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/loaapp/arbor/telemetry"
)

// A window reads a counter's increase against the last point at or before
// its start, a gauge's newest level, a histogram's bucket increases.
func TestMetricStoreWindow(t *testing.T) {
	ctx := context.Background()
	tel := newInMemory(t, telemetry.Config{MetricsRetention: time.Hour, MetricsMaxPoints: 360}) // 10s resolution
	meter := tel.Meter("test")
	c, _ := meter.Int64Counter("c")
	g, _ := meter.Int64Gauge("g")
	h, _ := meter.Float64Histogram("h", metric.WithExplicitBucketBoundaries(1, 2))
	m := tel.Instruments()
	a := metric.WithAttributes(attribute.String("k", "a"))

	c.Add(ctx, 5, a) // before the window
	g.Record(ctx, 1)
	h.Record(ctx, 0.5)
	require.NoError(t, m.Sample(ctx, t0))
	c.Add(ctx, 3, a)
	g.Record(ctx, 7)
	h.Record(ctx, 1.5)
	h.Record(ctx, 1.5)
	require.NoError(t, m.Sample(ctx, t0.Add(5*time.Minute)))

	ws := m.Window(t0.Add(time.Minute))
	assert.Equal(t, 3.0, stat(t, ws, "c", map[string]string{"k": "a"}).Value, "the increase since the window began")
	assert.Equal(t, 7.0, stat(t, ws, "g", nil).Value)
	hw := stat(t, ws, "h", nil)
	assert.Equal(t, 2.0, hw.Value)
	assert.InDelta(t, 3.0, hw.Sum, 1e-9)
	assert.Equal(t, []uint64{0, 2, 0}, hw.Buckets)
	assert.Equal(t, []float64{1, 2}, hw.Bounds)

	all := m.Window(t0.Add(-time.Minute))
	assert.Equal(t, 8.0, stat(t, all, "c", nil).Value, "a series born in the window counts from zero")

	assert.Empty(t, m.Window(t0.Add(10*time.Minute)), "nothing sampled after the window began")

	pts := m.Series("c", t0.Add(time.Minute))
	require.Len(t, pts, 1)
	require.Len(t, pts[0].Points, 2, "the baseline before the window and the point in it")
	assert.Equal(t, 5.0, pts[0].Points[0].Value)
	assert.Equal(t, 8.0, pts[0].Points[1].Value)
}

// Points closer than the resolution coalesce into the newest; the ring is
// bounded by count and by age.
func TestMetricStoreRetention(t *testing.T) {
	ctx := context.Background()
	tel := newInMemory(t, telemetry.Config{MetricsRetention: time.Minute, MetricsMaxPoints: 6}) // 10s resolution
	g, _ := tel.Meter("test").Int64Gauge("g")
	m := tel.Instruments()
	for i := 0; i < 40; i++ { // every 2s for 80s
		g.Record(ctx, int64(i))
		require.NoError(t, m.Sample(ctx, t0.Add(time.Duration(2*i)*time.Second)))
	}
	pts := m.Series("g", time.Time{})[0].Points
	assert.LessOrEqual(t, len(pts), 6, "bounded by count")
	assert.Equal(t, 39.0, pts[len(pts)-1].Value, "the newest sample is kept")
	assert.Equal(t, t0.Add(78*time.Second), pts[len(pts)-1].At)
	for _, p := range pts {
		assert.LessOrEqual(t, t0.Add(78*time.Second).Sub(p.At), time.Minute, "nothing older than retention")
	}
}
