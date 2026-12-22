package telemetry

import (
	"math"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Metric kinds as a window reads them (model.md §11 "Metrics and views").
const (
	MetricCounter   = "counter"   // monotonic: a window reads its increase
	MetricGauge     = "gauge"     // a level: a window reads the last value
	MetricHistogram = "histogram" // a distribution: a window reads its observations
)

// MetricSample is one series' account of a window: a counter's increase
// over it, a gauge's last value, a histogram's observations in it (Value
// is their count, Sum their total, Buckets the per-bucket increase over
// Bounds). Attrs are the series' dimensions; never a session or an agent
// id, which are unbounded.
type MetricSample struct {
	Name    string            `json:"name"`
	Kind    string            `json:"kind"`
	Attrs   map[string]string `json:"attrs,omitempty"`
	Value   float64           `json:"value"`
	Sum     float64           `json:"sum,omitempty"`
	Bounds  []float64         `json:"bounds,omitempty"`
	Buckets []float64         `json:"buckets,omitempty"` // len(Bounds)+1; the last is +Inf
	// P50, P95 and P99 are a histogram's quantiles when it travels without
	// its buckets (a node's reflection); Quantile prefers the buckets.
	P50 float64 `json:"p50,omitempty"`
	P95 float64 `json:"p95,omitempty"`
	P99 float64 `json:"p99,omitempty"`
}

// ViewSeries is one series' points over a window, oldest first: a
// counter's cumulative value, a gauge's level, at each sample.
type ViewSeries struct {
	Name   string            `json:"name"`
	Kind   string            `json:"kind"`
	Attrs  map[string]string `json:"attrs,omitempty"`
	Points []ViewPoint       `json:"points"`
}

// ViewPoint is one sample of a series.
type ViewPoint struct {
	At    time.Time `json:"at"`
	Value float64   `json:"value"`
}

// Quantile estimates the q-quantile (0 < q < 1) of a histogram sample:
// from its buckets by linear interpolation inside the bucket the rank
// falls in (an observation in the +Inf bucket reads as the last bound),
// else from the carried P50/P95/P99 nearest q. Zero when it observed
// nothing.
func (s MetricSample) Quantile(q float64) float64 {
	if len(s.Buckets) == 0 || len(s.Buckets) != len(s.Bounds)+1 {
		switch {
		case q <= 0.5:
			return s.P50
		case q <= 0.95:
			return s.P95
		default:
			return s.P99
		}
	}
	var total float64
	for _, c := range s.Buckets {
		total += c
	}
	if total <= 0 {
		return 0
	}
	rank := q * total
	var cum float64
	for i, c := range s.Buckets {
		if cum+c < rank || c == 0 {
			cum += c
			continue
		}
		if i == len(s.Bounds) { // +Inf: the last bound is all we know
			if len(s.Bounds) == 0 {
				return 0
			}
			return s.Bounds[len(s.Bounds)-1]
		}
		lo := 0.0
		if i > 0 {
			lo = s.Bounds[i-1]
		}
		hi := s.Bounds[i]
		return lo + (hi-lo)*(rank-cum)/c
	}
	return s.Bounds[len(s.Bounds)-1]
}

// MergeHistograms folds histogram samples into one: counts and sums add,
// and the buckets add when every sample has the same bounds. When they do
// not (or a sample carries none), the result has no buckets and its
// quantiles are the largest of the samples': an upper estimate, never an
// average of percentiles.
func MergeHistograms(samples []MetricSample) MetricSample {
	out := MetricSample{Kind: MetricHistogram}
	exact := len(samples) > 0
	for i, s := range samples {
		if i == 0 {
			out.Name = s.Name
			out.Bounds = append([]float64(nil), s.Bounds...)
			out.Buckets = make([]float64, len(s.Buckets))
		}
		out.Value += s.Value
		out.Sum += s.Sum
		if exact && (len(s.Buckets) == 0 || !sameBounds(s.Bounds, out.Bounds) || len(s.Buckets) != len(out.Buckets)) {
			exact = false
		}
		if exact {
			for j, c := range s.Buckets {
				out.Buckets[j] += c
			}
		}
	}
	if !exact {
		out.Bounds, out.Buckets = nil, nil
		for _, s := range samples {
			if s.Value == 0 {
				continue
			}
			out.P50 = math.Max(out.P50, s.Quantile(0.5))
			out.P95 = math.Max(out.P95, s.Quantile(0.95))
			out.P99 = math.Max(out.P99, s.Quantile(0.99))
		}
	}
	return out
}

func sameBounds(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// MetricWindowSpec is one window a view reads: its name and length.
type MetricWindowSpec struct {
	Name string
	D    time.Duration
}

// MetricWindows are the windows a view reads, by name, shortest first (a
// fresh slice on every call: nothing outside can change them).
func MetricWindows() []MetricWindowSpec {
	return []MetricWindowSpec{{"5m", 5 * time.Minute}, {"15m", 15 * time.Minute}, {"1h", time.Hour}, {"24h", 24 * time.Hour}}
}

// MetricWindow resolves a window name; ok is false for a name not in
// MetricWindows.
func MetricWindow(name string) (time.Duration, bool) {
	for _, w := range MetricWindows() {
		if w.Name == name {
			return w.D, true
		}
	}
	return 0, false
}

// metricNow is the window a gauge is encoded under: its level now reads
// the same in every window.
const metricNow = "now"

// EncodeMetricSamples flattens one window's samples into a node
// reflection's Metrics map (domain.NodeReflection.Metrics): one entry per number,
// keyed name{k=v,...}@window#stat with keys and values query-escaped. A
// counter is #v (its increase), a gauge #v under the window "now", a
// histogram #count, #p50, #p95, #p99 (its buckets and its sum stay home: no
// reader reads a sum). Only the series some reader decodes are carried
// (ReflectedSeries).
func EncodeMetricSamples(window string, samples []MetricSample, into map[string]float64) {
	carried := reflectedSet()
	for _, s := range samples {
		if _, ok := carried[s.Name]; !ok {
			continue
		}
		switch s.Kind {
		case MetricGauge:
			into[metricKey(s, metricNow, "v")] = s.Value
		case MetricHistogram:
			into[metricKey(s, window, "count")] = s.Value
			into[metricKey(s, window, "p50")] = s.Quantile(0.5)
			into[metricKey(s, window, "p95")] = s.Quantile(0.95)
			into[metricKey(s, window, "p99")] = s.Quantile(0.99)
		default:
			into[metricKey(s, window, "v")] = s.Value
		}
	}
}

func metricKey(s MetricSample, window, stat string) string {
	keys := make([]string, 0, len(s.Attrs))
	for k := range s.Attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(s.Name)
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(url.QueryEscape(k))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(s.Attrs[k]))
	}
	b.WriteString("}@")
	b.WriteString(window)
	b.WriteByte('#')
	b.WriteString(stat)
	return b.String()
}

