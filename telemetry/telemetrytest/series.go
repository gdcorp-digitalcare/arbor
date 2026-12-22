package telemetrytest

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

// SeriesNode is the node a SeriesStore records for: a series that names
// no node.id reads as this node's.
const SeriesNode = "n1"

// SeriesStore is one fresh, empty metrics component for a test, recording
// for SeriesNode: its read and write sides, a switch that takes it down
// (true) and back (false), and one that fails its next read.
type SeriesStore struct {
	Reader   telemetry.SeriesReader
	Writer   telemetry.SeriesWriter
	Down     func(down bool)
	FailNext func()
}

// SeriesFactory builds a SeriesStore.
type SeriesFactory func(t *testing.T) SeriesStore

// RunSeries runs the metrics component's contract
// (telemetry.SeriesReader's comment) against stores built by f. It
// samples a minute apart, the coarsest resolution a store may keep.
func RunSeries(t *testing.T, f SeriesFactory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, SeriesStore){
		"NamesWithKindUnitAndDimensions":    seriesNames,
		"ACountersSumAndRatePerStep":        counterSteps,
		"ACounterWithoutBaselineHasNoPoint": counterNoBaseline,
		"DimensionsFilterByEquality":        seriesDims,
		"AGaugesLastAndMean":                gaugeSteps,
		"AHistogramsQuantilesFromBuckets":   histogramSteps,
		"RefusesWhatItCannotRead":           seriesRefusals,
		"DownFailsEveryRead":                seriesDown,
		"OneReadFails":                      seriesOneReadFails,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

func point(v float64) []telemetry.MetricPoint { return []telemetry.MetricPoint{{Value: v}} }

func counter(name, tool string, v float64) telemetry.MetricSeries {
	return telemetry.MetricSeries{Name: name, Unit: "{call}", Kind: telemetry.KindCounter, Attributes: map[string]string{"gen_ai.tool.name": tool}, Points: point(v)}
}

func gauge(name string, v float64) telemetry.MetricSeries {
	return telemetry.MetricSeries{Name: name, Unit: "By", Kind: telemetry.KindGauge, Attributes: map[string]string{}, Points: point(v)}
}

func hist(name string, buckets ...uint64) telemetry.MetricSeries {
	var count uint64
	for _, b := range buckets {
		count += b
	}
	return telemetry.MetricSeries{Name: name, Unit: "s", Kind: telemetry.KindHistogram, Attributes: map[string]string{}, Bounds: []float64{1, 2, 5},
		Points: []telemetry.MetricPoint{{Value: float64(count), Buckets: buckets}}}
}

func minute(i int) time.Time { return T0().Add(time.Duration(i) * time.Minute) }

// record writes samples: samples[i] at minute(i).
func record(t *testing.T, s SeriesStore, samples ...[]telemetry.MetricSeries) {
	t.Helper()
	for i, ss := range samples {
		require.NoError(t, s.Writer.RecordSeries(ctx, minute(i), ss))
	}
}

func read(t *testing.T, s SeriesStore, q telemetry.SeriesQuery) telemetry.SeriesResult {
	t.Helper()
	res, err := s.Reader.MetricSeries(ctx, q)
	require.NoError(t, err)
	return res
}

func pts(vs ...float64) []telemetry.SeriesPoint {
	out := []telemetry.SeriesPoint{}
	for i := 0; i+1 < len(vs); i += 2 {
		out = append(out, telemetry.SeriesPoint{vs[i], vs[i+1]})
	}
	return out
}

func at(i int) float64 { return float64(minute(i).Unix()) }

func seriesNames(t *testing.T, s SeriesStore) {
	record(t, s, []telemetry.MetricSeries{counter("arbor.tool.calls", "a", 1), gauge("arbor.process.memory.rss_bytes", 100), hist("arbor.tool.latency_seconds", 1, 0, 0, 0)})
	names, err := s.Reader.MetricNames(ctx)
	require.NoError(t, err)
	assert.Equal(t, []telemetry.MetricInfo{
		{Name: "arbor.process.memory.rss_bytes", Kind: "gauge", Unit: "By", Dimensions: []string{"node.id"}},
		{Name: "arbor.tool.calls", Kind: "counter", Unit: "{call}", Dimensions: []string{"gen_ai.tool.name", "node.id"}},
		{Name: "arbor.tool.latency_seconds", Kind: "histogram", Unit: "s", Dimensions: []string{"node.id"}},
	}, names)
}

func counterSteps(t *testing.T, s SeriesStore) {
	// the counter's series begins at minute 1 (its first call), a sample
	// of the node before it
	record(t, s,
		[]telemetry.MetricSeries{gauge("g", 1)},
		[]telemetry.MetricSeries{gauge("g", 1), counter("c", "a", 5)},
		[]telemetry.MetricSeries{gauge("g", 1), counter("c", "a", 8)},
		[]telemetry.MetricSeries{gauge("g", 1), counter("c", "a", 8)},
		[]telemetry.MetricSeries{gauge("g", 1), counter("c", "a", 20)},
	)
	q := telemetry.SeriesQuery{Name: "c", Window: 5 * time.Minute, Step: time.Minute, Until: minute(4), Agg: telemetry.AggSum}
	res := read(t, s, q)
	assert.Equal(t, "counter", res.Kind)
	assert.Equal(t, "{call}", res.Unit)
	assert.Equal(t, telemetry.AggSum, res.Agg)
	assert.Equal(t, int64(60), res.StepSeconds)
	assert.True(t, minute(4).Equal(res.AsOf))
	assert.Equal(t, map[string]string{}, res.Dimensions)
	require.Len(t, res.Series, 1)
	assert.Equal(t, map[string]string{"gen_ai.tool.name": "a", "node.id": SeriesNode}, res.Series[0].Dimensions)
	assert.Equal(t, pts(at(1), 5, at(2), 3, at(3), 0, at(4), 12), res.Series[0].Points, "each step's increase; the first observation is its own")

	q.Agg = ""
	res = read(t, s, q)
	assert.Equal(t, telemetry.AggRate, res.Agg, "a counter's default")
	assert.Equal(t, pts(at(1), 5.0/60, at(2), 3.0/60, at(3), 0, at(4), 12.0/60), res.Series[0].Points)

	q.Until = minute(4).Add(30 * time.Second)
	res = read(t, s, q)
	assert.Equal(t, pts(at(1), 5.0/60, at(2), 3.0/60, at(3), 0, at(4), 12.0/60), res.Series[0].Points,
		"ends aligned to the step, not to now: the step now falls in has no sample yet")
}

func counterNoBaseline(t *testing.T, s SeriesStore) {
	record(t, s,
		[]telemetry.MetricSeries{counter("c", "a", 5)},
		[]telemetry.MetricSeries{counter("c", "a", 8)},
		[]telemetry.MetricSeries{counter("c", "a", 9)},
	)
	res := read(t, s, telemetry.SeriesQuery{Name: "c", Window: time.Minute, Step: time.Minute, Until: minute(2), Agg: telemetry.AggSum})
	assert.Equal(t, pts(at(2), 1), res.Series[0].Points, "a window after the start reads against the sample before it")
}

func seriesDims(t *testing.T, s SeriesStore) {
	record(t, s,
		[]telemetry.MetricSeries{counter("c", "a", 1), counter("c", "b", 1)},
		[]telemetry.MetricSeries{counter("c", "a", 2), counter("c", "b", 4)},
	)
	q := telemetry.SeriesQuery{Name: "c", Window: time.Minute, Step: time.Minute, Until: minute(1), Agg: telemetry.AggSum}
	res := read(t, s, q)
	require.Len(t, res.Series, 2, "a series per attribute set, sorted")
	assert.Equal(t, "a", res.Series[0].Dimensions["gen_ai.tool.name"])
	assert.Equal(t, "b", res.Series[1].Dimensions["gen_ai.tool.name"])

	q.Dims = map[string]string{"gen_ai.tool.name": "b", "node.id": SeriesNode}
	res = read(t, s, q)
	require.Len(t, res.Series, 1)
	assert.Equal(t, pts(at(1), 3), res.Series[0].Points)
	assert.Equal(t, q.Dims, res.Dimensions)

	q.Dims = map[string]string{"node.id": "elsewhere"}
	assert.Empty(t, read(t, s, q).Series, "a filter nothing matches reads no series")
}

func gaugeSteps(t *testing.T, s SeriesStore) {
	record(t, s,
		[]telemetry.MetricSeries{gauge("g", 10)},
		[]telemetry.MetricSeries{gauge("g", 20)},
		[]telemetry.MetricSeries{gauge("g", 40)},
		nil,
		[]telemetry.MetricSeries{gauge("g", 30)},
	)
	q := telemetry.SeriesQuery{Name: "g", Window: 4 * time.Minute, Step: 2 * time.Minute, Until: minute(4)}
	res := read(t, s, q)
	assert.Equal(t, telemetry.AggLast, res.Agg, "a gauge's default")
	require.Len(t, res.Series, 1)
	assert.Equal(t, pts(at(2), 40, at(4), 30), res.Series[0].Points, "the last sample in each step")
	q.Agg = telemetry.AggMean
	assert.Equal(t, pts(at(2), 30, at(4), 30), read(t, s, q).Series[0].Points, "the mean of a step's samples")
}

func histogramSteps(t *testing.T, s SeriesStore) {
	record(t, s,
		[]telemetry.MetricSeries{hist("h", 1, 0, 0, 0)},
		[]telemetry.MetricSeries{hist("h", 1, 10, 0, 0)},
		[]telemetry.MetricSeries{hist("h", 1, 10, 0, 0)},
		[]telemetry.MetricSeries{hist("h", 1, 10, 0, 4)},
	)
	q := telemetry.SeriesQuery{Name: "h", Window: 3 * time.Minute, Step: time.Minute, Until: minute(3)}
	res := read(t, s, q)
	assert.Equal(t, telemetry.AggP95, res.Agg, "a histogram's default")
	require.Len(t, res.Series, 1)
	assert.Equal(t, pts(at(1), 1.95, at(3), 5), res.Series[0].Points, "the step's observations' quantile; a step with none has no point")
	q.Agg = telemetry.AggP50
	assert.Equal(t, pts(at(1), 1.5, at(3), 5), read(t, s, q).Series[0].Points)
}

func seriesRefusals(t *testing.T, s SeriesStore) {
	record(t, s, []telemetry.MetricSeries{counter("c", "a", 1)})
	ok := telemetry.SeriesQuery{Name: "c", Window: time.Hour, Step: time.Minute, Until: minute(0)}
	refuse := func(want error, mutate func(*telemetry.SeriesQuery)) {
		t.Helper()
		q := ok
		mutate(&q)
		_, err := s.Reader.MetricSeries(ctx, q)
		assert.True(t, errors.Is(err, want), "want %v, got %v", want, err)
	}
	refuse(telemetry.ErrUnknownMetric, func(q *telemetry.SeriesQuery) { q.Name = "arbor.nope" })
	refuse(telemetry.ErrUnknownDimension, func(q *telemetry.SeriesQuery) { q.Dims = map[string]string{"session.id": "s1"} })
	refuse(telemetry.ErrSeriesQuery, func(q *telemetry.SeriesQuery) { q.Agg = telemetry.AggLast })
	refuse(telemetry.ErrSeriesQuery, func(q *telemetry.SeriesQuery) { q.Step = 0 })
	refuse(telemetry.ErrSeriesQuery, func(q *telemetry.SeriesQuery) { q.Step = 2 * time.Hour })
	refuse(telemetry.ErrSeriesQuery, func(q *telemetry.SeriesQuery) { q.Window, q.Step = 48*time.Hour, time.Second })
	_, err := s.Reader.MetricSeries(ctx, ok)
	assert.NoError(t, err)
}

func seriesDown(t *testing.T, s SeriesStore) {
	record(t, s, []telemetry.MetricSeries{counter("c", "a", 1)})
	s.Down(true)
	_, err := s.Reader.MetricNames(ctx)
	assert.Error(t, err, "MetricNames")
	_, err = s.Reader.MetricSeries(ctx, telemetry.SeriesQuery{Name: "c", Window: time.Minute, Step: time.Minute, Until: minute(0)})
	assert.Error(t, err, "MetricSeries")
	s.Down(false)
	names, err := s.Reader.MetricNames(ctx)
	require.NoError(t, err)
	assert.Len(t, names, 1, "what was there is there")
}

func seriesOneReadFails(t *testing.T, s SeriesStore) {
	record(t, s, []telemetry.MetricSeries{counter("c", "a", 1)})
	s.FailNext()
	_, err := s.Reader.MetricNames(ctx)
	assert.Error(t, err)
	_, err = s.Reader.MetricNames(ctx)
	assert.NoError(t, err, "one shot")
}
