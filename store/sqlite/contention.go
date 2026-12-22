package sqlite

import (
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// What the store's own queue costs its callers (docs/read-write.md §3.1,
// §8): every method runs under one mutex (Store.mu) and then on one
// connection, so a call's time is a wait for the mutex, a wait for the
// connection and its work. run records the three per call and the store
// keeps them per method, with who holds the mutex now and how many calls
// wait for it, under a lock of their own (calls.mu, never Store.mu), so a
// reader of them never queues behind the store. Contention is that read;
// LongWaitsAfter the calls whose wait for the mutex reached a floor.
//
// The durations are differences of the injected clock's readings (Open's
// WithClock), never the wall clock's: without a clock every duration is
// zero, and under a test's fixed clock they read zero too, so nothing
// should assert on them without advancing the clock while a call waits or
// works.

// Option adjusts a store Open (or OpenBeside) makes.
type Option func(*options)

type options struct {
	clock    domain.Clock
	longWait time.Duration
}

// WithClock is the clock the store measures its calls by. Without it the
// store still counts its calls and names its holder, and every duration it
// reports is zero.
func WithClock(c domain.Clock) Option { return func(o *options) { o.clock = c } }

// WithLongWait is the floor of a long wait: a call whose wait for the
// store's mutex is at least d is kept in the bounded list LongWaitsAfter
// reads. Zero (the default) keeps none; SetLongWait moves it later.
func WithLongWait(d time.Duration) Option { return func(o *options) { o.longWait = d } }

// MaxLongWaits is how many long waits the store keeps: the last ones.
const MaxLongWaits = 16

// Contention is the store's queue as one read sees it.
type Contention struct {
	// Timed is whether the store measures durations (Open was given a
	// clock); without one every duration below is zero.
	Timed bool `json:"timed"`
	// Holder is the call holding the store's mutex now; nil when it is free.
	Holder *Holder `json:"holder,omitempty"`
	// Waiters is how many calls wait for the mutex now.
	Waiters int `json:"waiters"`
	// Methods is every method called since the store opened, by name.
	Methods []MethodCalls `json:"methods"`
	// Pool is database/sql's account of the one connection (DB.Stats),
	// which counts the planes' and the modules' use of the handle (DB) too:
	// they take the connection without the mutex.
	Pool PoolStats `json:"pool"`
}

// Holder is the call that holds the store's mutex: its method, since when
// by the store's clock, and how long it had held at the moment of the read,
// by the same clock (Held: the read's now less Since, taken inside the
// store, so a reader never subtracts across two clocks); both zero without
// a clock.
type Holder struct {
	Method string        `json:"method"`
	Since  time.Time     `json:"since,omitzero"`
	Held   time.Duration `json:"held_ns"`
}

// MethodCalls is one method's calls since the store opened: how many, and
// for each of the three durations the sum and the largest one call had.
type MethodCalls struct {
	Method       string        `json:"method"`
	Calls        int64         `json:"calls"`
	MutexWait    time.Duration `json:"mutex_wait_ns"`
	ConnWait     time.Duration `json:"connection_wait_ns"`
	Work         time.Duration `json:"work_ns"`
	MaxMutexWait time.Duration `json:"max_mutex_wait_ns"`
	MaxConnWait  time.Duration `json:"max_connection_wait_ns"`
	MaxWork      time.Duration `json:"max_work_ns"`
}

// PoolStats is the part of database/sql's DBStats the store reports.
type PoolStats struct {
	MaxOpenConnections int           `json:"max_open_connections"`
	OpenConnections    int           `json:"open_connections"`
	InUse              int           `json:"in_use"`
	Idle               int           `json:"idle"`
	WaitCount          int64         `json:"wait_count"`
	WaitDuration       time.Duration `json:"wait_duration_ns"`
}

// LongWait is one call whose wait for the store's mutex reached the floor
// (WithLongWait): its method, when it began to wait and how long it waited,
// and the call that held the mutex when it began, with how long that one
// had held it by then ("" and zero when the mutex was free then). Seq
// numbers the long waits from 1 in the order they were kept.
type LongWait struct {
	Seq    uint64        `json:"seq"`
	Method string        `json:"method"`
	At     time.Time     `json:"at"`
	Waited time.Duration `json:"waited_ns"`
	Holder string        `json:"holder,omitempty"`
	Held   time.Duration `json:"held_ns"`
}

// calls is what run records, under its own lock.
type calls struct {
	clock domain.Clock // nil: nothing timed; set at Open, never changed

	mu      sync.Mutex
	floor   time.Duration
	holder  string // the method holding Store.mu, "" when free
	since   time.Time
	waiters int
	methods map[string]*MethodCalls
	long    []LongWait // the last MaxLongWaits, oldest first
	seq     uint64
}

// call is one run's readings of the clock: before it asked for the mutex
// (asked), once it had it (got), once BeginTx returned (began), and the
// holder when it asked.
type call struct {
	method      string
	asked, got  time.Time
	began       time.Time
	holder      string
	holderSince time.Time
}

func (c *calls) now() time.Time {
	if c.clock == nil {
		return time.Time{}
	}
	return c.clock.Now()
}

// waiting is read just before the call asks for the mutex: it counts the
// call among the waiters and notes who holds the mutex now.
func (c *calls) waiting(method string) call {
	k := call{method: method, asked: c.now()}
	c.mu.Lock()
	c.waiters++
	k.holder, k.holderSince = c.holder, c.since
	c.mu.Unlock()
	return k
}

// acquired is read just after the call took the mutex: it is the holder
// now, no longer a waiter, and its wait is kept when it reached the floor.
func (c *calls) acquired(k *call) {
	k.got = c.now()
	k.began = k.got // a call that never begins its transaction waited for no connection
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waiters--
	c.holder, c.since = k.method, k.got
	waited := k.got.Sub(k.asked)
	if c.clock == nil || c.floor <= 0 || waited < c.floor {
		return
	}
	c.seq++
	w := LongWait{Seq: c.seq, Method: k.method, At: k.asked, Waited: waited, Holder: k.holder}
	if k.holder != "" {
		w.Held = k.asked.Sub(k.holderSince)
	}
	if len(c.long) == MaxLongWaits {
		c.long = append(c.long[:0], c.long[1:]...)
	}
	c.long = append(c.long, w)
}

// begun is read just after BeginTx returned.
func (c *calls) begun(k *call) { k.began = c.now() }

// releasing is read just before the call releases the mutex: its three
// durations are added to its method's, and the mutex is free.
func (c *calls) releasing(k *call) {
	end := c.now()
	mutex, conn, work := k.got.Sub(k.asked), k.began.Sub(k.got), end.Sub(k.began)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.holder, c.since = "", time.Time{}
	if c.methods == nil {
		c.methods = map[string]*MethodCalls{}
	}
	m := c.methods[k.method]
	if m == nil {
		m = &MethodCalls{Method: k.method}
		c.methods[k.method] = m
	}
	m.Calls++
	m.MutexWait += mutex
	m.ConnWait += conn
	m.Work += work
	m.MaxMutexWait = max(m.MaxMutexWait, mutex)
	m.MaxConnWait = max(m.MaxConnWait, conn)
	m.MaxWork = max(m.MaxWork, work)
}

// Contention is the store's queue now: the holder, the waiters, every
// method's calls and the pool's statistics. It takes the counters' own
// lock, never the store's mutex, so it answers while a call holds the
// store, however long.
func (s *Store) Contention() Contention {
	c := &s.calls
	now := c.now()
	c.mu.Lock()
	out := Contention{Timed: c.clock != nil, Waiters: c.waiters, Methods: make([]MethodCalls, 0, len(c.methods))}
	if c.holder != "" {
		out.Holder = &Holder{Method: c.holder, Since: c.since}
		if c.clock != nil && now.After(c.since) {
			out.Holder.Held = now.Sub(c.since)
		}
	}
	for _, m := range c.methods {
		out.Methods = append(out.Methods, *m)
	}
	c.mu.Unlock()
	sort.Slice(out.Methods, func(i, j int) bool { return out.Methods[i].Method < out.Methods[j].Method })
	st := s.db.Stats()
	out.Pool = PoolStats{MaxOpenConnections: st.MaxOpenConnections, OpenConnections: st.OpenConnections, InUse: st.InUse, Idle: st.Idle,
		WaitCount: st.WaitCount, WaitDuration: st.WaitDuration}
	return out
}

// LongWaitsAfter is the long waits kept whose Seq is after seq, oldest
// first: a reader passes the last Seq it read and takes what came since.
func (s *Store) LongWaitsAfter(seq uint64) []LongWait {
	c := &s.calls
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []LongWait
	for _, w := range c.long {
		if w.Seq > seq {
			out = append(out, w)
		}
	}
	return out
}

// SetLongWait moves the floor of a long wait (WithLongWait) for the calls
// from now on: a node's tunable is live, and the store is opened before
// the node reads it.
func (s *Store) SetLongWait(d time.Duration) {
	s.calls.mu.Lock()
	s.calls.floor = d
	s.calls.mu.Unlock()
}
