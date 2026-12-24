package daemontest

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// timers are the timers a call waits on, in the test's hands: a timer fires
// when the test fires it, so a bound passes when the test says and nothing
// sleeps. A timer a held call arms is named for the call and what it waits on
// ("shell p3 bound", "process_wait p3 exit progress"); one of the engine's own
// has only its length.
type timers struct {
	mu    sync.Mutex
	asked []asked
	// changed is closed, and made again, each time a timer is armed or the
	// timers are closed: what a wait for one blocks on.
	changed chan struct{}
	closed  bool
	// seq numbers the timers as they are armed; floor is the number below
	// which a timer is one an earlier call left behind, and is not fired.
	seq, floor int
}

type asked struct {
	name string
	d    time.Duration
	ch   chan time.Time
	seq  int
}

// MarkTimers says the timers armed so far are behind the test: the next Fire
// is of one armed from here on. A call that ended leaves its bound armed, and
// a test that makes another call marks first.
func (d *Daemon) MarkTimers() {
	d.timers.mu.Lock()
	d.timers.floor = d.timers.seq
	d.timers.mu.Unlock()
}

func newTimers() *timers { return &timers{changed: make(chan struct{})} }

func (ts *timers) arm(name string, d time.Duration) <-chan time.Time {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.closed {
		// nothing waits on a timer once the stand-in is closed: the request's
		// own context ends what it was doing
		return nil
	}
	ch := make(chan time.Time, 1)
	ts.seq++
	ts.asked = append(ts.asked, asked{name: name, d: d, ch: ch, seq: ts.seq})
	close(ts.changed)
	ts.changed = make(chan struct{})
	return ch
}

// close fires every timer armed and refuses to arm another, so that a call
// that waits on one ends.
func (ts *timers) close() {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.closed = true
	for _, a := range ts.asked {
		a.ch <- time.Time{}
	}
	ts.asked = nil
	close(ts.changed)
	ts.changed = make(chan struct{})
}

func (ts *timers) timer(name string, d time.Duration) <-chan time.Time { return ts.arm(name, d) }
func (ts *timers) after(d time.Duration) <-chan time.Time              { return ts.arm("", d) }

// Armed lists the timers armed and not fired, by name and length.
func (d *Daemon) Armed() []string {
	d.timers.mu.Lock()
	defer d.timers.mu.Unlock()
	var out []string
	for _, a := range d.timers.asked {
		out = append(out, fmt.Sprintf("%s (%s)", a.name, a.d))
	}
	return out
}

// Fire fires the timer of that name, the oldest one armed and not fired, once
// it is armed: it waits for the call that arms it, and fails the test if none
// does in twenty seconds, a guard against a hang and not a wait. A held call
// then answers with what is true.
func (d *Daemon) Fire(t testing.TB, name string) {
	t.Helper()
	d.timers.fireWhere(t, "named "+name, func(a asked) bool { return a.name == name })
}

// FireContaining fires the oldest timer armed and not fired whose name has
// part in it ("bound": the call bound of whatever call waits), and answers
// its name.
func (d *Daemon) FireContaining(t testing.TB, part string) string {
	t.Helper()
	var name string
	d.timers.fireWhere(t, "with "+part+" in its name", func(a asked) bool {
		if a.name != "" && strings.Contains(a.name, part) {
			name = a.name
			return true
		}
		return false
	})
	return name
}

func (ts *timers) fireWhere(t testing.TB, what string, is func(asked) bool) {
	t.Helper()
	guard := time.After(20 * time.Second)
	for {
		ts.mu.Lock()
		for i, a := range ts.asked {
			if is(a) && a.seq > ts.floor {
				ts.asked = append(ts.asked[:i], ts.asked[i+1:]...)
				ts.mu.Unlock()
				a.ch <- time.Time{}
				return
			}
		}
		var have []string
		for _, a := range ts.asked {
			have = append(have, fmt.Sprintf("%q (%s)", a.name, a.d))
		}
		changed := ts.changed
		ts.mu.Unlock()
		select {
		case <-changed:
		case <-guard:
			t.Fatalf("daemontest: no timer %s was armed; armed and not fired: %v", what, have)
		}
	}
}
