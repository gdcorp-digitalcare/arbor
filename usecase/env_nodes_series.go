package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/loaapp/arbor/telemetry"
)

// views/nodes' process series (docs/2026-11-10-design-telemetry-read.md §3): each
// node's process metrics over a fixed window, read from the metrics
// component, the nodes page its first consumer.

// The window and step views/nodes reads each node's process series over.
const (
	NodeSeriesWindow = time.Hour
	NodeSeriesStep   = time.Minute
)

// NodeProcessSeries is a node's process over NodeSeriesWindow, a point a
// NodeSeriesStep ([t, v], t the step's end in Unix seconds; a step with no
// sample has none): its CPU in cores (CPU seconds a second), its resident
// set, peak and heap bytes, its goroutines, and what it keeps on its own
// disk by storage.kind (database, blobs).
type NodeProcessSeries struct {
	WindowSeconds int64                              `json:"window_seconds"`
	StepSeconds   int64                              `json:"step_seconds"`
	CPU           []telemetry.SeriesPoint            `json:"cpu"`
	RSSBytes      []telemetry.SeriesPoint            `json:"rss_bytes"`
	MaxRSSBytes   []telemetry.SeriesPoint            `json:"max_rss_bytes"`
	HeapBytes     []telemetry.SeriesPoint            `json:"heap_bytes"`
	Goroutines    []telemetry.SeriesPoint            `json:"goroutines"`
	StorageBytes  map[string][]telemetry.SeriesPoint `json:"storage_bytes"`
}

// nodeProcessSeries reads every node's process series at now: one read a
// metric for the whole fleet, split by node.id. A metric no node recorded
// (the resident set off Linux) reads as no points.
func nodeProcessSeries(ctx context.Context, r telemetry.SeriesReader, now time.Time, nodes []string) (map[string]*NodeProcessSeries, error) {
	out := make(map[string]*NodeProcessSeries, len(nodes))
	for _, n := range nodes {
		out[n] = &NodeProcessSeries{WindowSeconds: int64(NodeSeriesWindow / time.Second), StepSeconds: int64(NodeSeriesStep / time.Second),
			CPU: []telemetry.SeriesPoint{}, RSSBytes: []telemetry.SeriesPoint{}, MaxRSSBytes: []telemetry.SeriesPoint{}, HeapBytes: []telemetry.SeriesPoint{},
			Goroutines: []telemetry.SeriesPoint{}, StorageBytes: map[string][]telemetry.SeriesPoint{}}
	}
	reads := []struct {
		metric string
		agg    string
		into   func(s *NodeProcessSeries, line telemetry.SeriesLine)
	}{
		{telemetry.MetricProcessCPU, telemetry.AggRate, func(s *NodeProcessSeries, l telemetry.SeriesLine) { s.CPU = l.Points }},
		{telemetry.MetricProcessRSS, telemetry.AggLast, func(s *NodeProcessSeries, l telemetry.SeriesLine) { s.RSSBytes = l.Points }},
		{telemetry.MetricProcessMaxRSS, telemetry.AggLast, func(s *NodeProcessSeries, l telemetry.SeriesLine) { s.MaxRSSBytes = l.Points }},
		{telemetry.MetricProcessHeap, telemetry.AggLast, func(s *NodeProcessSeries, l telemetry.SeriesLine) { s.HeapBytes = l.Points }},
		{telemetry.MetricProcessGoroutines, telemetry.AggLast, func(s *NodeProcessSeries, l telemetry.SeriesLine) { s.Goroutines = l.Points }},
		{telemetry.MetricNodeStorage, telemetry.AggLast, func(s *NodeProcessSeries, l telemetry.SeriesLine) {
			s.StorageBytes[l.Dimensions[string(telemetry.KeyStorageKind)]] = l.Points
		}},
	}
	for _, rd := range reads {
		res, err := r.MetricSeries(ctx, telemetry.SeriesQuery{Name: rd.metric, Window: NodeSeriesWindow, Step: NodeSeriesStep, Until: now, Agg: rd.agg})
		if errors.Is(err, telemetry.ErrUnknownMetric) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, line := range res.Series {
			if s := out[line.Dimensions[string(telemetry.KeyNodeID)]]; s != nil {
				rd.into(s, line)
			}
		}
	}
	return out, nil
}

// SeriesReader is the metrics component as the views read it.
type SeriesReader = telemetry.SeriesReader
