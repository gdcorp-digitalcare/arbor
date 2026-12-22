package gateway

import (
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// admission is how much this node asks of each endpoint at once and per
// minute (model.md §17.4): a fleet that respects its endpoints' limits does
// not manufacture its own rate-limit storm.
type admission struct {
	clock domain.Clock

	mu        sync.Mutex
	endpoints map[string]*endpoint
}

type endpoint struct {
	limits domain.ModelLimits
	inUse  int
	tokens float64 // calls the rate limit has room for
	filled time.Time
	freed  chan struct{} // closed and replaced each time a slot is released
}

func newAdmission(clock domain.Clock) *admission {
	return &admission{clock: clock, endpoints: map[string]*endpoint{}}
}

// of returns key's endpoint, taking the limits of the latest policy that
// named it. The caller holds the lock.
func (a *admission) of(key string, limits *domain.ModelLimits) *endpoint {
	e, ok := a.endpoints[key]
	if !ok {
		e = &endpoint{filled: a.clock.Now(), freed: make(chan struct{})}
		a.endpoints[key] = e
		if limits != nil {
			e.tokens = float64(limits.PerMinute)
		}
	}
	if limits != nil {
		e.limits = *limits
	} else {
		e.limits = domain.ModelLimits{}
	}
	return e
}

// refill adds the calls the elapsed time has earned, up to a minute's worth.
func (e *endpoint) refill(now time.Time) {
	if e.limits.PerMinute <= 0 {
		return
	}
	earned := now.Sub(e.filled).Minutes() * float64(e.limits.PerMinute)
	e.tokens = min(e.tokens+earned, float64(e.limits.PerMinute))
	e.filled = now
}

// acquire takes a slot on the endpoint. When it cannot, free is a channel
// that closes when a slot is released, or nil when the refusal is the rate
// limit's (time will help, a released slot will not).
func (a *admission) acquire(key string, limits *domain.ModelLimits) (release func(), free <-chan struct{}, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.of(key, limits)
	e.refill(a.clock.Now())
	if e.limits.MaxConcurrent > 0 && e.inUse >= e.limits.MaxConcurrent {
		return nil, e.freed, false
	}
	if e.limits.PerMinute > 0 {
		if e.tokens < 1 {
			return nil, nil, false
		}
		e.tokens--
	}
	e.inUse++
	var once sync.Once
	return func() {
		once.Do(func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			e.inUse--
			close(e.freed)
			e.freed = make(chan struct{})
		})
	}, nil, true
}
