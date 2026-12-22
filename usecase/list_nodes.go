package usecase

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// ListNodes is the fleet view: every node's own reflection (what it is and
// what it hosts) as last written into the fleet hash, sorted by node id. A
// node whose last write is older than three reflect intervals is stale; one
// that stopped cleanly removed itself, and one that crashed expires with the
// hash's TTL. It is an operator's view: the edge admits it by coarse scope.
type ListNodes struct {
	Store domain.EphemeralStore
	Clock domain.Clock
	// Interval is the nodes' reflect interval; stale is now - seen > 3 * Interval.
	Interval time.Duration
}

// NodeStatus is one node's reflection with the reader's staleness verdict
// and its storage as it last measured it.
type NodeStatus struct {
	domain.NodeReflection
	Stale bool
	// Storage is the node's storage gauge (telemetry.MetricNodeStorage) by
	// kind, sorted; empty for a node that reflects none.
	Storage []NodeStorage
}

// NodeStorage is one kind of what a node keeps (telemetry.StorageDatabase,
// telemetry.StorageBlobs) on its backend; Bytes is zero where the node
// cannot measure it (postgres); an s3 blob store's is its bucket prefix's.
type NodeStorage struct {
	Kind    string `json:"kind"`
	Backend string `json:"backend"`
	Bytes   int64  `json:"bytes"`
}

// storageOf reads the storage gauges out of a node's reflected metrics.
func storageOf(metrics map[string]float64) []NodeStorage {
	var out []NodeStorage
	for _, s := range telemetry.DecodeMetricSamples(metrics, "") {
		if s.Name != telemetry.MetricNodeStorage || s.Kind != telemetry.MetricGauge {
			continue
		}
		out = append(out, NodeStorage{Kind: s.Attrs[string(telemetry.KeyStorageKind)], Backend: s.Attrs[string(telemetry.KeyStorageBackend)], Bytes: int64(s.Value)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}

// Do runs the query.
func (u ListNodes) Do(ctx context.Context) ([]NodeStatus, error) {
	now := u.Clock.Now()
	fields, err := u.Store.HashGetAll(ctx, domain.FleetKey(), now)
	if err != nil {
		return nil, err
	}
	out := make([]NodeStatus, 0, len(fields))
	for id, raw := range fields {
		var r domain.NodeReflection
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			// A field that does not decode is still a node that wrote
			// something: show it, stale, rather than hide it.
			out = append(out, NodeStatus{NodeReflection: domain.NodeReflection{ID: id}, Stale: true})
			continue
		}
		if r.ID == "" {
			r.ID = id
		}
		if r.Residents == nil {
			r.Residents = []domain.NodeResident{}
		}
		out = append(out, NodeStatus{NodeReflection: r, Stale: now.Sub(r.Seen) > 3*u.Interval, Storage: storageOf(r.Metrics)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
