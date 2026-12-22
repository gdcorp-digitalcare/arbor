package breaker_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/breaker"
	"github.com/loaapp/arbor/store/memory"
)

var fleetT0 = time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)

func fleetCfg(clock domain.Clock) breaker.Config {
	return breaker.Config{Clock: clock, ConsecutiveFailures: 3, MinRequests: 100, OpenFor: 10 * time.Second, MaxOpenFor: time.Minute, Probes: 1}
}

func fail(t *testing.T, b breaker.Breaker, key string) {
	t.Helper()
	done, _, ok := b.Allow(key)
	require.True(t, ok)
	done(breaker.Failure)
}

// One node's failures open the circuit for the whole fleet in one call;
// that node's probe closing it reopens it for everyone.
func TestAnOpenOnOneNodeIsAdvisoryOnTheOthers(t *testing.T) {
	clock := memory.NewClock(fleetT0)
	shared := memory.NewEphemeralStore()
	a := breaker.NewFleet(fleetCfg(clock), shared)
	b := breaker.NewFleet(fleetCfg(clock), shared)
	const key = "anthropic|claude"

	_, s, ok := b.Allow(key)
	assert.True(t, ok)
	assert.Equal(t, breaker.Closed, s)
	for range 3 {
		fail(t, a, key)
	}
	assert.Equal(t, breaker.Open, a.State(key), "a opened locally")
	_, s, ok = b.Allow(key)
	assert.False(t, ok, "b never saw a failure and still refuses")
	assert.Equal(t, breaker.Open, s)
	assert.Equal(t, breaker.Open, b.State(key))

	// a's open period ends: a probes, b still waits on the advisory
	clock.Advance(11 * time.Second)
	assert.Equal(t, breaker.Open, b.State(key), "the advisory covers the probe window")
	done, s, ok := a.Allow(key)
	require.True(t, ok, "a probes")
	assert.Equal(t, breaker.HalfOpen, s)
	done(breaker.Success)
	assert.Equal(t, breaker.Closed, a.State(key))
	_, s, ok = b.Allow(key)
	assert.True(t, ok, "a's probe closed the circuit for the fleet")
	assert.Equal(t, breaker.Closed, s)
}

// A node that died with the circuit open leaves an advisory that expires
// with its TTL, so the fleet is never stuck on a dead node's word.
func TestAnAdvisoryExpires(t *testing.T) {
	clock := memory.NewClock(fleetT0)
	shared := memory.NewEphemeralStore()
	a := breaker.NewFleet(fleetCfg(clock), shared)
	b := breaker.NewFleet(fleetCfg(clock), shared)
	for range 3 {
		fail(t, a, "k")
	}
	_, _, ok := b.Allow("k")
	assert.False(t, ok)
	clock.Advance(19 * time.Second)
	_, _, ok = b.Allow("k")
	assert.False(t, ok, "within the TTL")
	clock.Advance(2 * time.Second)
	_, _, ok = b.Allow("k")
	assert.True(t, ok, "the TTL passed and a said nothing more")
}

// A failed probe reopens and republishes; a throttle stays this node's.
func TestReopenRepublishesAndThrottleIsLocal(t *testing.T) {
	clock := memory.NewClock(fleetT0)
	shared := memory.NewEphemeralStore()
	a := breaker.NewFleet(fleetCfg(clock), shared)
	b := breaker.NewFleet(fleetCfg(clock), shared)
	for range 3 {
		fail(t, a, "k")
	}
	clock.Advance(21 * time.Second)
	_, _, ok := b.Allow("k")
	require.True(t, ok, "the first advisory expired")
	done, _, ok := a.Allow("k")
	require.True(t, ok)
	done(breaker.Failure) // the probe failed: open again, for longer
	_, s, ok := b.Allow("k")
	assert.False(t, ok, "republished")
	assert.Equal(t, breaker.Open, s)

	b.Throttle("t", time.Minute)
	assert.Equal(t, breaker.Throttled, b.State("t"))
	assert.Equal(t, breaker.Closed, a.State("t"), "a rate limit is the caller's, not the fleet's")
}

type brokenShared struct{ err error }

func (b brokenShared) Set(context.Context, domain.Key, []byte, time.Duration, time.Time) error {
	return b.err
}
func (b brokenShared) Get(context.Context, domain.Key, time.Time) ([]byte, bool, error) {
	return nil, false, b.err
}
func (b brokenShared) Del(context.Context, domain.Key) error { return b.err }

// The shared store failing leaves the local breaker deciding alone.
func TestASharedStoreFailureIsBestEffort(t *testing.T) {
	clock := memory.NewClock(fleetT0)
	var seen []error
	f := breaker.NewFleet(fleetCfg(clock), brokenShared{errors.New("redis down")})
	f.OnError = func(err error) { seen = append(seen, err) }
	_, s, ok := f.Allow("k")
	assert.True(t, ok)
	assert.Equal(t, breaker.Closed, s)
	for range 3 {
		fail(t, f, "k")
	}
	assert.Equal(t, breaker.Open, f.State("k"), "the local breaker still opens")
	assert.NotEmpty(t, seen, "the failures were reported")
}
