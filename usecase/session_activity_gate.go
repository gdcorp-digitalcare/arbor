package usecase

import (
	"context"
	"sync/atomic"

	"github.com/loaapp/arbor/domain"
)

// AssemblyGate admits the assemblies the guard sends to the reference's walk
// (a book over the whole budget with the walk's state, kept or not,
// docs/2026-11-13-design-activity-assembler.md §8 decision 8) one at a time
// across a node's sessions: such an assembly reads and walks the session's
// whole ledger and holds all of it until it is served, so the assemblies of many sessions at once are not bounded in
// memory. The books take it as a field (ActivityBooks.Gate), built by the
// root; a test hands in one it holds shut. Enter returns when the caller
// may assemble, with the function that gives the place back, or the
// caller's done context as unavailable (retryable); Waiting is how many
// callers are queued now and Waits how many had to queue since it was made.
type AssemblyGate interface {
	Enter(ctx context.Context) (leave func(), err error)
	Waiting() int64
	Waits() int64
}

// SlotGate is an AssemblyGate with a fixed number of places.
type SlotGate struct {
	slots   chan struct{}
	waiting atomic.Int64
	waits   atomic.Int64
}

// NewAssemblyGate is a gate with n places (n of 1 or less: one).
func NewAssemblyGate(n int) *SlotGate {
	return &SlotGate{slots: make(chan struct{}, max(n, 1))}
}

// Enter takes a place, waiting for one while none is free.
func (g *SlotGate) Enter(ctx context.Context) (func(), error) {
	select {
	case g.slots <- struct{}{}:
		return g.leave, nil
	default:
	}
	g.waiting.Add(1)
	g.waits.Add(1)
	defer g.waiting.Add(-1)
	select {
	case g.slots <- struct{}{}:
		return g.leave, nil
	case <-ctx.Done():
		return nil, domain.Unavailable("the books' assembly gate was busy", ctx.Err())
	}
}

func (g *SlotGate) leave() { <-g.slots }

// Waiting is how many callers are queued for a place now.
func (g *SlotGate) Waiting() int64 { return g.waiting.Load() }

// Waits is how many callers have had to queue since the gate was made.
func (g *SlotGate) Waits() int64 { return g.waits.Load() }
