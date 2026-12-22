// Package breaker is the circuit breaker seam of the model gateway
// (model.md §17.4): one breaker per endpoint and model, asked before a call
// and told how it went. Local keeps its state in this process, over a
// vendored copy of sony/gobreaker; a fleet-shared implementation that also
// publishes opens through the ephemeral store is the same interface.
package breaker

import (
	"errors"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/third_party/gobreaker"
)

// State is what a breaker says about an endpoint.
type State string

const (
	Closed    State = "closed"    // calls go through
	Open      State = "open"      // the endpoint is failing: calls are refused
	HalfOpen  State = "half_open" // a few probe calls go through to see whether it recovered
	Throttled State = "throttled" // the endpoint asked to be left alone for a while: refused, not failing
)

// Outcome is how a permitted call went.
type Outcome int

const (
	Success Outcome = iota
	Failure         // the endpoint's failure: a timeout, a connection error, a 5xx, a rate limit with no retry-after
	Ignored         // not the endpoint's doing: a bad request, a cancelled call
)

// Permit reports the outcome of the call it was issued for. Only the first
// report counts.
type Permit func(Outcome)

// Breaker decides whether an endpoint may be called.
type Breaker interface {
	// Allow asks to call key. When ok, report the outcome through the
	// permit; state is Closed or HalfOpen. When not, state says why.
	Allow(key string) (done Permit, state State, ok bool)
	// Throttle leaves key alone for d: a rate limit that said when to come
	// back. It counts nothing against the endpoint.
	Throttle(key string, d time.Duration)
	// State is what the breaker would say about key now.
	State(key string) State
}

// Config tunes a breaker. Zero fields take Defaults.
type Config struct {
	Window              time.Duration // how far back outcomes count
	ConsecutiveFailures int           // this many in a row open the breaker
	MinRequests         int           // a failure rate is judged over at least this many calls in the window
	FailureRate         float64       // at or above this rate the breaker opens
	OpenFor             time.Duration // the first open period; it doubles each time a probe fails
	MaxOpenFor          time.Duration // and never exceeds this
	Probes              int           // calls let through while half-open; all must succeed to close
	Clock               domain.Clock
	// OnChange is called when a key's state changes. Transitions are
	// metrics and logs, never ledger events: the ledger sees only what a
	// session experienced.
	OnChange func(key string, from, to State)
}

// Defaults are the settings of model.md §17.4.
func Defaults() Config {
	return Config{
		Window: 30 * time.Second, ConsecutiveFailures: 5, MinRequests: 10, FailureRate: 0.5,
		OpenFor: 10 * time.Second, MaxOpenFor: 5 * time.Minute, Probes: 2,
	}
}

func (c Config) withDefaults() Config {
	d := Defaults()
	if c.Window <= 0 {
		c.Window = d.Window
	}
	if c.ConsecutiveFailures <= 0 {
		c.ConsecutiveFailures = d.ConsecutiveFailures
	}
	if c.MinRequests <= 0 {
		c.MinRequests = d.MinRequests
	}
	if c.FailureRate <= 0 {
		c.FailureRate = d.FailureRate
	}
	if c.OpenFor <= 0 {
		c.OpenFor = d.OpenFor
	}
	if c.MaxOpenFor <= 0 {
		c.MaxOpenFor = d.MaxOpenFor
	}
	if c.MaxOpenFor < c.OpenFor {
		c.MaxOpenFor = c.OpenFor
	}
	if c.Probes <= 0 {
		c.Probes = d.Probes
	}
	return c
}

// buckets is how finely the window rolls.
const buckets = 6

var (
	errFailure = errors.New("failure")
	errIgnored = errors.New("ignored")
)

// Local is a Breaker whose state lives in this process.
type Local struct {
	cfg Config

	mu      sync.Mutex
	entries map[string]*entry
}

