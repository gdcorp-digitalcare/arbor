package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// advanceBy is the use case's Do with by bound.
func advanceBy(u usecase.AdvanceSessionClock, by time.Duration) func(context.Context, domain.Caller) (domain.ClockAdvance, error) {
	return func(ctx context.Context, c domain.Caller) (domain.ClockAdvance, error) { return u.Do(ctx, c, by) }
}

// A session's clock is moved on a fork, and on a live session only on a
// node in development mode: a live production session's is refused
// (conflict.clock_fixed), changing nothing. A by that is no positive
// whole number of milliseconds is req.invalid on by.
func TestAdvanceSessionClock_OnAForkOrADevNodeOnly(t *testing.T) {
	ctx := as(employee)
	coord, at, _ := replayFixture(t)
	forkAt(t, coord, at)
	_, _, err := coord.InsertMessage(context.Background(), domain.Message{ID: "a-later", SessionID: "a", ToAgent: "a-front", FromAgent: "a-front",
		Kind: domain.KindWake, Payload: []byte(`{"kind":"later"}`), DeliverAt: T0.Add(24 * time.Hour), CreatedAt: T0}, T0)
	require.NoError(t, err)
	prod := usecase.AdvanceSessionClock{Coord: coord, Clock: memory.NewClock(T0)}

	_, err = call0(ctx, coord, "a", advanceBy(prod, 24*time.Hour))
	assert.True(t, domain.HasCode(err, usecase.CodeClockFixed), "a live session's time is the world's: %v", err)
	assert.False(t, domain.IsRetryable(err))
	assert.Zero(t, offsetOf(t, coord, "a"), "nothing moved")

	adv, err := call0(ctx, coord, "f", advanceBy(prod, time.Hour))
	require.NoError(t, err, "a fork's moves")
	assert.Equal(t, time.Hour, adv.Offset)

	_, err = call0(ctx, coord, "f", advanceBy(prod, 0))
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	dev := prod
	dev.Dev = true
	adv, err = call0(ctx, coord, "a", advanceBy(dev, 24*time.Hour))
	require.NoError(t, err, "on a node in development mode, any session's")
	assert.Equal(t, domain.ClockAdvance{Offset: 24 * time.Hour, Due: 1}, adv)
}
