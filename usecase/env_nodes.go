package usecase

import (
	"context"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// The environment's Nodes page (docs/2026-11-08-design-console-views.md §3, §6.1
// "Environment Nodes"): views/nodes, every node as its reflection gives
// it, the stores once each, the placements the residents are in, and the
// nodes' runtime events merged, newest first. Operators only (the
// route's).

// DefaultNodeViewEvents is how many events a node's tail gives views/nodes.
const DefaultNodeViewEvents = 50

// EnvNodesQuery: EventsLimit is the merged events' count (0:
// DefaultNodeViewEvents).
type EnvNodesQuery struct {
	EventsLimit int
}

// NodeResidents is a node's residents by state.
type NodeResidents struct {
	Turn int `json:"turn"`
	Idle int `json:"idle"`
	Held int `json:"held"`
}

// NodeProcess is a node's process as it last reflected it: its CPU as a
// share of one core over the last five minutes, its resident and heap
// bytes, its goroutines.
type NodeProcess struct {
	CPU         float64 `json:"cpu"`
	RSSBytes    int64   `json:"rss_bytes,omitempty"`     // the resident set now, where the platform reads it (Linux)
	MaxRSSBytes int64   `json:"max_rss_bytes,omitempty"` // its peak since the process began (every Unix)
	HeapBytes   int64   `json:"heap_bytes"`
	Goroutines  int     `json:"goroutines"`
	// Series is the process over the view's window (NodeProcessSeries);
	// absent when the node reads no metrics component.
	Series *NodeProcessSeries `json:"series,omitempty"`
}

// EnvNodesRow is one node of views/nodes.
type EnvNodesRow struct {
	ID         string               `json:"id"`
	State      string               `json:"state"` // up | stale
	Version    domain.NodeVersion   `json:"version"`
	Hostname   string               `json:"hostname"`
	Placer     string               `json:"placer,omitempty"` // the placer it places new sessions by
	StartedAt  time.Time            `json:"started_at"`
	Seen       time.Time            `json:"seen"`
	Residents  NodeResidents        `json:"residents"`
	Claims     int                  `json:"claims"`
	Sessions   int                  `json:"sessions"`
	Placements []string             `json:"placements"`
	Process    NodeProcess          `json:"process"`
	Storage    []NodeStorage        `json:"storage"`
	Stores     []domain.NodeStore   `json:"stores"`
	Warnings   []domain.NodeWarning `json:"warnings"`
	Circuits   []domain.NodeCircuit `json:"circuits"`
	// StepsPerSecond is the steps the node committed over the last five
	// minutes, a second; LeasesLost1h the lease renewals it lost in the
	// last hour (its reflection's windows).
	StepsPerSecond float64 `json:"steps_per_second"`
	LeasesLost1h   int64   `json:"leases_lost_1h"`
	// Backlog is the stream backlog the node's last sweep read,
	// Followers the follows its edge has open and Books its activity
	// books, as its reflection gives them (domain.NodeReflection); absent
	// where it reflects none.
	Backlog   *domain.NodeBacklog   `json:"backlog,omitempty"`
	Followers *domain.NodeFollowers `json:"followers,omitempty"`
	Books     *domain.NodeBooks     `json:"books,omitempty"`
	// Typecheck is whether the node's own builds can be type-checked
	// (domain.NodeTypecheck: its own tsc, beside the SDK and on its PATH;
	// an app built in its project may find one of its own); absent where it
	// reflects none.
	Typecheck *domain.NodeTypecheck `json:"typecheck,omitempty"`
	// SDKTypes is whether the node's binary embeds the SDK's declarations
	// (domain.NodeReflection.SDKTypes); absent where it reflects none.
	SDKTypes *bool `json:"sdk_types,omitempty"`
}

// EnvStore is one store as the freshest node that probes it reports it,
// with the bytes a node measured of it.
type EnvStore struct {
	Kind      string    `json:"kind"`
	Backend   string    `json:"backend"`
	Address   string    `json:"address,omitempty"` // host and database, never a credential
	Reachable bool      `json:"reachable"`
	Since     time.Time `json:"since"`
	Bytes     *int64    `json:"bytes,omitempty"`
}

// EnvPlacementStore is the kernel store a placement's sessions are in, as
// the nodes holding them name theirs.
type EnvPlacementStore struct {
	Backend string `json:"backend"`
	Address string `json:"address,omitempty"`
}

// EnvPlacement is a placement the nodes' residents' sessions are in: how
// many sessions, the apps, the nodes ("" is the default placement).
type EnvPlacement struct {
	Name     string   `json:"name"`
	Sessions int      `json:"sessions"`
	Apps     []string `json:"apps"`
	Nodes    []string `json:"nodes"`
	// Placer is the placer of the nodes holding it, Store the kernel
	// store they run on (the freshest node's).
	Placer string             `json:"placer,omitempty"`
	Store  *EnvPlacementStore `json:"store,omitempty"`
}

// EnvNodeEvent is one node's runtime event, tagged by node.
type EnvNodeEvent struct {
	ID     string            `json:"id"`
	At     time.Time         `json:"at"`
	Node   string            `json:"node"`
	Kind   string            `json:"kind"`
	Fields map[string]string `json:"fields"`
}

// EnvNodes is views/nodes.
type EnvNodes struct {
	AsOf       time.Time      `json:"as_of"`
	Head       EnvListHead    `json:"head"`
	Nodes      []EnvNodesRow  `json:"nodes"`
	Stores     []EnvStore     `json:"stores"`
	Placements []EnvPlacement `json:"placements"`
	Events     []EnvNodeEvent `json:"events"`
}

// storageStore is the store a storage gauge measures.
var storageStore = map[string]string{telemetry.StorageDatabase: domain.StoreCoordination, telemetry.StorageBlobs: domain.StoreArtifact}

// NodesList runs views/nodes.
func (u EnvViews) NodesList(ctx context.Context, q EnvNodesQuery) (EnvNodes, error) {
	if q.EventsLimit < 0 || q.EventsLimit > MaxNodeEventsLimit {
		return EnvNodes{}, domain.Invalid("events_limit out of range", domain.FieldDetail("events_limit", "range", "0..1000"))
	}
	if q.EventsLimit == 0 {
		q.EventsLimit = DefaultNodeViewEvents
	}
	now := u.Clock.Now()
	out := EnvNodes{AsOf: now, Nodes: []EnvNodesRow{}, Stores: []EnvStore{}, Placements: []EnvPlacement{}, Events: []EnvNodeEvent{}}
	if u.Nodes == nil {
		return out, nil
	}
	nodes, err := u.Nodes(ctx)
	if err != nil {
		return EnvNodes{}, err
	}
	var series map[string]*NodeProcessSeries
	if u.Series != nil {
		ids := make([]string, 0, len(nodes))
		for _, n := range nodes {
			ids = append(ids, n.ID)
		}
		if series, err = nodeProcessSeries(ctx, u.Series, now, ids); err != nil {
			return EnvNodes{}, err
		}
	}
	h := envHead(nodes)
	out.Head = EnvListHead{Name: u.Name, Version: h.Version, Health: h.Health}
	stores := map[string]*EnvStore{}
	seenAt := map[string]time.Time{}
	type place struct {
		sessions map[string]bool
		apps     map[string]bool
		nodes    map[string]bool
		placer   string
		store    *EnvPlacementStore
		seen     time.Time
	}
	places := map[string]*place{}
	for _, n := range nodes {
		row := EnvNodesRow{ID: n.ID, State: "up", Version: n.Version, Hostname: n.Hostname, Placer: n.Placer, StartedAt: n.StartedAt, Seen: n.Seen, Claims: n.Claims, Sessions: n.Sessions,
			Placements: []string{}, Storage: n.Storage, Stores: n.Stores, Warnings: n.Warnings, Circuits: n.Circuits, Backlog: n.Backlog, Followers: n.Followers, Books: n.Books,
			Typecheck: n.Typecheck, SDKTypes: n.SDKTypes}
		if n.Stale {
			row.State = "stale"
		}
		if row.Storage == nil {
			row.Storage = []NodeStorage{}
		}
		if row.Stores == nil {
			row.Stores = []domain.NodeStore{}
		}
		if row.Warnings == nil {
			row.Warnings = []domain.NodeWarning{}
		}
		if row.Circuits == nil {
			row.Circuits = []domain.NodeCircuit{}
		}
		mine := map[string]bool{}
		for _, r := range n.Residents {
			switch r.State {
			case domain.ResidentTurn:
				row.Residents.Turn++
			case domain.ResidentHeld:
				row.Residents.Held++
			default:
				row.Residents.Idle++
			}
			pl := domain.PlacementOf(r.SessionID)
			mine[pl] = true
			if n.Stale {
				// what it last reported, not where sessions run now: the
				// placements are the live nodes', as the stores are
				continue
			}
			p := places[pl]
			if p == nil {
				p = &place{sessions: map[string]bool{}, apps: map[string]bool{}, nodes: map[string]bool{}}
				places[pl] = p
			}
			p.sessions[r.SessionID], p.nodes[n.ID] = true, true
			if p.store == nil || n.Seen.After(p.seen) {
				p.placer, p.seen, p.store = n.Placer, n.Seen, nil
				for _, st := range n.Stores {
					if st.Kind == domain.StoreCoordination {
						p.store = &EnvPlacementStore{Backend: st.Backend, Address: st.Address}
					}
				}
			}
			if app, _, _, err := domain.ParseDefinitionURN(r.DefinitionURN); err == nil && app != "" {
				p.apps[app] = true
			}
		}
		row.Placements = sortedSet(mine)
		row.Process.Series = series[n.ID]
		five := (5 * time.Minute).Seconds()
		for _, s := range telemetry.DecodeMetricSamples(n.Metrics, "5m") {
			switch s.Name {
			case telemetry.MetricProcessCPU:
				row.Process.CPU = s.Value / five
			case telemetry.MetricProcessRSS:
				row.Process.RSSBytes = int64(s.Value)
			case telemetry.MetricProcessMaxRSS:
				row.Process.MaxRSSBytes = int64(s.Value)
			case telemetry.MetricProcessHeap:
				row.Process.HeapBytes = int64(s.Value)
			case telemetry.MetricProcessGoroutines:
				row.Process.Goroutines = int(s.Value)
			case telemetry.MetricMeterSteps:
				row.StepsPerSecond += s.Value / five
			}
		}
		for _, s := range telemetry.DecodeMetricSamples(n.Metrics, "1h") {
			if s.Name == telemetry.MetricRuntimeLeaseLost && s.Kind == telemetry.MetricCounter {
				row.LeasesLost1h += int64(s.Value)
			}
		}
		out.Nodes = append(out.Nodes, row)
		if n.Stale {
			continue
		}
		for _, st := range n.Stores {
			if _, ok := stores[st.Kind]; ok && !n.Seen.After(seenAt[st.Kind]) {
				continue
			}
			stores[st.Kind] = &EnvStore{Kind: st.Kind, Backend: st.Backend, Address: st.Address, Reachable: st.Reachable, Since: st.Since}
			seenAt[st.Kind] = n.Seen
		}
		for _, sg := range n.Storage {
			kind := storageStore[sg.Kind]
			if s, ok := stores[kind]; ok && sg.Bytes > 0 {
				b := sg.Bytes
				s.Bytes = &b
			}
		}
	}
	for _, kind := range []string{domain.StoreCoordination, domain.StoreEphemeral, domain.StoreArtifact} {
		if s, ok := stores[kind]; ok {
			out.Stores = append(out.Stores, *s)
		}
	}
	for name, p := range places {
		out.Placements = append(out.Placements, EnvPlacement{Name: name, Sessions: len(p.sessions), Apps: sortedSet(p.apps), Nodes: sortedSet(p.nodes), Placer: p.placer, Store: p.store})
	}
	sort.Slice(out.Placements, func(i, j int) bool { return out.Placements[i].Name < out.Placements[j].Name })
	if u.Events != nil {
		for _, n := range nodes {
			res, err := u.Events(ctx, ReadNodeEventsQuery{Node: n.ID, Limit: q.EventsLimit})
			if err != nil {
				return EnvNodes{}, err
			}
			for _, e := range res.Events {
				f := e.Fields
				if f == nil {
					f = map[string]string{}
				}
				out.Events = append(out.Events, EnvNodeEvent{ID: e.ID.String(), At: e.At, Node: n.ID, Kind: e.Kind, Fields: f})
			}
		}
		sort.SliceStable(out.Events, func(i, j int) bool { return out.Events[i].At.After(out.Events[j].At) })
		if len(out.Events) > q.EventsLimit {
			out.Events = out.Events[:q.EventsLimit]
		}
	}
	return out, nil
}
