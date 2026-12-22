package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// views/nodes is every node as its reflection gives it (residents by
// state, placements, the process, storage, stores, warnings, the leases it
// lost), the stores once each from the freshest node with the bytes
// measured, the placements the residents are in, and the events merged
// newest first.
func TestEnvNodes_TheNodesStoresPlacementsAndEvents(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	metrics := map[string]float64{}
	telemetry.EncodeMetricSamples("5m", []telemetry.MetricSample{
		{Name: telemetry.MetricProcessCPU, Kind: telemetry.MetricCounter, Value: 150},
		{Name: telemetry.MetricProcessGoroutines, Kind: telemetry.MetricGauge, Value: 40},
		{Name: telemetry.MetricProcessHeap, Kind: telemetry.MetricGauge, Value: 1 << 20},
		{Name: telemetry.MetricProcessRSS, Kind: telemetry.MetricGauge, Value: 3 << 20},
		{Name: telemetry.MetricProcessMaxRSS, Kind: telemetry.MetricGauge, Value: 5 << 20},
		{Name: telemetry.MetricMeterPrefix + domain.CounterSteps, Kind: telemetry.MetricCounter, Value: 600},
	}, metrics)
	telemetry.EncodeMetricSamples("1h", []telemetry.MetricSample{{Name: telemetry.MetricRuntimeLeaseLost, Kind: telemetry.MetricCounter, Value: 2}}, metrics)
	nodes := []usecase.NodeStatus{
		{NodeReflection: domain.NodeReflection{ID: "n1", Seen: now, StartedAt: now.Add(-time.Hour), Version: domain.NodeVersion{Version: "0.4.0", Commit: "abc"}, Hostname: "h1",
			Residents: []domain.NodeResident{{AgentID: "a1", SessionID: "eu.s1", DefinitionURN: "care:front:1", State: domain.ResidentTurn}, {AgentID: "a2", SessionID: "s2", DefinitionURN: "desk:front:1", State: domain.ResidentHeld}},
			Claims:    2, Sessions: 2, Metrics: metrics,
			Stores: []domain.NodeStore{{Kind: domain.StoreCoordination, Backend: "sqlite", Reachable: true, Since: now.Add(-time.Hour)}}},
			Storage: []usecase.NodeStorage{{Kind: telemetry.StorageDatabase, Backend: "sqlite", Bytes: 4096}}},
		{NodeReflection: domain.NodeReflection{ID: "n2", Seen: now.Add(-time.Hour), Version: domain.NodeVersion{Version: "0.4.0"},
			Stores: []domain.NodeStore{{Kind: domain.StoreCoordination, Backend: "sqlite", Reachable: false}}}, Stale: true},
	}
	views := usecase.EnvViews{
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) { return nodes, nil },
		Events: func(_ context.Context, q usecase.ReadNodeEventsQuery) (usecase.ReadNodeEventsResult, error) {
			at := now.Add(-time.Minute)
			if q.Node == "n2" {
				at = now.Add(-2 * time.Hour)
			}
			return usecase.ReadNodeEventsResult{Events: []usecase.NodeEventEntry{{ID: domain.StreamID{Major: 1}, NodeEvent: domain.NodeEvent{At: at, Node: q.Node, Kind: domain.NodeEventClaim}}}}, nil
		},
		Clock: fixedClock{now},
	}
	v, err := views.NodesList(context.Background(), usecase.EnvNodesQuery{})
	require.NoError(t, err)
	assert.Equal(t, "degraded", v.Head.Health)
	require.Len(t, v.Nodes, 2)
	n1 := v.Nodes[0]
	assert.Equal(t, "up", n1.State)
	assert.Equal(t, usecase.NodeResidents{Turn: 1, Held: 1}, n1.Residents)
	assert.Equal(t, []string{"", "eu"}, n1.Placements)
	assert.Equal(t, usecase.NodeProcess{CPU: 0.5, RSSBytes: 3 << 20, MaxRSSBytes: 5 << 20, HeapBytes: 1 << 20, Goroutines: 40}, n1.Process, "150 CPU seconds over five minutes; the resident set where the platform reads it, its peak on every Unix")
	assert.InDelta(t, 2, n1.StepsPerSecond, 0.0001)
	assert.EqualValues(t, 2, n1.LeasesLost1h)
	assert.Equal(t, "stale", v.Nodes[1].State)
	require.Len(t, v.Stores, 1)
	assert.True(t, v.Stores[0].Reachable, "the fresh node's report, not the stale one's")
	require.NotNil(t, v.Stores[0].Bytes)
	assert.EqualValues(t, 4096, *v.Stores[0].Bytes)
	sq := &usecase.EnvPlacementStore{Backend: "sqlite"}
	assert.Equal(t, []usecase.EnvPlacement{{Name: "", Sessions: 1, Apps: []string{"desk"}, Nodes: []string{"n1"}, Store: sq}, {Name: "eu", Sessions: 1, Apps: []string{"care"}, Nodes: []string{"n1"}, Store: sq}}, v.Placements,
		"each in the kernel store of the node holding it")
	require.Len(t, v.Events, 2)
	assert.Equal(t, []string{"n1", "n2"}, []string{v.Events[0].Node, v.Events[1].Node}, "newest first")
}

