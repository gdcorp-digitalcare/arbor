package telemetry_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/telemetry/telemetrytest"
)

// The metric store is the single node's metrics component.
func TestMemorySeries_Contract(t *testing.T) {
	telemetrytest.RunSeries(t, func(t *testing.T) telemetrytest.SeriesStore {
		m := telemetry.NewMemorySeries(telemetry.NewMetricStore(0, 0), telemetrytest.SeriesNode)
		return telemetrytest.SeriesStore{Reader: m, Writer: m,
			Down: func(d bool) {
				if d {
					m.Down(errors.New("down (injected)"))
				} else {
					m.Down(nil)
				}
			},
			FailNext: func() { m.FailNext(errors.New("one read fails (injected)")) }}
	})
}

// A sample hands every hook the store's newest point of each series, at
// the sample's time: what the fleet's writer shares.
func TestMetrics_OnSampleHandsTheLatestPoints(t *testing.T) {
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	m := tel.Instruments().WithNode("n1")
	var got []telemetry.MetricSeries
	var when time.Time
	m.OnSample(func(_ context.Context, at time.Time, latest []telemetry.MetricSeries) { when, got = at, latest })
	now := telemetrytest.T0()
	require.NoError(t, m.Sample(context.Background(), now))
	assert.True(t, now.Equal(when))
	var goroutines *telemetry.MetricSeries
	for i := range got {
		if got[i].Name == telemetry.MetricProcessGoroutines {
			goroutines = &got[i]
		}
	}
	require.NotNil(t, goroutines)
	assert.Len(t, goroutines.Points, 1, "the newest point alone")
	assert.Equal(t, "n1", goroutines.Attributes[string(telemetry.KeyNodeID)])
	r := m.SeriesReader("n1")
	names, err := r.MetricNames(context.Background())
	require.NoError(t, err)
	assert.NotEmpty(t, names)
}
