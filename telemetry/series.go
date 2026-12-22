package telemetry

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// The metrics component (docs/2026-11-10-design-telemetry-read.md §3): a series for
// any stored metric by its name (the ids facets.go names, and the meter's
// arbor.meter.<counter>), over a window and a step, filtered by equality on
// any subset of its dimensions (its series' attribute keys: node.id,
// bundle.app, model.provider, ...), each step aggregated as the metric's
// kind says. One interface, a memory implementation (this node's
// MetricStore) and the fleet's (telemetry/fleet, every node's samples in
// the ephemeral store). The nodes page's process series is its first
// consumer.

// The aggregations, by kind: a counter's increase over a step (sum) or
// its rate per second; a gauge's last value in the step or the mean of its
// samples; a histogram's quantile over the step's observations, from its
// buckets. The first of each kind is its default.
const (
	AggRate = "rate"
	AggSum  = "sum"
	AggLast = "last"
	AggMean = "mean"
	AggP50  = "p50"
	AggP95  = "p95"
	AggP99  = "p99"
)

// Aggregations are the aggregations a kind admits, its default first (a
// fresh slice on every call).
func Aggregations(kind MetricKind) []string {
	switch kind {
	case KindCounter:
		return []string{AggRate, AggSum}
	case KindGauge:
		return []string{AggLast, AggMean}
	case KindHistogram:
		return []string{AggP95, AggP50, AggP99}
	}
	return nil
}

// MaxSeriesPoints bounds a series' points (window / step).
const MaxSeriesPoints = 1440

// SeriesQuery selects one metric's series: Window back from Until, in
// steps of Step, the series whose attributes equal every entry of Dims
// (a key must be one of the metric's dimensions), aggregated by Agg (""
// the kind's default).
type SeriesQuery struct {
	Name   string
	Window time.Duration
	Step   time.Duration
	Until  time.Time
	Dims   map[string]string
	Agg    string
}

// SeriesPoint is one step: its end, in Unix seconds, and its value.
type SeriesPoint [2]float64

// SeriesLine is one series (one attribute set) of a metric with its
// points, oldest first; a step with nothing to read (no sample in it, no
// baseline for a counter, no observation for a histogram) has no point.
type SeriesLine struct {
	Dimensions map[string]string `json:"dimensions"`
	Points     []SeriesPoint     `json:"points"`
}

// SeriesResult is GET /v1/admin/metrics/series's body.
type SeriesResult struct {
	AsOf        time.Time         `json:"as_of"`
	Name        string            `json:"name"`
	Kind        string            `json:"kind"`
	Unit        string            `json:"unit"`
	Agg         string            `json:"agg"`
	StepSeconds int64             `json:"step_seconds"`
	Dimensions  map[string]string `json:"dimensions"`
	Series      []SeriesLine      `json:"series"`
}

// MetricInfo is one stored metric: its name, kind, unit and dimensions
// (the attribute keys its series carry, sorted).
type MetricInfo struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Unit       string   `json:"unit"`
	Dimensions []string `json:"dimensions"`
}

// The component's refusals: the edge's not_found.metric and req.invalid.
var (
	ErrUnknownMetric    = errors.New("no metric by that name is stored")
	ErrUnknownDimension = errors.New("not a dimension of the metric")
	ErrSeriesQuery      = errors.New("not a series this component reads")
)

// SeriesReader is the metrics component. Every implementation meets the
// contract suite (telemetry/telemetrytest.RunSeries):
//
//   - MetricNames lists every metric the store holds a series of, with its
//     kind, unit and dimensions, node.id among them;
//   - MetricSeries reads one by name as SeriesQuery says, a step's value
//     read from the samples in (end-step, end], ends aligned to the step;
//     an unknown name is ErrUnknownMetric, a filter on a key the metric
//     does not carry ErrUnknownDimension, an aggregation its kind does not
//     admit, a step or window out of range ErrSeriesQuery;
//   - a store that is down fails both reads; one call failing fails that
//     call alone.
type SeriesReader interface {
	MetricNames(ctx context.Context) ([]MetricInfo, error)
	MetricSeries(ctx context.Context, q SeriesQuery) (SeriesResult, error)
}

// SeriesWriter is the component's write side: a snapshot of cumulative
// values at a sample (each series' newest point is its value at at).
type SeriesWriter interface {
	RecordSeries(ctx context.Context, at time.Time, latest []MetricSeries) error
}

