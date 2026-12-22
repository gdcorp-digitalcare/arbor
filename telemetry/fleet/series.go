package fleet

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// The fleet's metrics store: each node appends a snapshot of its series'
// cumulative values to a stream of its own at most once a
// SeriesResolution, kept SeriesRetention; any node reads every node's.
// The cost is bounded: MaxSeriesEntries snapshots a node, each about the
// node's series count times ~150 bytes (a node with 200 series keeps about
// 30 KB a snapshot, 10 MB in all).
const (
	SeriesResolution = time.Minute
	SeriesRetention  = 6 * time.Hour
	MaxSeriesEntries = int(SeriesRetention / SeriesResolution)
)

// SeriesKey is one node's snapshots, in the fleet's slot beside its
// reflections.
func SeriesKey(node string) domain.Key { return domain.Key{Session: "fleet", Name: "metrics:" + node} }

// SeriesNodesKey is the nodes that wrote snapshots: field = node id,
// value = its last write's time.
func SeriesNodesKey() domain.Key { return domain.Key{Session: "fleet", Name: "metric-nodes"} }

// The fields of a snapshot entry.
const (
	fieldAt      = "at" // RFC 3339 with nanoseconds
	fieldSamples = "v"  // []sample as JSON
)

type sample struct {
	Name    string            `json:"n"`
	Kind    string            `json:"k"`
	Unit    string            `json:"u,omitempty"`
	Attrs   map[string]string `json:"a,omitempty"`
	Bounds  []float64         `json:"b,omitempty"`
	Value   float64           `json:"v"`
	Sum     float64           `json:"s,omitempty"`
	Buckets []uint64          `json:"c,omitempty"`
}

// Series is the fleet's metrics component for one node: a
// telemetry.SeriesWriter of that node's snapshots (Metrics.OnSample) and a
// telemetry.SeriesReader of every node's.
type Series struct {
	eph   domain.EphemeralStore
	clock domain.Clock
	node  string

	mu   sync.Mutex
	last time.Time // the last snapshot written
}

var (
	_ telemetry.SeriesReader = (*Series)(nil)
	_ telemetry.SeriesWriter = (*Series)(nil)
)

// NewSeries returns the component on eph, writing as node.
func NewSeries(eph domain.EphemeralStore, clock domain.Clock, node string) *Series {
	return &Series{eph: eph, clock: clock, node: node}
}

// RecordSeries implements telemetry.SeriesWriter: the first snapshot in
// each SeriesResolution is appended (the stream's id is the sample's
// time), the rest coalesce into it.
func (s *Series) RecordSeries(ctx context.Context, at time.Time, latest []telemetry.MetricSeries) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.last.IsZero() && at.Truncate(SeriesResolution).Equal(s.last.Truncate(SeriesResolution)) {
		return nil
	}
	out := make([]sample, 0, len(latest))
	for _, ms := range latest {
		if len(ms.Points) == 0 {
			continue
		}
		p := ms.Points[len(ms.Points)-1]
		out = append(out, sample{Name: ms.Name, Kind: string(ms.Kind), Unit: ms.Unit, Attrs: ms.Attributes, Bounds: ms.Bounds,
			Value: p.Value, Sum: p.Sum, Buckets: p.Buckets})
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	fields := map[string]string{fieldAt: at.UTC().Format(time.RFC3339Nano), fieldSamples: string(raw)}
	if _, err := s.eph.AppendStream(ctx, SeriesKey(s.node), nil, fields, domain.AppendOpts{MaxLen: MaxSeriesEntries, TTL: SeriesRetention}, at); err != nil {
		return err
	}
	if err := s.eph.HashSet(ctx, SeriesNodesKey(), s.node, fields[fieldAt], SeriesRetention, at); err != nil {
		return err
	}
	s.last = at
	return nil
}

// snapshot is one node's entry read back.
type snapshot struct {
	at      time.Time
	samples []sample
}

// nodes are the nodes that wrote a snapshot within the retention, sorted.
func (s *Series) nodes(ctx context.Context, now time.Time) ([]string, error) {
	all, err := s.eph.HashGetAll(ctx, SeriesNodesKey(), now)
	if err != nil {
		return nil, err
	}
	var out []string
	for node, v := range all {
		at, err := time.Parse(time.RFC3339Nano, v)
		if err != nil || now.Sub(at) > SeriesRetention {
			continue
		}
		out = append(out, node)
	}
	sort.Strings(out)
	return out, nil
}

