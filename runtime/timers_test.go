package runtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/store/memory"
)

func TestFakeTimersFireOnClockAdvance(t *testing.T) {
	clock := memory.NewClock(t0)
	ft := NewFakeTimers(clock)
	short := ft.After(time.Minute)
	long := ft.After(time.Hour)
	assert.Equal(t, 2, ft.Pending())

	ft.Fire()
	assert.Len(t, short, 0, "nothing fires before its deadline")

	clock.Advance(time.Minute)
	ft.Fire()
	assert.Equal(t, t0.Add(time.Minute), <-short)
	assert.Len(t, long, 0)
	assert.Equal(t, 1, ft.Pending())

	clock.Advance(time.Hour)
	ft.Fire()
	assert.Equal(t, t0.Add(time.Hour+time.Minute), <-long)
	assert.Equal(t, 0, ft.Pending())
}

func TestFakeTimersZeroDurationFiresImmediately(t *testing.T) {
	ft := NewFakeTimers(memory.NewClock(t0))
	ch := ft.After(0)
	assert.Equal(t, t0, <-ch)
	assert.Equal(t, 0, ft.Pending())
}

// A deadline (Timer) fires on the clock like any timer, a stop takes it
// back unfired, and Pending and Await leave deadlines out: a loop's armed
// ticks are what they count.
func TestFakeTimersDeadlinesStopAndAreNotCounted(t *testing.T) {
	clock := memory.NewClock(t0)
	ft := NewFakeTimers(clock)
	tick := ft.After(time.Minute)
	fired, _ := ft.Timer(time.Second)
	stopped, stop := ft.Timer(time.Second)
	assert.Equal(t, 1, ft.Pending(), "the deadlines are left out")
	assert.True(t, ft.Await(1, waitFor))

	stop()
	clock.Advance(time.Second)
	assert.Equal(t, 1, ft.Fire(), "the stopped deadline is gone; the other fires")
	assert.Equal(t, t0.Add(time.Second), <-fired)
	assert.Len(t, stopped, 0)
	stop() // a second stop is a no-op
	clock.Advance(time.Minute)
	ft.Fire()
	assert.Equal(t, t0.Add(time.Minute+time.Second), <-tick)
	assert.Equal(t, 0, ft.Pending())
}

// The real timers' deadline fires, and one stopped never does.
func TestRealTimersDeadlineStops(t *testing.T) {
	rt := RealTimers().(StoppableTimers)
	c, stop := rt.Timer(time.Nanosecond)
	select {
	case <-c:
	case <-time.After(10 * time.Second): // a hang guard
		t.Fatal("the deadline never fired")
	}
	stop()
	_, stop = rt.Timer(time.Hour)
	stop()
}
