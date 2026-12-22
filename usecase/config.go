package usecase

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// FleetNodes is the fleet view the config read compares against: every
// node's reflection, with its effective knob values (ListNodes).
type FleetNodes interface {
	Do(ctx context.Context) ([]NodeStatus, error)
}

// ConfigKey is one registered knob as the operator sees it: its spec, the
// fleet's value (Set false when the fleet leaves it to each node's boot
// configuration), every fresh node's effective value, and whether the
// fleet has drifted on it.
type ConfigKey struct {
	domain.Tunable
	Value     string
	Set       bool
	UpdatedAt time.Time
	By        string
	Nodes     map[string]string // node id -> effective value; stale nodes and nodes that did not report the key are left out
	// Drift is true when a node runs something other than the fleet's
	// value (a boot-only key waiting for a restart, a node that has not
	// refreshed yet) or, with nothing set, when the nodes disagree.
	Drift bool
}

// ConfigView is the fleet's settings: whether the store takes writes, and
// every registered key in registry order.
type ConfigView struct {
	Writable bool
	Keys     []ConfigKey
}

// ReadConfig is the operator's settings page: the registry, the fleet's
// values and what each node runs. An operator's view: the edge admits it
// by coarse scope.
type ReadConfig struct {
	Tunables domain.Tunables
	Nodes    FleetNodes
}

// Do runs the query.
func (u ReadConfig) Do(ctx context.Context) (ConfigView, error) {
	values, err := u.Tunables.All(ctx)
	if err != nil {
		return ConfigView{}, err
	}
	nodes, err := u.Nodes.Do(ctx)
	if err != nil {
		return ConfigView{}, err
	}
	reg := domain.TunableKeys()
	view := ConfigView{Writable: u.Tunables.Writable(), Keys: make([]ConfigKey, 0, len(reg.All()))}
	for _, t := range reg.All() {
		view.Keys = append(view.Keys, configKey(t, values, nodes))
	}
	return view, nil
}

// Key is one key's row.
func (u ReadConfig) Key(ctx context.Context, key string) (ConfigKey, error) {
	t, ok := domain.TunableKeys().Lookup(key)
	if !ok {
		return ConfigKey{}, domain.NotFound("tunable", key)
	}
	values, err := u.Tunables.All(ctx)
	if err != nil {
		return ConfigKey{}, err
	}
	nodes, err := u.Nodes.Do(ctx)
	if err != nil {
		return ConfigKey{}, err
	}
	return configKey(t, values, nodes), nil
}

func configKey(t domain.Tunable, values map[string]domain.TunableValue, nodes []NodeStatus) ConfigKey {
	k := ConfigKey{Tunable: t, Nodes: map[string]string{}}
	if v, ok := values[t.Key]; ok {
		k.Set, k.Value, k.UpdatedAt, k.By = true, v.Value, v.UpdatedAt, v.By
	}
	distinct := map[string]bool{}
	for _, n := range nodes {
		if n.Stale {
			continue
		}
		eff, ok := n.Config[t.Key]
		if !ok {
			continue
		}
		k.Nodes[n.ID] = eff
		distinct[eff] = true
		if k.Set && eff != canonical(t, k.Value) {
			k.Drift = true
		}
	}
	if len(distinct) > 1 {
		k.Drift = true
	}
	return k
}

// canonical is v's canonical spelling, or v when it does not validate (a
// value written by hand): it then drifts from every node, which is true.
func canonical(t domain.Tunable, v string) string {
	if c, err := t.Canonical(v); err == nil {
		return c
	}
	return v
}

// SetConfig sets one knob for the whole fleet: validated and canonicalized
// through the registry, stamped with the caller and the time. Nodes pick a
// live knob up within one reflect interval; a boot-only one shows as drift
// until they restart.
type SetConfig struct {
	Tunables domain.Tunables
	Clock    domain.Clock
	Read     ReadConfig // answers the key's row after the write
}

// Do runs the command: not_found.tunable for an unknown key, req.invalid
// (field "value") for a bad value, conflict.read_only on a static store.
func (u SetConfig) Do(ctx context.Context, key, value string) (ConfigKey, error) {
	c, err := domain.TunableKeys().Canonical(key, value)
	if err != nil {
		return ConfigKey{}, err
	}
	if !u.Tunables.Writable() {
		return ConfigKey{}, domain.ErrTunablesReadOnly()
	}
	v := domain.TunableValue{Value: c, UpdatedAt: u.Clock.Now(), By: domain.IdentityFrom(ctx).Subject}
	if err := u.Tunables.Set(ctx, key, v); err != nil {
		return ConfigKey{}, err
	}
	return u.Read.Key(ctx, key)
}

// UnsetConfig hands one knob back to each node's boot configuration.
type UnsetConfig struct {
	Tunables domain.Tunables
	Read     ReadConfig
}

// Do runs the command: not_found.tunable for an unknown key,
// conflict.read_only on a static store.
func (u UnsetConfig) Do(ctx context.Context, key string) (ConfigKey, error) {
	if _, ok := domain.TunableKeys().Lookup(key); !ok {
		return ConfigKey{}, domain.NotFound("tunable", key)
	}
	if !u.Tunables.Writable() {
		return ConfigKey{}, domain.ErrTunablesReadOnly()
	}
	if err := u.Tunables.Unset(ctx, key); err != nil {
		return ConfigKey{}, err
	}
	return u.Read.Key(ctx, key)
}
