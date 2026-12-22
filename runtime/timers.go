package runtime

import (
	"slices"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// TimerSource is where the node gets its waits (debounce linger, idle
// hibernation, poll and renewal ticks). Production uses the wall clock; tests
// use FakeTimers driven by an explicit clock so nothing ever sleeps.
type TimerSource interface {
	After(d time.Duration) <-chan time.Time
}

// StoppableTimers is a TimerSource whose timers can be taken back: a
// deadline that was not needed (the renewal's, renewDeadline) leaves
// nothing armed. RealTimers and FakeTimers are; a source that is not has
// its timers left to fire unread.
type StoppableTimers interface {
	TimerSource
	// Timer arms a timer as After does; stop takes it back if it has not
	// fired.
	Timer(d time.Duration) (c <-chan time.Time, stop func())
}

// timer arms a timer of d on the node's timers that the caller can take
// back (StoppableTimers), or one left to fire unread.
func (n *Node) timer(d time.Duration) (<-chan time.Time, func()) {
	if s, ok := n.d.Timers.(StoppableTimers); ok {
		return s.Timer(d)
	}
	return n.d.Timers.After(d), func() {}
}

type realTimers struct{}

func (realTimers) After(d time.Duration) <-chan time.Time { return time.After(d) }

func (realTimers) Timer(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTimer(d)
	return t.C, func() { t.Stop() }
}

// RealTimers returns a TimerSource over time.After.
func RealTimers() TimerSource { return realTimers{} }

// FakeTimers is a controllable TimerSource. After records a deadline against
// the injected clock; Fire delivers every timer whose deadline has passed.
// A non-positive duration fires immediately.
type FakeTimers struct {
	mu      sync.Mutex
	clock   domain.Clock
	pending []fakeTimer
	armed   chan struct{} // closed when the next timer is armed; nil while nobody waits
}

type fakeTimer struct {
	at time.Time
	ch chan time.Time
	// deadline: armed by Timer, which its caller takes back; Pending and
	// Await leave it out
	deadline bool
}

// NewFakeTimers returns a FakeTimers reading deadlines from clock.
func NewFakeTimers(clock domain.Clock) *FakeTimers { return &FakeTimers{clock: clock} }

func (f *FakeTimers) After(d time.Duration) <-chan time.Time {
	ch, _ := f.arm(d, false)
	return ch
}

// Timer is After with a stop that takes the timer back from the pending
// ones if it has not fired: a deadline (the renewal's), which Fire fires
// like any timer and Pending and Await leave out, since it is gone again
// once the call it bounds returns and no loop re-arms it.
func (f *FakeTimers) Timer(d time.Duration) (<-chan time.Time, func()) { return f.arm(d, true) }

func (f *FakeTimers) arm(d time.Duration, deadline bool) (<-chan time.Time, func()) {
	ch := make(chan time.Time, 1)
	now := f.clock.Now()
	if d <= 0 {
		ch <- now
		return ch, func() {}
	}
	f.mu.Lock()
	f.pending = append(f.pending, fakeTimer{at: now.Add(d), ch: ch, deadline: deadline})
	if f.armed != nil {
		close(f.armed)
		f.armed = nil
	}
	f.mu.Unlock()
	return ch, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for i, t := range f.pending {
			if t.ch == ch {
				f.pending = append(f.pending[:i], f.pending[i+1:]...)
				return
			}
		}
	}
}

// Await blocks until at least n timers are armed (deadlines left out, as
// Pending does), or the wall-clock wait
// runs out, and says which. A timer's deadline is read from the clock when
// it is armed, so a test that advances the clock for a timer some goroutine
// is about to arm waits for it here first: advanced before the arming, the
// deadline would lie a whole interval past the one Fire that follows.
func (f *FakeTimers) Await(n int, within time.Duration) bool {
	deadline := time.After(within)
	for {
		f.mu.Lock()
		if f.lasting() >= n {
			f.mu.Unlock()
			return true
		}
		if f.armed == nil {
			f.armed = make(chan struct{})
		}
		armed := f.armed
		f.mu.Unlock()
		select {
		case <-armed:
		case <-deadline:
			return false
		}
	}
}

// Fire delivers every pending timer whose deadline is at or before the
// clock's now and returns how many fired.
func (f *FakeTimers) Fire() int { return len(f.FireChans()) }

// FireChans is Fire that says which timers it delivered: their channels,
// deadlines included.
func (f *FakeTimers) FireChans() []<-chan time.Time { return f.fire(nil) }

// FireOnly delivers the due timers among chs alone and returns how many
// fired; any other due timer stays pending.
func (f *FakeTimers) FireOnly(chs ...<-chan time.Time) int {
	if len(chs) == 0 {
		return 0
	}
	return len(f.fire(chs))
}

// FireOnlyChans is FireOnly that says which channels it delivered.
func (f *FakeTimers) FireOnlyChans(chs ...<-chan time.Time) []<-chan time.Time {
	if len(chs) == 0 {
		return nil
	}
	return f.fire(chs)
}

func (f *FakeTimers) fire(only []<-chan time.Time) []<-chan time.Time {
	now := f.clock.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	keep := f.pending[:0]
	var fired []<-chan time.Time
	for _, t := range f.pending {
		if t.at.After(now) || (only != nil && !slices.Contains(only, (<-chan time.Time)(t.ch))) {
			keep = append(keep, t)
			continue
		}
		t.ch <- now
		fired = append(fired, t.ch)
	}
	f.pending = keep
	return fired
}

// Pending returns the number of armed timers, the deadlines (Timer) left
// out.
func (f *FakeTimers) Pending() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lasting()
}

// lasting is how many pending timers are not deadlines; the caller holds
// f.mu.
func (f *FakeTimers) lasting() int {
	n := 0
	for _, t := range f.pending {
		if !t.deadline {
			n++
		}
	}
	return n
}
