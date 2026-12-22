package runtime

import (
	"context"
	"log/slog"
	"maps"
	"strconv"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// knobs holds the node's view of the registered knobs (domain.TunableKeys):
// the boot value of every key, and the fleet's canonical values for the
// live ones as of the last refresh. Reads never touch the store: the
// reflect loop refreshes the fleet values every ReflectInterval.
type knobs struct {
	reg  domain.TunableRegistry
	boot map[string]string

	mu    sync.RWMutex
	fleet map[string]string // live keys only, canonical, validated
}

// newKnobs takes the boot value of every key the node owns from cfg (after
// New's defaults), the rest from cfg.Knobs, and the registry's default for
// anything still missing.
func newKnobs(cfg Config) knobs {
	reg := domain.TunableKeys()
	boot := map[string]string{
		domain.TunableIdleHibernate:   cfg.IdleHibernate.String(),
		domain.TunableMaxResidents:    strconv.Itoa(cfg.MaxResidents),
		domain.TunableStallTimeout:    cfg.StallTimeout.String(),
		domain.TunableMaxTurnDuration: cfg.MaxTurnDuration.String(),
		domain.TunablePollInterval:    cfg.PollInterval.String(),
		domain.TunableLeaseTTL:        cfg.LeaseTTL.String(),
		domain.TunableReflectInterval: cfg.ReflectInterval.String(),
		domain.TunableStoreWait:       cfg.StoreWait.String(),
	}
	for k, v := range cfg.Knobs {
		if _, own := boot[k]; own {
			continue
		}
		if c, err := reg.Canonical(k, v); err == nil {
			v = c
		}
		boot[k] = v
	}
	for _, t := range reg.All() {
		if _, ok := boot[t.Key]; !ok {
			boot[t.Key] = t.Default
		}
	}
	return knobs{reg: reg, boot: boot, fleet: map[string]string{}}
}

// refreshKnobs reads the fleet's settings and keeps the valid values of
// live keys. A read-only store is static (its values describe the boot)
// and a failed read keeps what the node had: neither moves a knob.
func (n *Node) refreshKnobs(ctx context.Context) {
	if n.d.Tunables == nil || !n.d.Tunables.Writable() {
		return
	}
	all, err := n.d.Tunables.All(ctx)
	if err != nil {
		n.d.Logger.WarnContext(ctx, "read fleet tunables", slog.Any("error", err))
		return
	}
	next := make(map[string]string, len(all))
	for k, v := range all {
		t, ok := n.knobs.reg.Lookup(k)
		if !ok || !t.Live {
			continue
		}
		c, err := t.Canonical(v.Value)
		if err != nil {
			n.d.Logger.WarnContext(ctx, "fleet tunable ignored", slog.String("tunable", k), slog.String("value", v.Value), slog.Any("error", err))
			continue
		}
		next[k] = c
	}
	n.knobs.mu.Lock()
	n.knobs.fleet = next
	n.knobs.mu.Unlock()
}

// Tunable is the node's effective value of a registered knob: the fleet's
// value for a live key when one is set, the boot value otherwise. An
// unknown key is "". The engine and the composition root read the knobs
// they own through it.
func (n *Node) Tunable(key string) string {
	n.knobs.mu.RLock()
	v, ok := n.knobs.fleet[key]
	n.knobs.mu.RUnlock()
	if ok {
		return v
	}
	return n.knobs.boot[key]
}

// Effective is every registered knob's effective value.
func (n *Node) Effective() map[string]string {
	out := maps.Clone(n.knobs.boot)
	n.knobs.mu.RLock()
	maps.Copy(out, n.knobs.fleet)
	n.knobs.mu.RUnlock()
	return out
}

// durationKnob reads a duration knob, falling back to def when it does not
// parse (a boot value of zero, say).
func (n *Node) durationKnob(key string, def time.Duration) time.Duration {
	d, err := time.ParseDuration(n.Tunable(key))
	if err != nil {
		return def
	}
	return d
}

func (n *Node) maxResidents() int {
	v, err := strconv.Atoi(n.Tunable(domain.TunableMaxResidents))
	if err != nil || v <= 0 {
		return n.cfg.MaxResidents
	}
	return v
}

func (n *Node) idleHibernate() time.Duration {
	return n.durationKnob(domain.TunableIdleHibernate, n.cfg.IdleHibernate)
}

// turnLimits are the watchdog's stall timeout and turn budget.
func (n *Node) turnLimits() (stall, budget time.Duration) {
	return n.durationKnob(domain.TunableStallTimeout, n.cfg.StallTimeout), n.durationKnob(domain.TunableMaxTurnDuration, n.cfg.MaxTurnDuration)
}

// storeWait is the threshold of a store_wait event (runtime.store_wait).
func (n *Node) storeWait() time.Duration {
	return n.durationKnob(domain.TunableStoreWait, n.cfg.StoreWait)
}

// eventsOn reports whether the node's event window is on (node.events).
func (n *Node) eventsOn() bool {
	return n.d.Activity != nil && n.Tunable(domain.TunableNodeEvents) != "off"
}
