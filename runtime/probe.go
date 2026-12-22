package runtime

import (
	"context"
	"slices"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The node's store probe (docs/2026-11-08-design-console-views.md §3, views/attention): on
// every reflect tick the node pings each store it was handed
// (Deps.Probes) and keeps, per store, whether it answered, since when that
// has been so, how many pings failed and the last error, on the injected
// clock; the reflection carries it (NodeReflection.Stores).

// StoreProbe is one store the node pings: its kind (domain.StoreCoordination,
// domain.StoreEphemeral, domain.StoreArtifact), its backend, and the ping
// (nil error: it answered).
type StoreProbe struct {
	Kind    string
	Backend string
	Address string // where it is, never a credential (NodeStore.Address)
	Ping    func(ctx context.Context) error
}

// probeStores pings every store once and records what each said.
func (n *Node) probeStores(ctx context.Context) {
	if len(n.d.Probes) == 0 {
		return
	}
	now := n.d.Clock.Now()
	results := make([]error, len(n.d.Probes))
	for i, p := range n.d.Probes {
		pctx, cancel := context.WithTimeout(ctx, n.probeTimeout())
		results[i] = p.Ping(pctx)
		cancel()
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stores == nil {
		n.stores = make([]domain.NodeStore, len(n.d.Probes))
		for i, p := range n.d.Probes {
			n.stores[i] = domain.NodeStore{Kind: p.Kind, Backend: p.Backend, Address: p.Address}
		}
	}
	for i, err := range results {
		s := &n.stores[i]
		ok := err == nil
		if s.CheckedAt.IsZero() || s.Reachable != ok {
			s.Since = now
		}
		s.Reachable, s.CheckedAt = ok, now
		if err != nil {
			s.Errors++
			s.LastError = err.Error()
		}
	}
}

// storesShown is the stores as last probed; the caller holds n.mu.
func (n *Node) storesShown() []domain.NodeStore { return slices.Clone(n.stores) }

// probeTimeout bounds one ping: the reflect interval, at least a second.
func (n *Node) probeTimeout() time.Duration { return max(n.cfg.ReflectInterval, time.Second) }
