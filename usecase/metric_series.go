package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// The metrics component's reads (docs/2026-11-10-design-telemetry-read.md §3): a
// series of any stored metric by name (GET /v1/admin/metrics/series,
// arbor stats series) and the listing of what is stored (GET
// /v1/admin/metrics's names). Operators only (the routes').

// Defaults of a series read: an hour, in sixty steps.
const (
	DefaultSeriesWindow = time.Hour
	DefaultSeriesSteps  = 60
)

// MetricSeriesQuery is a series read as the edge hands it: Window and
// Step are Go durations ("1h", "30s"; empty: the defaults), Dims the
// filter (equality on each key), Agg the aggregation ("" the kind's).
type MetricSeriesQuery struct {
	Name   string
	Window string
	Step   string
	Agg    string
	Dims   map[string]string
}

// ReadMetricSeries reads one metric's series as of the clock's now.
type ReadMetricSeries struct {
	Reader telemetry.SeriesReader // nil: unavailable.metrics
	Clock  domain.Clock
}

// Do runs the read.
func (u ReadMetricSeries) Do(ctx context.Context, q MetricSeriesQuery) (telemetry.SeriesResult, error) {
	if q.Name == "" {
		return telemetry.SeriesResult{}, domain.Invalid("a metric is named", domain.FieldDetail("name", "required", "the metric's name (GET /v1/admin/metrics lists them)"))
	}
	window, step := DefaultSeriesWindow, time.Duration(0)
	if q.Window != "" {
		d, err := time.ParseDuration(q.Window)
		if err != nil || d <= 0 {
			return telemetry.SeriesResult{}, domain.Invalid("window is a duration", domain.FieldDetail("window", "format", q.Window+" (e.g. 15m, 1h, 6h)"))
		}
		window = d
	}
	if q.Step != "" {
		d, err := time.ParseDuration(q.Step)
		if err != nil || d <= 0 {
			return telemetry.SeriesResult{}, domain.Invalid("step is a duration", domain.FieldDetail("step", "format", q.Step+" (e.g. 10s, 1m)"))
		}
		step = d
	} else {
		step = max((window / DefaultSeriesSteps).Truncate(time.Second), time.Second)
	}
	if u.Reader == nil {
		return telemetry.SeriesResult{}, domain.New("unavailable.metrics", "this node reads no metric series")
	}
	res, err := u.Reader.MetricSeries(ctx, telemetry.SeriesQuery{Name: q.Name, Window: window, Step: step, Until: u.Clock.Now(), Dims: q.Dims, Agg: q.Agg})
	switch {
	case errors.Is(err, telemetry.ErrUnknownMetric):
		return telemetry.SeriesResult{}, domain.NotFound("metric", q.Name)
	case errors.Is(err, telemetry.ErrUnknownDimension):
		return telemetry.SeriesResult{}, domain.Invalid("not a dimension of the metric", domain.FieldDetail("dimension", "unknown", err.Error()))
	case errors.Is(err, telemetry.ErrSeriesQuery):
		return telemetry.SeriesResult{}, domain.Invalid("not a series the component reads", domain.FieldDetail("query", "range", err.Error()))
	}
	return res, err
}

// ListMetrics lists the stored metrics with their kind, unit and
// dimensions.
type ListMetrics struct {
	Reader telemetry.SeriesReader // nil: none
}

// Do runs the listing.
func (u ListMetrics) Do(ctx context.Context) ([]telemetry.MetricInfo, error) {
	if u.Reader == nil {
		return []telemetry.MetricInfo{}, nil
	}
	out, err := u.Reader.MetricNames(ctx)
	if out == nil && err == nil {
		out = []telemetry.MetricInfo{}
	}
	return out, err
}
