package telemetry

import (
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// MetricKind is how a window reads a series.
type MetricKind string

const (
	KindCounter   MetricKind = "counter"   // cumulative and monotonic: a window reads its increase
	KindGauge     MetricKind = "gauge"     // a level: a window reads the last value
	KindHistogram MetricKind = "histogram" // cumulative buckets: a window reads their increase
)

// Defaults for the in-memory metric store (Config.MetricsRetention,
// Config.MetricsMaxPoints): a day at ten-second resolution.
const (
	DefaultMetricsRetention = 24 * time.Hour
	DefaultMetricsMaxPoints = 8640
)

// MetricPoint is one sample of a series: a counter's cumulative value, a
// gauge's level, a histogram's cumulative count, sum and buckets.
type MetricPoint struct {
	At      time.Time
	Value   float64
	Sum     float64
	Buckets []uint64
}

// MetricSeries is one instrument's series (its name and attribute set)
// with its retained points, oldest first.
type MetricSeries struct {
	Name       string
	Unit       string
	Kind       MetricKind
	Attributes map[string]string
	Bounds     []float64 // histograms
	Points     []MetricPoint
	// Fresh says the first point is the series' first observation: before
	// it a counter or a histogram read zero (OpenTelemetry makes a series
	// at its first measurement), so the first point's value is its
	// increase. A series whose older points were dropped is not fresh.
	Fresh bool `json:"-"`
}

// WindowStat is a series' account of a window: a counter's increase over
// it, a gauge's last value in it, a histogram's observations in it (Value
// their count, Sum their total, Buckets the per-bucket increase).
type WindowStat struct {
	Name       string
	Unit       string
	Kind       MetricKind
	Attributes map[string]string
	Value      float64
	Sum        float64
	Bounds     []float64
	Buckets    []uint64
}

// MetricStore keeps a bounded ring of timestamped points per series, fed
// by sampling the meter provider's in-memory reader (Metrics.Sample). The
// timestamps are the sampler's (the injected clock), not the SDK's. Points
// closer together than retention/maxPoints coalesce into the latest, so a
// series never holds more than maxPoints and nothing older than retention.
type MetricStore struct {
	mu        sync.RWMutex
	series    map[string]*ring
	retention time.Duration
	maxPoints int
	step      time.Duration
}

type ring struct {
	MetricSeries
	trimmed bool // older points were dropped: the first point is not the series' origin
}

// NewMetricStore returns a store retaining retention of points, at most
// maxPoints per series (zero values take the defaults).
func NewMetricStore(retention time.Duration, maxPoints int) *MetricStore {
	if retention <= 0 {
		retention = DefaultMetricsRetention
	}
	if maxPoints <= 0 {
		maxPoints = DefaultMetricsMaxPoints
	}
	return &MetricStore{series: map[string]*ring{}, retention: retention, maxPoints: maxPoints, step: retention / time.Duration(maxPoints)}
}

// Record appends every data point of rm at the time at.
func (s *MetricStore) Record(at time.Time, rm *metricdata.ResourceMetrics) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch d := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, p := range d.DataPoints {
					s.add(at, m, sumKind(d.IsMonotonic), p.Attributes, nil, MetricPoint{Value: float64(p.Value)})
				}
			case metricdata.Sum[float64]:
				for _, p := range d.DataPoints {
					s.add(at, m, sumKind(d.IsMonotonic), p.Attributes, nil, MetricPoint{Value: p.Value})
				}
			case metricdata.Gauge[int64]:
				for _, p := range d.DataPoints {
					s.add(at, m, KindGauge, p.Attributes, nil, MetricPoint{Value: float64(p.Value)})
				}
			case metricdata.Gauge[float64]:
				for _, p := range d.DataPoints {
					s.add(at, m, KindGauge, p.Attributes, nil, MetricPoint{Value: p.Value})
				}
			case metricdata.Histogram[int64]:
				for _, p := range d.DataPoints {
					s.add(at, m, KindHistogram, p.Attributes, p.Bounds, MetricPoint{Value: float64(p.Count), Sum: float64(p.Sum), Buckets: append([]uint64(nil), p.BucketCounts...)})
				}
			case metricdata.Histogram[float64]:
				for _, p := range d.DataPoints {
					s.add(at, m, KindHistogram, p.Attributes, p.Bounds, MetricPoint{Value: float64(p.Count), Sum: p.Sum, Buckets: append([]uint64(nil), p.BucketCounts...)})
				}
			}
		}
	}
}

func sumKind(monotonic bool) MetricKind {
	if monotonic {
		return KindCounter
	}
	return KindGauge
}

func (s *MetricStore) add(at time.Time, m metricdata.Metrics, kind MetricKind, set attribute.Set, bounds []float64, p MetricPoint) {
	attrs := make(map[string]string, set.Len())
	for _, kv := range set.ToSlice() {
		attrs[string(kv.Key)] = kv.Value.Emit()
	}
	s.addPoint(at, m.Name, m.Unit, kind, attrs, bounds, p)
}

