package arbortest

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/loaapp/arbor/domain"
)

// reflectGuard bounds ReflectNow's waits: a hang guard, never a pause.
const reflectGuard = 20 * time.Second

// reflectTimers is the timer source of a test node's reflect loop alone
// (arbor.WithReflectTimers). It never fires from the wall clock: the loop's
// tick is delivered by Node.ReflectNow and by nothing else. Every arm is
// recorded, so a test can say the loop never armed on a real source.
type reflectTimers struct {
	clock domain.Clock

	mu      sync.Mutex
	current chan time.Time // the loop's armed tick; unbuffered, so a send waits for the loop to be at its select
	armed   []time.Duration

	fires atomic.Int64 // ticks ReflectNow delivered
	// passes counts the reflect passes the loop has finished writing (the
	// start's and each tick's), told by the runtime (runtime.ReflectObserver).
	passes atomic.Int64
	done   chan struct{}
}

func newReflectTimers(clock domain.Clock) *reflectTimers {
	return &reflectTimers{clock: clock, done: make(chan struct{}, 1)}
}

// After arms the loop's tick: a channel nothing fires but ReflectNow.
func (r *reflectTimers) After(d time.Duration) <-chan time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.current = make(chan time.Time)
	r.armed = append(r.armed, d)
	return r.current
}

// Reflected is the runtime telling the harness a pass's reflection write is
// over: made, refused by the store or skipped.
func (r *reflectTimers) Reflected() {
	r.passes.Add(1)
	select {
	case r.done <- struct{}{}:
	default:
	}
}

// ReflectArms are the durations the reflect loop has armed its tick for on
// this node's harness source (never a real timer): the start's and one per
// pass. A test node's loop arms nothing anywhere else.
func (n *Node) ReflectArms() []time.Duration {
	r := n.reflect
	if r == nil {
		n.T.Fatal("arbortest: this node's reflect loop is on the real tick (WithRealReflectTick)")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.armed...)
}

// ReflectPasses is how many reflect passes the node has finished (the start's
// and each ReflectNow's): the number a run of turns leaves unchanged,
// since nothing but ReflectNow ticks a test node's reflect loop.
func (n *Node) ReflectPasses() int {
	if n.reflect == nil {
		n.T.Fatal("arbortest: this node's reflect loop is on the real tick (WithRealReflectTick)")
	}
	return int(n.reflect.passes.Load())
}

// ReflectNow makes the node do one whole reflect pass, the one its tick
// does (runtime/reflect.go: the fleet's tunables read, the metrics sampled,
// the stores probed, the reflection written into the fleet hash), and
// returns when it is done. A test node's reflect loop is ticked by nothing
// else, so what a sample or a reflection changes never depends on how long
// a test took. The pass at the node's start is not owed a call: the tick's
// delivery waits for it. The pass is done when the runtime tells the
// harness's timer source (runtime.ReflectObserver), which it does whether
// the reflection's write was made or the store refused it: a failed write
// returns like any other, the reflection simply not in the fleet hash.
//
// It is one caller at a time: two at once would both take the same armed
// tick, and the second would wait out the hang guard.
func (n *Node) ReflectNow() {
	n.T.Helper()
	r := n.reflect
	if r == nil {
		n.T.Fatal("arbortest: this node's reflect loop is on the real tick (WithRealReflectTick)")
	}
	guard := time.NewTimer(reflectGuard)
	defer guard.Stop()
	r.mu.Lock()
	tick := r.current
	r.mu.Unlock()
	if tick == nil {
		n.T.Fatal("arbortest: the reflect loop has not armed its tick (the node does not run one)")
	}
	select {
	case tick <- n.Clock.Now():
	case <-guard.C:
		n.T.Fatal("arbortest: the reflect loop did not take the tick")
	}
	want := 1 + r.fires.Add(1) // the start's pass and one per tick
	for r.passes.Load() < want {
		select {
		case <-r.done:
		case <-guard.C:
			n.T.Fatalf("arbortest: the reflect pass did not finish (%d passes, want %d)", r.passes.Load(), want)
		}
	}
}