// DecodeMetricSamples reads back what EncodeMetricSamples wrote for one
// window: its counters and histograms, and every gauge. A malformed entry
// is skipped: a reflection is advisory and one bad key hides nothing else.
func DecodeMetricSamples(m map[string]float64, window string) []MetricSample {
	type stats struct{ s MetricSample }
	by := map[string]*stats{}
	var order []string
	for key, v := range m {
		open := strings.IndexByte(key, '{')
		at := strings.LastIndex(key, "}@")
		hash := strings.LastIndexByte(key, '#')
		if open <= 0 || at < open || hash < at {
			continue
		}
		w, stat := key[at+2:hash], key[hash+1:]
		if w != window && w != metricNow {
			continue
		}
		series := key[:at+1]
		st := by[series]
		if st == nil {
			attrs, ok := decodeAttrs(key[open+1 : at])
			if !ok {
				continue
			}
			st = &stats{s: MetricSample{Name: key[:open], Attrs: attrs}}
			by[series] = st
			order = append(order, series)
		}
		switch {
		case w == metricNow:
			st.s.Kind, st.s.Value = MetricGauge, v
		case stat == "v":
			st.s.Kind, st.s.Value = MetricCounter, v
		default:
			st.s.Kind = MetricHistogram
			switch stat {
			case "count":
				st.s.Value = v
			case "sum":
				st.s.Sum = v
			case "p50":
				st.s.P50 = v
			case "p95":
				st.s.P95 = v
			case "p99":
				st.s.P99 = v
			}
		}
	}
	sort.Strings(order)
	out := make([]MetricSample, 0, len(order))
	for _, k := range order {
		out = append(out, by[k].s)
	}
	return out
}

func decodeAttrs(raw string) (map[string]string, bool) {
	attrs := map[string]string{}
	if raw == "" {
		return attrs, true
	}
	for _, pair := range strings.Split(raw, ",") {
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			return nil, false
		}
		dk, err1 := url.QueryUnescape(k)
		dv, err2 := url.QueryUnescape(v)
		if err1 != nil || err2 != nil {
			return nil, false
		}
		attrs[dk] = dv
	}
	return attrs, true
}
