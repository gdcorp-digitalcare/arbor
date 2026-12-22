package breaker_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/model/breaker"
	"github.com/loaapp/arbor/store/memory"
)

var t0 = time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)

type change struct {
	key      string
	from, to breaker.State
}

type harness struct {
	t       *testing.T
	clock   *memory.Clock
	b       *breaker.Local
	mu      sync.Mutex
	changes []change
}

func newHarness(t *testing.T, mod ...func(*breaker.Config)) *harness {
	h := &harness{t: t, clock: memory.NewClock(t0)}
	cfg := breaker.Config{Clock: h.clock, OnChange: func(key string, from, to breaker.State) {
		h.mu.Lock()
		h.changes = append(h.changes, change{key, from, to})
		h.mu.Unlock()
	}}
	for _, m := range mod {
		m(&cfg)
	}
	h.b = breaker.NewLocal(cfg)
	return h
}

// call asks for a permit and reports the outcome; it fails the test when
// the breaker refuses.
func (h *harness) call(key string, o breaker.Outcome) {
	h.t.Helper()
	done, state, ok := h.b.Allow(key)
	require.True(h.t, ok, "the breaker refused (%s)", state)
	done(o)
}

func (h *harness) refused(key string) breaker.State {
	h.t.Helper()
	done, state, ok := h.b.Allow(key)
	require.False(h.t, ok, "the breaker allowed the call")
	require.Nil(h.t, done)
	return state
}

func (h *harness) fail(key string, n int) {
	h.t.Helper()
	for range n {
		h.call(key, breaker.Failure)
	}
}

const k = "chat|http://x/v1|abc|m"

func TestDefaults(t *testing.T) {
	d := breaker.Defaults()
	assert.Equal(t, 30*time.Second, d.Window)
	assert.Equal(t, 5, d.ConsecutiveFailures)
	assert.Equal(t, 10, d.MinRequests)
	assert.Equal(t, 0.5, d.FailureRate)
	assert.Equal(t, 10*time.Second, d.OpenFor)
	assert.Equal(t, 5*time.Minute, d.MaxOpenFor)
	assert.Equal(t, 2, d.Probes)
}

func TestClosedAllowsAndAnUnknownKeyIsClosed(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, breaker.Closed, h.b.State("never seen"))
	h.fail(k, 4)
	assert.Equal(t, breaker.Closed, h.b.State(k), "four failures in a row are not five")
	h.call(k, breaker.Success)
	h.fail(k, 4)
	assert.Equal(t, breaker.Closed, h.b.State(k), "a success resets the run (nine calls: too few to judge a rate)")
	h.call(k, breaker.Failure)
	assert.Equal(t, breaker.Open, h.b.State(k), "the fifth in a row")
}

func TestConsecutiveFailuresOpen(t *testing.T) {
	h := newHarness(t)
	h.fail(k, 5)
	assert.Equal(t, breaker.Open, h.b.State(k))
	assert.Equal(t, breaker.Open, h.refused(k))
	assert.Equal(t, []change{{k, breaker.Closed, breaker.Open}}, h.changes)
}

// Half the calls failing, over at least ten calls in the window, opens the
// breaker even when no five fail in a row.
func TestFailureRateOpens(t *testing.T) {
	h := newHarness(t)
	for range 4 {
		h.call(k, breaker.Failure)
		h.call(k, breaker.Success)
	}
	h.call(k, breaker.Failure)
	assert.Equal(t, breaker.Closed, h.b.State(k), "nine calls are not enough to judge a rate")
	h.call(k, breaker.Failure)
	assert.Equal(t, breaker.Open, h.b.State(k), "ten calls, six failed")
}

func TestFailuresOutsideTheWindowAreForgotten(t *testing.T) {
	h := newHarness(t)
	h.fail(k, 4)
	h.clock.Advance(31 * time.Second)
	h.fail(k, 4)
	assert.Equal(t, breaker.Closed, h.b.State(k), "the first four left the window")
}

func TestIgnoredOutcomesDoNotCount(t *testing.T) {
	h := newHarness(t)
	for range 20 {
		h.call(k, breaker.Ignored) // a bad request, a cancelled call: not the endpoint's failure
	}
	h.fail(k, 4)
	assert.Equal(t, breaker.Closed, h.b.State(k))
}

// Open, then half-open after the open period: a bounded number of probes
// go through, and the breaker closes when they succeed.
func TestHalfOpenProbesThenCloses(t *testing.T) {
	h := newHarness(t)
	h.fail(k, 5)
	h.clock.Advance(10*time.Second - time.Nanosecond)
	assert.Equal(t, breaker.Open, h.refused(k), "still open")
	h.clock.Advance(2 * time.Nanosecond)

	first, state, ok := h.b.Allow(k)
	require.True(t, ok)
	assert.Equal(t, breaker.HalfOpen, state)
	second, _, ok := h.b.Allow(k)
	require.True(t, ok)
	assert.Equal(t, breaker.HalfOpen, h.refused(k), "two probes at a time, no more")

	first(breaker.Success)
	assert.Equal(t, breaker.HalfOpen, h.b.State(k), "one probe is not proof")
	second(breaker.Success)
	assert.Equal(t, breaker.Closed, h.b.State(k))
	h.call(k, breaker.Success)
	assert.Equal(t, []change{
		{k, breaker.Closed, breaker.Open}, {k, breaker.Open, breaker.HalfOpen}, {k, breaker.HalfOpen, breaker.Closed},
	}, h.changes)
}