func (s *Series) snapshots(ctx context.Context, node string, after domain.StreamID, limit int, now time.Time) ([]snapshot, error) {
	batches, err := s.eph.ReadStreams(ctx, []domain.StreamRead{{Key: SeriesKey(node), After: after}}, limit, false, now)
	if err != nil {
		return nil, err
	}
	var out []snapshot
	for _, b := range batches {
		for _, e := range b.Entries {
			at, err := time.Parse(time.RFC3339Nano, e.Fields[fieldAt])
			if err != nil {
				continue // advisory: one bad entry hides nothing else
			}
			var ss []sample
			if err := json.Unmarshal([]byte(e.Fields[fieldSamples]), &ss); err != nil {
				continue
			}
			out = append(out, snapshot{at: at, samples: ss})
		}
	}
	return out, nil
}

// latest is a node's newest snapshot, if any.
func (s *Series) latest(ctx context.Context, node string, now time.Time) ([]snapshot, error) {
	info, err := s.eph.StreamInfo(ctx, SeriesKey(node), now)
	if err != nil || info.Length == 0 {
		return nil, err
	}
	before := domain.StreamID{Major: info.Last.Major, Minor: info.Last.Minor - 1}
	if info.Last.Minor == 0 {
		before = domain.StreamID{Major: info.Last.Major - 1, Minor: 1<<63 - 1}
	}
	return s.snapshots(ctx, node, before, 1, now)
}

func header(node string, sm sample) telemetry.MetricSeries {
	attrs := make(map[string]string, len(sm.Attrs)+1)
	for k, v := range sm.Attrs {
		attrs[k] = v
	}
	if attrs[string(telemetry.KeyNodeID)] == "" {
		attrs[string(telemetry.KeyNodeID)] = node
	}
	return telemetry.MetricSeries{Name: sm.Name, Kind: telemetry.MetricKind(sm.Kind), Unit: sm.Unit, Attributes: attrs, Bounds: sm.Bounds}
}

// known is every series of every node's newest snapshot, without points.
func (s *Series) known(ctx context.Context, nodes []string, now time.Time) ([]telemetry.MetricSeries, error) {
	var out []telemetry.MetricSeries
	for _, node := range nodes {
		snaps, err := s.latest(ctx, node, now)
		if err != nil {
			return nil, err
		}
		for _, sn := range snaps {
			for _, sm := range sn.samples {
				out = append(out, header(node, sm))
			}
		}
	}
	return out, nil
}

// MetricNames implements telemetry.SeriesReader: what the nodes' newest
// snapshots hold.
func (s *Series) MetricNames(ctx context.Context) ([]telemetry.MetricInfo, error) {
	now := s.clock.Now()
	nodes, err := s.nodes(ctx, now)
	if err != nil {
		return nil, err
	}
	headers, err := s.known(ctx, nodes, now)
	if err != nil {
		return nil, err
	}
	return telemetry.NamesOf(headers), nil
}

// MetricSeries implements telemetry.SeriesReader: every node's snapshots
// since the query's start (a resolution before it, for a baseline), a
// series fresh when the node's first snapshot read does not hold it.
func (s *Series) MetricSeries(ctx context.Context, q telemetry.SeriesQuery) (telemetry.SeriesResult, error) {
	now := s.clock.Now()
	nodes, err := s.nodes(ctx, now)
	if err != nil {
		return telemetry.SeriesResult{}, err
	}
	headers, err := s.known(ctx, nodes, now)
	if err != nil {
		return telemetry.SeriesResult{}, err
	}
	var series []telemetry.MetricSeries
	for _, node := range nodes {
		snaps, err := s.snapshots(ctx, node, afterTime(telemetry.SeriesSince(q).Add(-SeriesResolution)), MaxSeriesEntries, now)
		if err != nil {
			return telemetry.SeriesResult{}, err
		}
		by := map[string]*telemetry.MetricSeries{}
		var order []string
		for i, sn := range snaps {
			for _, sm := range sn.samples {
				if sm.Name != q.Name {
					continue
				}
				h := header(node, sm)
				key := seriesID(h)
				ms := by[key]
				if ms == nil {
					h.Fresh = i > 0 // the node's first snapshot read did not hold it: it began after
					ms = &h
					by[key] = ms
					order = append(order, key)
					headers = append(headers, h)
				}
				ms.Points = append(ms.Points, telemetry.MetricPoint{At: sn.at, Value: sm.Value, Sum: sm.Sum, Buckets: sm.Buckets})
			}
		}
		for _, k := range order {
			series = append(series, *by[k])
		}
	}
	return telemetry.ReadSeries(series, telemetry.NamesOf(headers), q)
}

func seriesID(ms telemetry.MetricSeries) string {
	keys := make([]string, 0, len(ms.Attributes))
	for k := range ms.Attributes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	id := ms.Name
	for _, k := range keys {
		id += "\x00" + k + "=" + ms.Attributes[k]
	}
	return id
}
