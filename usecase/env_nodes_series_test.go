package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// views/nodes' process.series: each node's resident set, peak, heap,
// goroutines, CPU (cores) and storage (by kind) over the view's fixed
// window and step, from the metrics component, each node's own.
func TestEnvNodes_TheProcessSeries(t *testing.T) {
	t0 := time.Date(2026, 11, 9, 3, 0, 0, 0, time.UTC)
	m := telemetry.NewMemorySeries(telemetry.NewMetricStore(0, 0), "")
	gauge := func(name, node string, v float64, kv ...string) telemetry.MetricSeries {
		attrs := map[string]string{"node.id": node}
		for i := 0; i+1 < len(kv); i += 2 {
			attrs[kv[i]] = kv[i+1]
		}
		return telemetry.MetricSeries{Name: name, Kind: telemetry.KindGauge, Unit: "By", Attributes: attrs, Points: []telemetry.MetricPoint{{Value: v}}}
	}
	cpu := func(node string, v float64) telemetry.MetricSeries {
		return telemetry.MetricSeries{Name: telemetry.MetricProcessCPU, Kind: telemetry.KindCounter, Unit: "s", Attributes: map[string]string{"node.id": node},
			Points: []telemetry.MetricPoint{{Value: v}}}
	}
	for i := 0; i < 3; i++ {
		v := float64(i)
		require.NoError(t, m.RecordSeries(context.Background(), t0.Add(time.Duration(i)*time.Minute), []telemetry.MetricSeries{
			gauge(telemetry.MetricProcessRSS, "n1", 100+v), gauge(telemetry.MetricProcessMaxRSS, "n1", 200), gauge(telemetry.MetricProcessHeap, "n1", 50),
			gauge(telemetry.MetricProcessGoroutines, "n1", 10+v), cpu("n1", 30*v),
			gauge(telemetry.MetricNodeStorage, "n1", 4096, "storage.kind", "database", "storage.backend", "sqlite"),
			gauge(telemetry.MetricProcessGoroutines, "n2", 99),
		}))
	}
	now := t0.Add(2 * time.Minute)
	views := usecase.EnvViews{
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) {
			return []usecase.NodeStatus{{NodeReflection: domain.NodeReflection{ID: "n1", Seen: now}}, {NodeReflection: domain.NodeReflection{ID: "n3", Seen: now}}}, nil
		},
		Series: m, Clock: fixedClock{now},
	}
	v, err := views.NodesList(context.Background(), usecase.EnvNodesQuery{})
	require.NoError(t, err)
	require.Len(t, v.Nodes, 2)
	s := v.Nodes[0].Process.Series
	require.NotNil(t, s)
	assert.Equal(t, int64(usecase.NodeSeriesWindow/time.Second), s.WindowSeconds)
	assert.Equal(t, int64(usecase.NodeSeriesStep/time.Second), s.StepSeconds)
	at := func(i int) float64 { return float64(t0.Add(time.Duration(i) * time.Minute).Unix()) }
	assert.Equal(t, []telemetry.SeriesPoint{{at(0), 100}, {at(1), 101}, {at(2), 102}}, s.RSSBytes)
	assert.Equal(t, []telemetry.SeriesPoint{{at(0), 10}, {at(1), 11}, {at(2), 12}}, s.Goroutines, "n1's own, not n2's")
	assert.Equal(t, []telemetry.SeriesPoint{{at(0), 200}, {at(1), 200}, {at(2), 200}}, s.MaxRSSBytes)
	assert.Equal(t, []telemetry.SeriesPoint{{at(0), 50}, {at(1), 50}, {at(2), 50}}, s.HeapBytes)
	assert.Equal(t, []telemetry.SeriesPoint{{at(0), 0}, {at(1), 0.5}, {at(2), 0.5}}, s.CPU, "CPU seconds a second: cores")
	assert.Equal(t, map[string][]telemetry.SeriesPoint{"database": {{at(0), 4096}, {at(1), 4096}, {at(2), 4096}}}, s.StorageBytes)

	none := v.Nodes[1].Process.Series
	require.NotNil(t, none, "a node with no samples has empty series")
	assert.Empty(t, none.RSSBytes)
	assert.NotNil(t, none.RSSBytes)
	assert.Equal(t, map[string][]telemetry.SeriesPoint{}, none.StorageBytes)

	views.Series = nil
	v, err = views.NodesList(context.Background(), usecase.EnvNodesQuery{})
	require.NoError(t, err)
	assert.Nil(t, v.Nodes[0].Process.Series, "no component, no series")

	failing := telemetry.NewMemorySeries(telemetry.NewMetricStore(0, 0), "")
	failing.Down(errors.New("down"))
	views.Series = failing
	_, err = views.NodesList(context.Background(), usecase.EnvNodesQuery{})
	assert.Error(t, err, "a component that fails fails the view")
}
