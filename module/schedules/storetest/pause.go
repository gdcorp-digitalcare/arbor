package storetest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/schedules"
)

// The module's own pause: it creates the run when there is none (so it is
// there when the schedule is armed), is set once, survives an arm, keeps
// the run from being claimed (it fires and leases nothing), is another
// run's no more than its own, and only Resume clears it.
func testPause(t *testing.T, s schedules.Store) {
	ctx := context.Background()
	tick := T0.Add(time.Hour)

	did, err := s.Pause(ctx, "brief", "morning", schedules.PausedPartitionErased, T0)
	require.NoError(t, err)
	assert.True(t, did, "a run there was none of")
	r := one(t, s, "brief", "morning")
	assert.Equal(t, schedules.PausedPartitionErased, r.PausedReason)
	assert.Empty(t, r.Spec, "unarmed")
	did, err = s.Pause(ctx, "brief", "morning", schedules.PausedPartitionErased, T0)
	require.NoError(t, err)
	assert.False(t, did, "paused already")

	armed := arm(t, s, "brief", "morning", "0 10 * * *", tick)
	assert.Equal(t, schedules.PausedPartitionErased, armed.PausedReason, "arming keeps the pause")
	assert.Equal(t, tick, armed.NextAt)
	assert.False(t, claim(t, s, "brief", "morning", tick, "n1", tick.Add(time.Minute), tick), "a paused run is never claimed, due or not")
	assert.Empty(t, one(t, s, "brief", "morning").Owner, "and leases nothing")

	other := arm(t, s, "brief", "evening", "0 10 * * *", tick)
	assert.Empty(t, other.PausedReason, "another schedule's run is not paused")
	assert.True(t, claim(t, s, "brief", "evening", tick, "n1", tick.Add(time.Minute), tick))

	require.NoError(t, s.Advance(ctx, "brief", "morning", tick, tick.Add(24*time.Hour), tick))
	assert.Equal(t, schedules.PausedPartitionErased, one(t, s, "brief", "morning").PausedReason, "a tick passing keeps it")

	did, err = s.Resume(ctx, "brief", "morning", tick)
	require.NoError(t, err)
	assert.True(t, did)
	assert.Empty(t, one(t, s, "brief", "morning").PausedReason)
	assert.True(t, claim(t, s, "brief", "morning", tick.Add(24*time.Hour), "n1", tick.Add(25*time.Hour), tick.Add(24*time.Hour)), "resumed, it is claimed again")
	did, err = s.Resume(ctx, "brief", "morning", tick)
	require.NoError(t, err)
	assert.False(t, did, "resumed already")
	did, err = s.Resume(ctx, "brief", "never", tick)
	require.NoError(t, err, "no such run: not an error")
	assert.False(t, did)
}
