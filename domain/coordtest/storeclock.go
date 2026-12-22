package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// ClockSubject is what RunStoreClock runs on: a fresh store, the reference
// clock the test judges its answer by, how far the answer may be from it, and
// what takes the store down.
type ClockSubject struct {
	Store domain.StoreClock
	// Now is the reference clock: the clock the store was given (the memory
	// store's, exactly), or the process's wall clock for a store that reads
	// its own (the test's own clock; coordtest reads no wall clock itself).
	Now func() time.Time
	// Slack is how far from Now the answer may be: zero where the store is
	// given the clock, the call's own duration plus a margin where it is not.
	Slack time.Duration
	// Down takes the store down, as RunDown's does.
	Down func()
}

// RunStoreClock is the contract of domain.StoreClock, run on every store: it
// answers a time near the reference clock, it is unavailable (and retryable)
// when the store is down, and a done context is refused as unavailable.
func RunStoreClock(t *testing.T, open func(t *testing.T) ClockSubject) {
	t.Run("StoreClock/AnswersNearTheClock", func(t *testing.T) {
		s := open(t)
		before := s.Now()
		got, err := s.Store.StoreNow(context.Background())
		require.NoError(t, err)
		after := s.Now()
		assert.False(t, got.Before(before.Add(-s.Slack)), "%v is before %v less %v", got, before, s.Slack)
		assert.False(t, got.After(after.Add(s.Slack)), "%v is after %v plus %v", got, after, s.Slack)
	})
	t.Run("StoreClock/DoneContextIsUnavailable", func(t *testing.T) {
		s := open(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := s.Store.StoreNow(ctx)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
		assert.True(t, domain.IsRetryable(err), "retryable: %v", err)
	})
	t.Run("StoreClock/DownIsUnavailable", func(t *testing.T) {
		s := open(t)
		s.Down()
		_, err := s.Store.StoreNow(context.Background())
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
		assert.True(t, domain.IsRetryable(err), "retryable: %v", err)
	})
}
