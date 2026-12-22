package memory_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/memory"
)

func TestStoreClock_Contract(t *testing.T) {
	coordtest.RunStoreClock(t, func(*testing.T) coordtest.ClockSubject {
		clock := memory.NewClock(time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC))
		s := memory.NewCoordinationStore()
		s.SetClock(clock)
		return coordtest.ClockSubject{Store: s, Now: clock.Now, Down: func() { s.Unavailable(true) }}
	})
}

// The memory store answers exactly its clock plus its offset, and the call
// faults apply to it.
func TestStoreClock_OffsetAndFaults(t *testing.T) {
	ctx := context.Background()
	clock := memory.NewClock(time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC))
	s := memory.NewCoordinationStore()
	s.SetClock(clock)
	got, err := s.StoreNow(ctx)
	require.NoError(t, err)
	assert.Equal(t, clock.Now(), got)
	s.SetClockOffset(3 * time.Second)
	got, err = s.StoreNow(ctx)
	require.NoError(t, err)
	assert.Equal(t, clock.Now().Add(3*time.Second), got)
	s.SetClockOffset(-time.Minute)
	got, _ = s.StoreNow(ctx)
	assert.Equal(t, clock.Now().Add(-time.Minute), got)
	s.FailNext("StoreNow", nil)
	_, err = s.StoreNow(ctx)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	_, err = s.StoreNow(ctx)
	assert.NoError(t, err, "one shot")
	_, err = memory.NewCoordinationStore().StoreNow(ctx)
	assert.True(t, domain.HasCode(err, "internal"), "no clock: %v", err)
}
