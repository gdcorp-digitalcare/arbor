package arbor

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/loaapp/arbor/runtime"
)

// SystemClock is the production domain.Clock. Its instants are at the
// microsecond (atMicrosecond).
type SystemClock struct{}

func (SystemClock) Now() time.Time { return atMicrosecond(time.Now()) }

// atMicrosecond is t without its sub-microsecond part: the resolution
// Postgres keeps. An instant with nanoseconds does not survive the trip to
// that store unchanged, and not the same way on every path (a JSON row is
// rounded to the microsecond, a parameter truncated), so a message due at
// the call's own now read as due a microsecond after it and raised no work
// notice. The part is subtracted rather than truncated, which keeps the
// instant's monotonic reading: the difference of two of the clock's
// instants still does not follow a step of the wall clock.
func atMicrosecond(t time.Time) time.Time {
	return t.Add(-time.Duration(t.Nanosecond() % 1000))
}

// SystemTimers are the production timers of the model calls and the loop
// engine (backoff, attempt timeouts, the wait tool) and of the root's own
// waits (pause; WithTimers).
type SystemTimers struct{}

func (SystemTimers) After(d time.Duration) <-chan time.Time { return time.After(d) }

// UUIDGen is the production domain.IDGen.
type UUIDGen struct{}

func (UUIDGen) NewID() string { return uuid.NewString() }

// timeoutOn is script.Options.WithTimeout over the node's timers: a context
// that ends when a timer of d fires (the timer taken back when the context
// ends first), so a node built with fake timers moves a hook's, a tool's and
// a run program's deadline with them. nil timers give nil, which is
// context.WithTimeout, the wall clock.
func timeoutOn(timers runtime.TimerSource) func(context.Context, time.Duration) (context.Context, context.CancelFunc) {
	if timers == nil {
		return nil
	}
	return func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(ctx)
		var c <-chan time.Time
		stop := func() {}
		if s, ok := timers.(runtime.StoppableTimers); ok {
			c, stop = s.Timer(d)
		} else {
			c = timers.After(d)
		}
		go func() {
			defer stop()
			select {
			case <-c:
				cancel()
			case <-ctx.Done():
			}
		}()
		return ctx, cancel
	}
}
