package arbor

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/loaapp/arbor/runtime"
)

// shutdownGrace bounds how long Run waits, after the cancel, for the HTTP
// server to drain and every component to stop. Past it Run logs the names
// still running and returns anyway: a node asked to stop never hangs. It is
// waited on the root's timers (WithTimers; graceFor).
const shutdownGrace = 10 * time.Second

// graceFor is a context done when a timer of timers for d fires, or when
// cancel is called: the shutdown's grace, waited on the root's timers
// rather than the wall clock (context.WithTimeout), so a test runs it out.
func graceFor(timers runtime.TimerSource, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	fired := timers.After(d)
	go func() {
		select {
		case <-fired:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// component is one long-running part of a running node (the node's run
// loop, the HTTP server). done is closed when its run func returns; err is
// read only after that.
type component struct {
	name string
	done chan struct{}
	err  error
}

// components supervises a node's long-running parts. Each is waited on
// through its own done channel, never through a shared result channel: a
// shared channel lets one reader take a result another wait then blocks on
// forever (the hang where the node stopped before Run started waiting).
type components struct {
	list      []*component
	firstDone chan struct{}
	firstOnce sync.Once
}

func newComponents() *components {
	return &components{firstDone: make(chan struct{})}
}

// start runs fn on its own goroutine under name. Call it only from the
// goroutine that later calls wait and err.
func (cs *components) start(name string, fn func() error) {
	c := &component{name: name, done: make(chan struct{})}
	cs.list = append(cs.list, c)
	go func() {
		c.err = fn()
		close(c.done)
		cs.firstOnce.Do(func() { close(cs.firstDone) })
	}()
}

// first is closed once any component has ended, for whatever reason.
func (cs *components) first() <-chan struct{} { return cs.firstDone }

// wait blocks until every component has stopped or grace is closed, and
// returns the names of those still running (none on a clean stop).
func (cs *components) wait(grace <-chan struct{}) []string {
	expired := false
	var stuck []string
	for _, c := range cs.list {
		if !expired {
			select {
			case <-c.done:
				continue
			case <-grace:
				expired = true
			}
		}
		select {
		case <-c.done:
		default:
			stuck = append(stuck, c.name)
		}
	}
	return stuck
}

// err joins the errors of the components that have stopped.
func (cs *components) err() error {
	var errs []error
	for _, c := range cs.list {
		select {
		case <-c.done:
			errs = append(errs, c.err)
		default:
		}
	}
	return errors.Join(errs...)
}
