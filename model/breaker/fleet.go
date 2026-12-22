package breaker

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Health is where the fleet publishes what a node learned about an endpoint
// (domain.HealthKey): the slice of the ephemeral edge the breaker uses. Any
// domain.EphemeralStore satisfies it.
type Health interface {
	Set(ctx context.Context, key domain.Key, value []byte, ttl time.Duration, now time.Time) error
	Get(ctx context.Context, key domain.Key, now time.Time) ([]byte, bool, error)
	Del(ctx context.Context, key domain.Key) error
}

// Fleet is the fleet-shared Breaker (model.md §17.4): a node-local breaker
// whose opens are also published to the shared store with a TTL, and which
// reads the store at the start of a call as an advisory open. So a fleet
// converges in one call rather than each node paying a failure window, and
// the node that opened keeps probing while the others wait: its own
// half-open state is consulted before the advisory. Everything shared is
// best effort; a store failure leaves the local breaker deciding alone.
type Fleet struct {
	local  *Local
	shared Health
	clock  domain.Clock
	ttl    time.Duration
	// OnError sees a shared-store failure; nil ignores it.
	OnError func(error)
}

var _ Breaker = (*Fleet)(nil)

const advisoryOpen = "open"

// NewFleet builds a fleet-shared breaker. Config.Clock is required. An
// advisory open lives twice the local breaker's first open period: long
// enough to cover the probe that decides, short enough that a node that
// died with the circuit open cannot hold the fleet for long.
func NewFleet(cfg Config, shared Health) *Fleet {
	f := &Fleet{shared: shared, clock: cfg.Clock}
	userChange := cfg.OnChange
	cfg.OnChange = func(key string, from, to State) {
		f.publish(key, to)
		if userChange != nil {
			userChange(key, from, to)
		}
	}
	f.local = NewLocal(cfg)
	f.ttl = 2 * f.local.cfg.OpenFor
	return f
}

// publish writes an open for the fleet and clears it on close.
func (f *Fleet) publish(key string, to State) {
	ctx := context.Background()
	var err error
	switch to {
	case Open:
		err = f.shared.Set(ctx, domain.HealthKey(key), []byte(advisoryOpen), f.ttl, f.clock.Now())
	case Closed:
		err = f.shared.Del(ctx, domain.HealthKey(key))
	}
	if err != nil && f.OnError != nil {
		f.OnError(err)
	}
}

// advisory says whether another node published an open for key.
func (f *Fleet) advisory(key string) bool {
	v, ok, err := f.shared.Get(context.Background(), domain.HealthKey(key), f.clock.Now())
	if err != nil {
		if f.OnError != nil {
			f.OnError(err)
		}
		return false
	}
	return ok && string(v) == advisoryOpen
}

// Allow implements Breaker. A locally closed circuit still defers to the
// fleet's advisory; a locally half-open one probes regardless, since it is
// this node's probes that will clear the advisory for everyone.
func (f *Fleet) Allow(key string) (Permit, State, bool) {
	if f.local.State(key) == Closed && f.advisory(key) {
		return nil, Open, false
	}
	return f.local.Allow(key)
}

// Throttle implements Breaker; a rate limit is this caller's to respect.
func (f *Fleet) Throttle(key string, d time.Duration) { f.local.Throttle(key, d) }

// State implements Breaker.
func (f *Fleet) State(key string) State {
	if s := f.local.State(key); s != Closed {
		return s
	}
	if f.advisory(key) {
		return Open
	}
	return Closed
}