// A probe that fails reopens the breaker for longer each time, up to a
// ceiling; closing forgets the history.
func TestOpenPeriodBacksOff(t *testing.T) {
	h := newHarness(t, func(c *breaker.Config) { c.MaxOpenFor = 35 * time.Second })
	h.fail(k, 5)
	for _, open := range []time.Duration{10 * time.Second, 20 * time.Second, 35 * time.Second, 35 * time.Second} {
		h.clock.Advance(open - time.Nanosecond)
		assert.Equal(t, breaker.Open, h.refused(k), "open for %s", open)
		h.clock.Advance(2 * time.Nanosecond)
		h.call(k, breaker.Failure) // the probe fails
		assert.Equal(t, breaker.Open, h.b.State(k))
	}
	h.clock.Advance(35*time.Second + time.Nanosecond)
	h.call(k, breaker.Success)
	h.call(k, breaker.Success)
	require.Equal(t, breaker.Closed, h.b.State(k))

	h.fail(k, 5)
	h.clock.Advance(10*time.Second + time.Nanosecond)
	_, state, ok := h.b.Allow(k)
	assert.True(t, ok, "after closing, the first open period is the short one again")
	assert.Equal(t, breaker.HalfOpen, state)
}

// A rate limit with a Retry-After is not an outage: the endpoint is left
// alone for that long and nothing is counted against it.
func TestThrottle(t *testing.T) {
	h := newHarness(t)
	h.fail(k, 4)
	h.b.Throttle(k, 7*time.Second)
	assert.Equal(t, breaker.Throttled, h.b.State(k))
	assert.Equal(t, breaker.Throttled, h.refused(k))
	h.clock.Advance(7*time.Second - time.Nanosecond)
	assert.Equal(t, breaker.Throttled, h.refused(k))
	h.clock.Advance(2 * time.Nanosecond)
	assert.Equal(t, breaker.Closed, h.b.State(k))
	h.call(k, breaker.Success)

	h.b.Throttle(k, 5*time.Second)
	h.b.Throttle(k, 2*time.Second)
	h.clock.Advance(3 * time.Second)
	assert.Equal(t, breaker.Throttled, h.b.State(k), "a shorter throttle never cuts a longer one short")
	h.b.Throttle(k, 0)
	assert.Equal(t, breaker.Throttled, h.b.State(k), "a throttle without a duration changes nothing")

	var throttles int
	for _, c := range h.changes {
		if c.to == breaker.Throttled {
			throttles++
		}
	}
	assert.Equal(t, 2, throttles, "each throttle that starts is a change; extending one is not")
}

func TestAnOpenBreakerStaysOpenUnderAThrottle(t *testing.T) {
	h := newHarness(t)
	h.fail(k, 5)
	h.b.Throttle(k, time.Second)
	assert.Equal(t, breaker.Open, h.b.State(k), "open is the stronger statement")
}

func TestKeysAreIndependent(t *testing.T) {
	h := newHarness(t)
	other := "anthropic|https://a|def|claude"
	h.fail(k, 5)
	assert.Equal(t, breaker.Open, h.b.State(k))
	assert.Equal(t, breaker.Closed, h.b.State(other))
	h.call(other, breaker.Success)
}

// A permit reports once. An outcome that arrives after the breaker moved
// on (it opened meanwhile) is not counted against the new state.
func TestPermitsReportOnceAndLateOutcomesAreDropped(t *testing.T) {
	h := newHarness(t)
	late, _, ok := h.b.Allow(k)
	require.True(t, ok)
	h.fail(k, 5)
	require.Equal(t, breaker.Open, h.b.State(k))
	h.clock.Advance(10*time.Second + time.Nanosecond)
	late(breaker.Success) // from before it opened
	assert.Equal(t, breaker.HalfOpen, h.b.State(k), "a stale success does not close it")

	done, _, ok := h.b.Allow(k)
	require.True(t, ok)
	done(breaker.Failure)
	done(breaker.Success)
	done(breaker.Success)
	assert.Equal(t, breaker.Open, h.b.State(k), "only the first report counts")
}

func TestConcurrentUse(t *testing.T) {
	h := newHarness(t)
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := k
			if i%2 == 0 {
				key = "other"
			}
			if done, _, ok := h.b.Allow(key); ok {
				done(breaker.Success)
			}
			h.b.State(key)
			h.b.Throttle("third", time.Second)
		}()
	}
	wg.Wait()
	assert.Equal(t, breaker.Closed, h.b.State(k))
}
