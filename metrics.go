package arbor

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/telemetry"
)

// nodeMetrics is this node's in-memory metric store as the admin views
// read it (usecase.MetricsReader): the telemetry store's windows and
// points in the domain's terms, the window ending at the clock's now.
type nodeMetrics struct {
	m     *telemetry.Metrics
	clock domain.Clock
}

func (n nodeMetrics) Window(_ context.Context, d time.Duration) ([]telemetry.MetricSample, error) {
	return runtime.MetricSamples(n.m.Window(n.clock.Now().Add(-d))), nil
}

func (n nodeMetrics) Series(_ context.Context, name string, since time.Time) ([]telemetry.ViewSeries, error) {
	ss := n.m.Series(name, since)
	out := make([]telemetry.ViewSeries, 0, len(ss))
	for _, s := range ss {
		pts := make([]telemetry.ViewPoint, 0, len(s.Points))
		for _, p := range s.Points {
			pts = append(pts, telemetry.ViewPoint{At: p.At, Value: p.Value})
		}
		out = append(out, telemetry.ViewSeries{Name: s.Name, Kind: string(s.Kind), Attrs: s.Attributes, Points: pts})
	}
	return out, nil
}