// A stale node's residents are what it last reported, not where sessions run
// now: its own row keeps them, but the placements count only the live nodes'
// (as the stores do), so a placement only a stale node held is not listed.
func TestEnvNodes_AStaleNodesResidentsAreLeftOutOfThePlacements(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	nodes := []usecase.NodeStatus{
		{NodeReflection: domain.NodeReflection{ID: "n1", Seen: now, Placer: "by-app",
			Residents: []domain.NodeResident{{AgentID: "a1", SessionID: "eu.s1", DefinitionURN: "care:front:1", State: domain.ResidentTurn}},
			Stores:    []domain.NodeStore{{Kind: domain.StoreCoordination, Backend: "postgres", Reachable: true}}}},
		{NodeReflection: domain.NodeReflection{ID: "n2", Seen: now.Add(-time.Hour), Placer: "old",
			Residents: []domain.NodeResident{
				{AgentID: "a8", SessionID: "eu.s8", DefinitionURN: "gone:front:1", State: domain.ResidentIdle},
				{AgentID: "a9", SessionID: "us.s9", DefinitionURN: "gone:front:1", State: domain.ResidentHeld}},
			Stores: []domain.NodeStore{{Kind: domain.StoreCoordination, Backend: "sqlite"}}}, Stale: true},
	}
	views := usecase.EnvViews{Nodes: func(context.Context) ([]usecase.NodeStatus, error) { return nodes, nil }, Clock: fixedClock{now}}
	v, err := views.NodesList(context.Background(), usecase.EnvNodesQuery{})
	require.NoError(t, err)
	require.Len(t, v.Nodes, 2)
	assert.Equal(t, usecase.NodeResidents{Idle: 1, Held: 1}, v.Nodes[1].Residents, "the stale node's row keeps what it last reported")
	assert.Equal(t, []string{"eu", "us"}, v.Nodes[1].Placements)
	assert.Equal(t, []usecase.EnvPlacement{{Name: "eu", Sessions: 1, Apps: []string{"care"}, Nodes: []string{"n1"}, Placer: "by-app",
		Store: &usecase.EnvPlacementStore{Backend: "postgres"}}}, v.Placements, "the live node's alone; us, held only by the stale node, is not listed")
}

// views/nodes carries each node's stream backlog, its open follows and its
// activity books as
// its reflection gives them (the sweep's last read, the edge's counts), so
// the Nodes page needs no second request; absent where the node reflects
// none.
func TestEnvNodes_EachNodesBacklogAndFollowers(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	backlog := &domain.NodeBacklog{SweptAt: now, Rows: 3, OldestAt: now.Add(-time.Minute),
		Sessions: []domain.NodeBacklogSession{{SessionID: "s1", Rows: 3, OldestAt: now.Add(-time.Minute)}}}
	followers := &domain.NodeFollowers{Outbox: 2, Tail: 1}
	books := &domain.NodeBooks{Held: 2, Bytes: 3 << 20, Evictions: 5, Oversized: 1, Budget: 256 << 20, Restarts: 1,
		Rebuilds: domain.NodeBookRebuilds{Late: 2, Inconsistent: 3}, Reference: domain.NodeBookReference{OpenWrite: 4, OlderHead: 5, Broken: 6, Filtered: 7, Grades: 8, GradesNoJudge: 10, GradesNotPlaced: 11, Oversized: 9}}
	nodes := []usecase.NodeStatus{
		{NodeReflection: domain.NodeReflection{ID: "n1", Seen: now, Backlog: backlog, Followers: followers, Books: books}},
		{NodeReflection: domain.NodeReflection{ID: "n2", Seen: now}},
	}
	views := usecase.EnvViews{Nodes: func(context.Context) ([]usecase.NodeStatus, error) { return nodes, nil }, Clock: fixedClock{now}}
	v, err := views.NodesList(context.Background(), usecase.EnvNodesQuery{})
	require.NoError(t, err)
	require.Len(t, v.Nodes, 2)
	assert.Equal(t, backlog, v.Nodes[0].Backlog)
	assert.Equal(t, followers, v.Nodes[0].Followers)
	assert.Equal(t, books, v.Nodes[0].Books, "its activity books")
	raw, err := json.Marshal(v.Nodes[0])
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"books":{"held":2,"bytes":3145728,"evictions":5,"oversized":1,"budget":268435456,"restarts":1,`+
		`"rebuilds":{"late":2,"inconsistent":3},"reference":{"open_write":4,"older_head":5,"broken":6,"filtered":7,"grades":8,"grades_no_judge":10,"grades_not_placed":11,"oversized":9}}`)
	assert.Nil(t, v.Nodes[1].Books, "a node that keeps none")
	assert.Nil(t, v.Nodes[1].Backlog, "a node whose sweep found none")
	assert.Nil(t, v.Nodes[1].Followers, "a node whose edge keeps no account")
}