// Put records each series' newest point at at: a snapshot of cumulative
// values (what the fleet's writer and the contract suite hand a store).
func (s *MetricStore) Put(at time.Time, series []MetricSeries) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ms := range series {
		if len(ms.Points) == 0 {
			continue
		}
		attrs := make(map[string]string, len(ms.Attributes))
		for k, v := range ms.Attributes {
			attrs[k] = v
		}
		p := ms.Points[len(ms.Points)-1]
		p.Buckets = append([]uint64(nil), p.Buckets...)
		s.addPoint(at, ms.Name, ms.Unit, ms.Kind, attrs, ms.Bounds, p)
	}
}

// Latest is every series with its newest point alone, sorted by name then
// attributes: the snapshot the fleet's writer shares each sample.
func (s *MetricStore) Latest() []MetricSeries {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []MetricSeries
	for _, k := range s.keys("") {
		r := s.series[k]
		if len(r.Points) == 0 {
			continue
		}
		ms := r.MetricSeries
		ms.Points = []MetricPoint{r.Points[len(r.Points)-1]}
		out = append(out, ms)
	}
	return out
}

// read is the series named name over (since, ∞) with the point before since
// (a counter's baseline), each marked Fresh when its first point is its
// origin; and the headers (no points) of every series, for the names.
func (s *MetricStore) read(name string, since time.Time) (series, headers []MetricSeries) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, k := range s.keys("") {
		r := s.series[k]
		h := r.MetricSeries
		h.Points = nil
		headers = append(headers, h)
		if r.Name != name {
			continue
		}
		i := sort.Search(len(r.Points), func(i int) bool { return !r.Points[i].At.Before(since) })
		if i > 0 {
			i--
		}
		ms := r.MetricSeries
		ms.Points = append([]MetricPoint(nil), r.Points[i:]...)
		ms.Fresh = i == 0 && !r.trimmed
		series = append(series, ms)
	}
	return series, headers
}

func (s *MetricStore) addPoint(at time.Time, name, unit string, kind MetricKind, attrs map[string]string, bounds []float64, p MetricPoint) {
	key := seriesKey(name, attrs)
	r := s.series[key]
	if r == nil {
		r = &ring{MetricSeries: MetricSeries{Name: name, Unit: unit, Kind: kind, Attributes: attrs, Bounds: append([]float64(nil), bounds...)}}
		s.series[key] = r
	}
	p.At = at
	if n := len(r.Points); n > 0 && at.Sub(r.Points[n-1].At) >= 0 && at.Truncate(s.step).Equal(r.Points[n-1].At.Truncate(s.step)) {
		r.Points[n-1] = p // same resolution step as the newest point: it becomes this one
	} else {
		r.Points = append(r.Points, p)
	}
	cut := 0
	for cut < len(r.Points) && at.Sub(r.Points[cut].At) > s.retention {
		cut++
	}
	if over := len(r.Points) - cut - s.maxPoints; over > 0 {
		cut += over
	}
	if cut > 0 {
		r.Points = append([]MetricPoint(nil), r.Points[cut:]...)
		r.trimmed = true
	}
}

func seriesKey(name string, attrs map[string]string) string {
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(name)
	for _, k := range keys {
		b.WriteByte('\x00')
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(attrs[k])
	}
	return b.String()
}

// Series returns the series named name (every series when name is ""),
// each with its points since since and the one before it (the baseline a
// counter's first increase is read against), sorted by name then
// attributes.
func (s *MetricStore) Series(name string, since time.Time) []MetricSeries {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []MetricSeries
	for _, k := range s.keys(name) {
		r := s.series[k]
		i := sort.Search(len(r.Points), func(i int) bool { return !r.Points[i].At.Before(since) })
		if i > 0 {
			i--
		}
		ms := r.MetricSeries
		ms.Points = append([]MetricPoint(nil), r.Points[i:]...)
		out = append(out, ms)
	}
	return out
}

// Window reads every series over (since, newest point]: a counter's or a
// histogram's increase against the last point at or before since (zero
// when the series began after since and nothing of it was dropped), a
// gauge's newest value. A series with no point after since is left out.
func (s *MetricStore) Window(since time.Time) []WindowStat {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []WindowStat
	for _, k := range s.keys("") {
		r := s.series[k]
		n := len(r.Points)
		if n == 0 || !r.Points[n-1].At.After(since) {
			continue
		}
		last := r.Points[n-1]
		w := WindowStat{Name: r.Name, Unit: r.Unit, Kind: r.Kind, Attributes: r.Attributes, Bounds: r.Bounds}
		if r.Kind == KindGauge {
			w.Value = last.Value
			out = append(out, w)
			continue
		}
		var base MetricPoint
		i := sort.Search(n, func(i int) bool { return r.Points[i].At.After(since) })
		switch {
		case i > 0:
			base = r.Points[i-1]
		case r.trimmed:
			base = r.Points[0] // the origin is gone: count from the oldest point kept
		}
		w.Value = last.Value - base.Value
		w.Sum = last.Sum - base.Sum
		if r.Kind == KindHistogram {
			w.Buckets = make([]uint64, len(last.Buckets))
			for j, c := range last.Buckets {
				if j < len(base.Buckets) && base.Buckets[j] <= c {
					c -= base.Buckets[j]
				}
				w.Buckets[j] = c
			}
		}
		out = append(out, w)
	}
	return out
}

// keys returns the series keys of name (all when ""), sorted. The caller
// holds mu.
func (s *MetricStore) keys(name string) []string {
	out := make([]string, 0, len(s.series))
	for k, r := range s.series {
		if name == "" || r.Name == name {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