type entry struct {
	cb             *gobreaker.TwoStepCircuitBreaker[struct{}]
	throttledUntil time.Time
}

var _ Breaker = (*Local)(nil)

// NewLocal builds a node-local breaker. Config.Clock is required.
func NewLocal(cfg Config) *Local {
	return &Local{cfg: cfg.withDefaults(), entries: map[string]*entry{}}
}

func (l *Local) now() time.Time { return l.cfg.Clock.Now() }

// entryOf returns key's entry, creating it. The caller holds the lock.
func (l *Local) entryOf(key string) *entry {
	if e, ok := l.entries[key]; ok {
		return e
	}
	cfg := l.cfg
	e := &entry{}
	e.cb = gobreaker.NewTwoStepCircuitBreaker[struct{}](gobreaker.Settings{
		Name:         key,
		MaxRequests:  uint32(cfg.Probes),
		Interval:     cfg.Window,
		BucketPeriod: cfg.Window / buckets,
		Timeout:      cfg.OpenFor,
		Now:          l.now,
		OpenTimeout: func(opens uint32) time.Duration {
			d := cfg.OpenFor
			for i := uint32(1); i < opens && d < cfg.MaxOpenFor; i++ {
				d *= 2
			}
			return min(d, cfg.MaxOpenFor)
		},
		ReadyToTrip: func(c gobreaker.Counts) bool {
			if int(c.ConsecutiveFailures) >= cfg.ConsecutiveFailures {
				return true
			}
			judged := c.TotalSuccesses + c.TotalFailures
			return int(judged) >= cfg.MinRequests && float64(c.TotalFailures)/float64(judged) >= cfg.FailureRate
		},
		IsSuccessful: func(err error) bool { return err == nil },
		IsExcluded:   func(err error) bool { return errors.Is(err, errIgnored) },
		OnStateChange: func(_ string, from, to gobreaker.State) {
			// Called under the gobreaker's own lock, from a call this
			// package made while holding l.mu: report without locking.
			if e.throttled(l.now()) && to != gobreaker.StateOpen {
				return // the throttle is what callers see
			}
			l.changed(key, stateOf(from), stateOf(to))
		},
	})
	l.entries[key] = e
	return e
}

func (e *entry) throttled(now time.Time) bool { return now.Before(e.throttledUntil) }

func (l *Local) changed(key string, from, to State) {
	if l.cfg.OnChange != nil && from != to {
		l.cfg.OnChange(key, from, to)
	}
}

func stateOf(s gobreaker.State) State {
	switch s {
	case gobreaker.StateOpen:
		return Open
	case gobreaker.StateHalfOpen:
		return HalfOpen
	}
	return Closed
}

// state is what callers see: open wins over a throttle, a throttle over
// the rest. The caller holds the lock.
func (l *Local) state(e *entry) State {
	s := stateOf(e.cb.State())
	if s != Open && e.throttled(l.now()) {
		return Throttled
	}
	return s
}

// Allow implements Breaker.
func (l *Local) Allow(key string) (Permit, State, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entryOf(key)
	if s := l.state(e); s == Open || s == Throttled {
		return nil, s, false
	}
	done, err := e.cb.Allow()
	if err != nil {
		return nil, l.state(e), false // half-open with every probe out
	}
	state := l.state(e)
	var once sync.Once
	return func(o Outcome) {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			switch o {
			case Success:
				done(nil)
			case Failure:
				done(errFailure)
			default:
				done(errIgnored)
			}
		})
	}, state, true
}

// Throttle implements Breaker.
func (l *Local) Throttle(key string, d time.Duration) {
	if d <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entryOf(key)
	before := l.state(e)
	if until := l.now().Add(d); until.After(e.throttledUntil) {
		e.throttledUntil = until
	}
	l.changed(key, before, l.state(e))
}

// State implements Breaker.
func (l *Local) State(key string) State {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok {
		return Closed
	}
	return l.state(e)
}