// NamesOf lists the metrics series are of, each with its kind and unit
// (the first series' of that name) and the union of their attribute keys.
func NamesOf(series []MetricSeries) []MetricInfo {
	by := map[string]*MetricInfo{}
	dims := map[string]map[string]bool{}
	for _, s := range series {
		info := by[s.Name]
		if info == nil {
			info = &MetricInfo{Name: s.Name, Kind: string(s.Kind), Unit: s.Unit}
			by[s.Name] = info
			dims[s.Name] = map[string]bool{}
		}
		for k := range s.Attributes {
			dims[s.Name][k] = true
		}
	}
	out := make([]MetricInfo, 0, len(by))
	for name, info := range by {
		info.Dimensions = make([]string, 0, len(dims[name]))
		for k := range dims[name] {
			info.Dimensions = append(info.Dimensions, k)
		}
		sort.Strings(info.Dimensions)
		out = append(out, *info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// SeriesSince is how far back a reader must hand ReadSeries points from
// for q: the window, and a step before it (a counter's baseline).
func SeriesSince(q SeriesQuery) time.Time { return q.Until.Add(-q.Window - q.Step) }

// ReadSeries answers q from series, the named metric's series with their
// points from SeriesSince(q) (and the one before), each Fresh when its
// first point is its origin; known lists every stored metric (the name
// and dimension checks). What every SeriesReader shares.
func ReadSeries(series []MetricSeries, known []MetricInfo, q SeriesQuery) (SeriesResult, error) {
	var info *MetricInfo
	for i := range known {
		if known[i].Name == q.Name {
			info = &known[i]
		}
	}
	if info == nil {
		return SeriesResult{}, fmt.Errorf("%w: %s", ErrUnknownMetric, q.Name)
	}
	for k := range q.Dims {
		if !contains(info.Dimensions, k) {
			return SeriesResult{}, fmt.Errorf("%w: %s (of %s: %v)", ErrUnknownDimension, k, q.Name, info.Dimensions)
		}
	}
	aggs := Aggregations(MetricKind(info.Kind))
	agg := q.Agg
	if agg == "" && len(aggs) > 0 {
		agg = aggs[0]
	}
	if !contains(aggs, agg) {
		return SeriesResult{}, fmt.Errorf("%w: a %s aggregates by %v, not %q", ErrSeriesQuery, info.Kind, aggs, q.Agg)
	}
	switch {
	case q.Step < time.Second || q.Window <= 0:
		return SeriesResult{}, fmt.Errorf("%w: the step is a second at least and the window positive", ErrSeriesQuery)
	case q.Step > q.Window:
		return SeriesResult{}, fmt.Errorf("%w: the step is longer than the window", ErrSeriesQuery)
	case int64(q.Window/q.Step) > MaxSeriesPoints:
		return SeriesResult{}, fmt.Errorf("%w: %d steps at most (window/step)", ErrSeriesQuery, MaxSeriesPoints)
	}
	dims := map[string]string{}
	for k, v := range q.Dims {
		dims[k] = v
	}
	out := SeriesResult{AsOf: q.Until, Name: info.Name, Kind: info.Kind, Unit: info.Unit, Agg: agg, StepSeconds: int64(q.Step / time.Second),
		Dimensions: dims, Series: []SeriesLine{}}
	last := q.Until.Truncate(q.Step)
	if last.Before(q.Until) {
		last = last.Add(q.Step)
	}
	n := int((q.Window + q.Step - 1) / q.Step)
	sorted := append([]MetricSeries(nil), series...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return seriesKey(sorted[i].Name, sorted[i].Attributes) < seriesKey(sorted[j].Name, sorted[j].Attributes)
	})
	for _, s := range sorted {
		if s.Name != q.Name || !matchesDims(s.Attributes, q.Dims) {
			continue
		}
		line := SeriesLine{Dimensions: s.Attributes, Points: []SeriesPoint{}}
		for i := n - 1; i >= 0; i-- {
			end := last.Add(-time.Duration(i) * q.Step)
			if v, ok := stepValue(s, end.Add(-q.Step), end, q.Until, agg); ok {
				line.Points = append(line.Points, SeriesPoint{float64(end.Unix()), v})
			}
		}
		if len(line.Points) > 0 {
			out.Series = append(out.Series, line)
		}
	}
	return out, nil
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func matchesDims(attrs, dims map[string]string) bool {
	for k, v := range dims {
		if attrs[k] != v {
			return false
		}
	}
	return true
}

// stepValue reads series s over (from, to], no sample later than until.
func stepValue(s MetricSeries, from, to, until time.Time, agg string) (float64, bool) {
	var in []MetricPoint
	var base *MetricPoint
	for i := range s.Points {
		p := s.Points[i]
		if p.At.After(until) || p.At.After(to) {
			break
		}
		if p.At.After(from) {
			in = append(in, p)
		} else {
			base = &s.Points[i]
		}
	}
	if len(in) == 0 {
		return 0, false
	}
	cur := in[len(in)-1]
	switch s.Kind {
	case KindGauge:
		if agg == AggMean {
			var sum float64
			for _, p := range in {
				sum += p.Value
			}
			return sum / float64(len(in)), true
		}
		return cur.Value, true
	case KindCounter:
		var b float64
		switch {
		case base != nil:
			b = base.Value
		case s.Fresh:
			b = 0 // no point before: its first observation is its increase
		default:
			return 0, false
		}
		d := cur.Value - b
		if d < 0 {
			d = cur.Value // a reset: the process began again
		}
		if agg == AggRate {
			return d / (to.Sub(from)).Seconds(), true
		}
		return d, true
	case KindHistogram:
		var bb []uint64
		switch {
		case base != nil:
			bb = base.Buckets
		case s.Fresh: // zero before its first observation
		default:
			return 0, false
		}
		delta := make([]float64, len(cur.Buckets))
		var count float64
		for j, c := range cur.Buckets {
			if j < len(bb) && bb[j] <= c {
				c -= bb[j]
			}
			delta[j] = float64(c)
			count += delta[j]
		}
		if count == 0 {
			return 0, false
		}
		ms := MetricSample{Kind: MetricHistogram, Bounds: s.Bounds, Buckets: delta, Value: count}
		switch agg {
		case AggP50:
			return ms.Quantile(0.5), true
		case AggP99:
			return ms.Quantile(0.99), true
		}
		return ms.Quantile(0.95), true
	}
	return 0, false
}

// MemorySeries is the component on one node's MetricStore: its series
// stamped with the node's id where a series names none.
type MemorySeries struct {
	store  *MetricStore
	node   string
	faults storeFaults
}

var (
	_ SeriesReader = (*MemorySeries)(nil)
	_ SeriesWriter = (*MemorySeries)(nil)
)

// NewMemorySeries returns the component over store, for node.
func NewMemorySeries(store *MetricStore, node string) *MemorySeries {
	return &MemorySeries{store: store, node: node}
}

// Down makes every call fail with err until called with nil (the
// contract suite's faults).
func (m *MemorySeries) Down(err error) {
	m.faults.mu.Lock()
	defer m.faults.mu.Unlock()
	m.faults.down = err
}

// FailNext makes the next call fail with err. One shot.
func (m *MemorySeries) FailNext(err error) {
	m.faults.mu.Lock()
	defer m.faults.mu.Unlock()
	m.faults.next = err
}

func (m *MemorySeries) stamp(series []MetricSeries) []MetricSeries {
	for i, s := range series {
		if _, ok := s.Attributes[string(KeyNodeID)]; ok || m.node == "" {
			continue
		}
		attrs := make(map[string]string, len(s.Attributes)+1)
		for k, v := range s.Attributes {
			attrs[k] = v
		}
		attrs[string(KeyNodeID)] = m.node
		series[i].Attributes = attrs
	}
	return series
}

// MetricNames implements SeriesReader.
func (m *MemorySeries) MetricNames(context.Context) ([]MetricInfo, error) {
	if err := m.faults.fault(); err != nil {
		return nil, err
	}
	_, headers := m.store.read("", time.Time{})
	return NamesOf(m.stamp(headers)), nil
}

// MetricSeries implements SeriesReader.
func (m *MemorySeries) MetricSeries(_ context.Context, q SeriesQuery) (SeriesResult, error) {
	if err := m.faults.fault(); err != nil {
		return SeriesResult{}, err
	}
	series, headers := m.store.read(q.Name, SeriesSince(q))
	return ReadSeries(m.stamp(series), NamesOf(m.stamp(headers)), q)
}

// RecordSeries implements SeriesWriter (MetricStore.Put).
func (m *MemorySeries) RecordSeries(_ context.Context, at time.Time, latest []MetricSeries) error {
	if err := m.faults.fault(); err != nil {
		return err
	}
	m.store.Put(at, latest)
	return nil
}

// sampleHooks are what Metrics.Sample calls after it records the store.
type sampleHooks struct {
	mu    sync.Mutex
	hooks []func(ctx context.Context, at time.Time, latest []MetricSeries)
}

// OnSample adds fn, called at the end of every Sample with the in-memory
// store's newest point of every series (MetricStore.Latest): how a node
// shares its samples with the fleet's metrics store. Nothing without the
// in-memory sink.
func (m *Metrics) OnSample(fn func(ctx context.Context, at time.Time, latest []MetricSeries)) {
	if m == nil {
		return
	}
	m.shared.onSample.mu.Lock()
	defer m.shared.onSample.mu.Unlock()
	m.shared.onSample.hooks = append(m.shared.onSample.hooks, fn)
}

func (m *Metrics) sampled(ctx context.Context, at time.Time) {
	s := m.shared
	s.onSample.mu.Lock()
	hooks := append([]func(context.Context, time.Time, []MetricSeries){}, s.onSample.hooks...)
	s.onSample.mu.Unlock()
	if len(hooks) == 0 || s.store == nil {
		return
	}
	latest := s.store.Latest()
	for _, fn := range hooks {
		fn(ctx, at, latest)
	}
}

// SeriesReader is the component over this node's in-memory metric store
// for node; nil without the in-memory sink.
func (m *Metrics) SeriesReader(node string) *MemorySeries {
	if m == nil || m.shared.store == nil {
		return nil
	}
	return NewMemorySeries(m.shared.store, node)
}
