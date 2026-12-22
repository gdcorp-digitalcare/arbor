package fleet_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/telemetry/fleet"
	"github.com/loaapp/arbor/telemetry/telemetrytest"
)

// The fleet's metrics component on the memory ephemeral store; the same
// suite runs on Redis in the integration build.
func TestSeries_Contract(t *testing.T) {
	telemetrytest.RunSeries(t, func(t *testing.T) telemetrytest.SeriesStore {
		eph := memory.NewEphemeralStore()
		s := fleet.NewSeries(eph, memory.NewClock(telemetrytest.T0()), telemetrytest.SeriesNode)
		return telemetrytest.SeriesStore{Reader: s, Writer: s, Down: eph.Unavailable,
			FailNext: func() { eph.FailNext("HashGetAll", nil) }}
	})
}

func gaugeAt(v float64) []telemetry.MetricSeries {
	return []telemetry.MetricSeries{{Name: telemetry.MetricProcessGoroutines, Kind: telemetry.KindGauge, Unit: "{goroutine}",
		Attributes: map[string]string{}, Points: []telemetry.MetricPoint{{Value: v}}}}
}

// Every node writes its own samples; any node reads every node's, each
// series under its node.id.
func TestSeries_EveryNodesSamplesFromAnyNode(t *testing.T) {
	ctx := context.Background()
	eph := memory.NewEphemeralStore()
	clock := memory.NewClock(telemetrytest.T0())
	a, b := fleet.NewSeries(eph, clock, "node-a"), fleet.NewSeries(eph, clock, "node-b")
	require.NoError(t, a.RecordSeries(ctx, telemetrytest.T0(), gaugeAt(10)))
	require.NoError(t, b.RecordSeries(ctx, telemetrytest.T0(), gaugeAt(20)))
	q := telemetry.SeriesQuery{Name: telemetry.MetricProcessGoroutines, Window: time.Minute, Step: time.Minute, Until: telemetrytest.T0()}
	res, err := a.MetricSeries(ctx, q)
	require.NoError(t, err)
	require.Len(t, res.Series, 2)
	assert.Equal(t, "node-a", res.Series[0].Dimensions["node.id"])
	assert.Equal(t, "node-b", res.Series[1].Dimensions["node.id"])
	q.Dims = map[string]string{"node.id": "node-b"}
	res, err = a.MetricSeries(ctx, q)
	require.NoError(t, err)
	require.Len(t, res.Series, 1)
	assert.Equal(t, 20.0, res.Series[0].Points[0][1])
}

// A node writes at most one sample per resolution (the first in it), and
// keeps a bounded window of them: the retention's cost is
// SeriesRetention/SeriesResolution entries a node.
func TestSeries_OneSampleAResolutionBoundedByTheRetention(t *testing.T) {
	ctx := context.Background()
	eph := memory.NewEphemeralStore()
	clock := memory.NewClock(telemetrytest.T0())
	s := fleet.NewSeries(eph, clock, "n1")
	t0 := telemetrytest.T0()
	require.NoError(t, s.RecordSeries(ctx, t0, gaugeAt(1)))
	require.NoError(t, s.RecordSeries(ctx, t0.Add(10*time.Second), gaugeAt(2)))
	require.NoError(t, s.RecordSeries(ctx, t0.Add(fleet.SeriesResolution), gaugeAt(3)))
	info, err := eph.StreamInfo(ctx, fleet.SeriesKey("n1"), clock.Now())
	require.NoError(t, err)
	assert.Equal(t, 2, info.Length, "the sample ten seconds in coalesced")
	assert.Equal(t, int(fleet.SeriesRetention/fleet.SeriesResolution), fleet.MaxSeriesEntries)
	assert.Equal(t, domain.Key{Session: "fleet", Name: "metrics:n1"}, fleet.SeriesKey("n1"))
	assert.Equal(t, domain.Key{Session: "fleet", Name: "metric-nodes"}, fleet.SeriesNodesKey())

	clock.Advance(fleet.SeriesRetention + time.Minute)
	names, err := s.MetricNames(ctx)
	require.NoError(t, err)
	assert.Empty(t, names, "a node silent past the retention is gone")
}
