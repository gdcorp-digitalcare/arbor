package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// ListNodes reads every node's reflection from the fleet hash, sorted by
// id, and marks a node stale when its last write is older than three
// reflect intervals. A field that does not decode is listed stale under its
// id rather than hidden.
func TestListNodesMarksStaleNodes(t *testing.T) {
	ctx := context.Background()
	clock := memory.NewClock(T0)
	eph := memory.NewEphemeralStore()
	write := func(id string, seen time.Time, residents ...domain.NodeResident) {
		r := domain.NodeReflection{ID: id, Seen: seen, StartedAt: T0.Add(-time.Hour), Version: domain.NodeVersion{Version: "v1"}, Hostname: id + ".local",
			Residents: residents, Claims: len(residents), Sessions: len(residents)}
		raw, err := json.Marshal(r)
		require.NoError(t, err)
		require.NoError(t, eph.HashSet(ctx, domain.FleetKey(), id, string(raw), time.Minute, clock.Now()))
	}
	clock.Advance(10 * time.Second)
	now := clock.Now()
	write("node-b", now.Add(-7*time.Second)) // > 3 * 2s: stale
	write("node-a", now.Add(-time.Second), domain.NodeResident{AgentID: "a1", SessionID: "s1", DefinitionURN: "care:one:1", Epoch: 3, State: domain.ResidentTurn})
	write("node-c", now.Add(-6*time.Second)) // exactly 3 intervals: still fresh
	require.NoError(t, eph.HashSet(ctx, domain.FleetKey(), "node-z", "{not json", time.Minute, now))

	u := usecase.ListNodes{Store: eph, Clock: clock, Interval: 2 * time.Second}
	nodes, err := u.Do(as(employee))
	require.NoError(t, err)
	require.Len(t, nodes, 4)
	assert.Equal(t, []string{"node-a", "node-b", "node-c", "node-z"}, []string{nodes[0].ID, nodes[1].ID, nodes[2].ID, nodes[3].ID}, "sorted by id")

	assert.False(t, nodes[0].Stale)
	assert.Equal(t, "node-a.local", nodes[0].Hostname)
	assert.Equal(t, "v1", nodes[0].Version.Version)
	require.Len(t, nodes[0].Residents, 1)
	assert.Equal(t, domain.ResidentTurn, nodes[0].Residents[0].State)
	assert.Equal(t, 1, nodes[0].Claims)

	assert.True(t, nodes[1].Stale, "seen 7s ago with a 2s interval")
	assert.False(t, nodes[2].Stale, "seen exactly 3 intervals ago is not yet stale")
	assert.True(t, nodes[3].Stale, "an undecodable reflection is shown stale, not hidden")
	assert.Empty(t, nodes[3].Hostname)

	// An empty fleet is an empty list, not nil.
	empty, err := usecase.ListNodes{Store: memory.NewEphemeralStore(), Clock: clock, Interval: 2 * time.Second}.Do(ctx)
	require.NoError(t, err)
	assert.NotNil(t, empty)
	assert.Empty(t, empty)
}

// Each node's storage comes from its reflected gauges
// (telemetry.MetricNodeStorage), one reading per kind, sorted; a node that
// reflects no storage gauge lists none.
func TestListNodesReadsEachNodesStorage(t *testing.T) {
	ctx := context.Background()
	clock := memory.NewClock(T0)
	eph := memory.NewEphemeralStore()
	metrics := map[string]float64{}
	telemetry.EncodeMetricSamples("5m", []telemetry.MetricSample{
		{Name: telemetry.MetricNodeStorage, Kind: telemetry.MetricGauge, Attrs: map[string]string{"node.id": "n1", "storage.kind": "database", "storage.backend": "postgres"}, Value: 0},
		{Name: telemetry.MetricNodeStorage, Kind: telemetry.MetricGauge, Attrs: map[string]string{"node.id": "n1", "storage.kind": "blobs", "storage.backend": "localfs"}, Value: 2048},
		{Name: telemetry.MetricProcessHeap, Kind: telemetry.MetricGauge, Attrs: map[string]string{"node.id": "n1"}, Value: 7},
	}, metrics)
	for id, m := range map[string]map[string]float64{"n1": metrics, "n2": nil} {
		raw, err := json.Marshal(domain.NodeReflection{ID: id, Seen: T0, Metrics: m})
		require.NoError(t, err)
		require.NoError(t, eph.HashSet(ctx, domain.FleetKey(), id, string(raw), time.Minute, T0))
	}
	nodes, err := usecase.ListNodes{Store: eph, Clock: clock, Interval: 2 * time.Second}.Do(ctx)
	require.NoError(t, err)
	require.Len(t, nodes, 2)
	assert.Equal(t, []usecase.NodeStorage{
		{Kind: "blobs", Backend: "localfs", Bytes: 2048},
		{Kind: "database", Backend: "postgres", Bytes: 0},
	}, nodes[0].Storage)
	assert.Empty(t, nodes[1].Storage)
}
