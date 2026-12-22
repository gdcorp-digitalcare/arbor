// Package memory holds in-memory implementations of every domain abstraction.
// They are the substrate for unit tests and for --in-memory mode, and must
// model failure modes, not just happy paths.
package memory

import (
	"fmt"
	"sync"
	"time"
)

// Clock is a controllable domain.Clock. Tests advance it explicitly.
type Clock struct {
	mu    sync.Mutex
	now   time.Time
	moved []func()
}

// NewClock starts at t.
func NewClock(t time.Time) *Clock { return &Clock{now: t} }

func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward by d.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	moved := c.moved
	c.mu.Unlock()
	for _, f := range moved {
		f()
	}
}

// Set moves the clock to t.
func (c *Clock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	moved := c.moved
	c.mu.Unlock()
	for _, f := range moved {
		f()
	}
}

// OnMove registers f to be called after every Advance and Set, outside the
// clock's lock. A real clock tells no one that time passed; whatever waits
// on a real timer for a duration it read off this clock (a resident's idle
// hold) would wait it out in real time, so a harness registers its wake here.
func (c *Clock) OnMove(f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.moved = append(c.moved[:len(c.moved):len(c.moved)], f)
}

// IDGen is a deterministic domain.IDGen producing "<prefix>-1", "<prefix>-2", ...
type IDGen struct {
	mu     sync.Mutex
	prefix string
	n      int
}

// NewIDGen returns a generator with the given prefix.
func NewIDGen(prefix string) *IDGen { return &IDGen{prefix: prefix} }

func (g *IDGen) NewID() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	return fmt.Sprintf("%s-%d", g.prefix, g.n)
}
