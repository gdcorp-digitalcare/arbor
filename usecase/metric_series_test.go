package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

func seriesFixture(t *testing.T) (usecase.ReadMetricSeries, *memory.Clock) {
	t.Helper()
	t0 := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	m := telemetry.NewMemorySeries(telemetry.NewMetricStore(0, 0), "n1")
	for i, v := range []float64{1, 3, 6} {
		require.NoError(t, m.RecordSeries(context.Background(), t0.Add(time.Duration(i)*time.Minute), []telemetry.MetricSeries{{
			Name: telemetry.MetricRuntimeTurns, Kind: telemetry.KindCounter, Unit: "{turn}", Attributes: map[string]string{"turn.exit": "final"},
			Points: []telemetry.MetricPoint{{Value: v}}}}))
	}
	clock := memory.NewClock(t0.Add(2 * time.Minute))
	return usecase.ReadMetricSeries{Reader: m, Clock: clock}, clock
}

// The read takes its window and step as durations, defaults them (an hour,
// sixty steps), reads as of the clock, and says what it refuses in the
// edge's terms.
func TestReadMetricSeries(t *testing.T) {
	u, clock := seriesFixture(t)
	ctx := context.Background()
	res, err := u.Do(ctx, usecase.MetricSeriesQuery{Name: telemetry.MetricRuntimeTurns, Window: "2m", Step: "1m", Agg: "sum", Dims: map[string]string{"turn.exit": "final"}})
	require.NoError(t, err)
	assert.True(t, clock.Now().Equal(res.AsOf))
	require.Len(t, res.Series, 1)
	assert.Equal(t, []telemetry.SeriesPoint{{float64(clock.Now().Add(-time.Minute).Unix()), 2}, {float64(clock.Now().Unix()), 3}}, res.Series[0].Points)

	res, err = u.Do(ctx, usecase.MetricSeriesQuery{Name: telemetry.MetricRuntimeTurns})
	require.NoError(t, err)
	assert.Equal(t, int64(60), res.StepSeconds, "an hour in sixty steps")

	_, err = u.Do(ctx, usecase.MetricSeriesQuery{Name: "arbor.nope"})
	assert.True(t, domain.HasCode(err, "not_found.metric"), "%v", err)
	_, err = u.Do(ctx, usecase.MetricSeriesQuery{Name: telemetry.MetricRuntimeTurns, Dims: map[string]string{"session.id": "s1"}})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = u.Do(ctx, usecase.MetricSeriesQuery{Name: telemetry.MetricRuntimeTurns, Window: "forever"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = u.Do(ctx, usecase.MetricSeriesQuery{Name: telemetry.MetricRuntimeTurns, Agg: "p95"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = u.Do(ctx, usecase.MetricSeriesQuery{})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a name is required: %v", err)

	_, err = usecase.ReadMetricSeries{Clock: clock}.Do(ctx, usecase.MetricSeriesQuery{Name: telemetry.MetricRuntimeTurns})
	assert.True(t, domain.HasCode(err, "unavailable.metrics"), "%v", err)

	names, err := usecase.ListMetrics{Reader: u.Reader}.Do(ctx)
	require.NoError(t, err)
	assert.Equal(t, []telemetry.MetricInfo{{Name: telemetry.MetricRuntimeTurns, Kind: "counter", Unit: "{turn}", Dimensions: []string{"node.id", "turn.exit"}}}, names)
	names, err = usecase.ListMetrics{}.Do(ctx)
	require.NoError(t, err)
	assert.Equal(t, []telemetry.MetricInfo{}, names, "a node with no component lists none")
}
