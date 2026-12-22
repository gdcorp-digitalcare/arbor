package memory_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/arbor/module/coding/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(*testing.T) coding.Store { return memory.New() })
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(*testing.T) (coding.Store, func()) {
		s := memory.New()
		return s, func() { s.Unavailable(true) }
	})
}

// The failure modes the store models: down, and one call of an op.
func TestFaults(t *testing.T) {
	ctx := context.Background()
	s := memory.New()
	s.Unavailable(true)
	_, _, err := s.Create(ctx, storetest.Sample("s1.a", "s1"))
	assert.True(t, domain.HasCode(err, "unavailable"))
	s.Unavailable(false)
	_, _, err = s.Create(ctx, storetest.Sample("s1.a", "s1"))
	require.NoError(t, err)

	s.FailNext(memory.OpSetHead, 1)
	assert.True(t, domain.HasCode(s.SetHead(ctx, "s1.a", "2"), "unavailable"))
	require.NoError(t, s.SetHead(ctx, "s1.a", "2"), "only the next call fails")
	w, err := s.Get(ctx, "s1.a")
	require.NoError(t, err)
	assert.Equal(t, "2", w.Head)

	s.FailNext(memory.OpAddWait, 1)
	assert.True(t, domain.HasCode(s.AddWait(ctx, storetest.SampleWait("w1", "s1.a", "s1")), "unavailable"))
	require.NoError(t, s.AddWait(ctx, storetest.SampleWait("w1", "s1.a", "s1")))
	s.FailNext(memory.OpEnvironment, 1)
	_, err = s.Environment(ctx, "env-1", storetest.T0)
	assert.True(t, domain.HasCode(err, "unavailable"))
	id, err := s.Environment(ctx, "env-1", storetest.T0)
	require.NoError(t, err)
	assert.Equal(t, "env-1", id, "a failed call kept nothing")
	s.Unavailable(true)
	_, err = s.Environment(ctx, "env-2", storetest.T0)
	assert.True(t, domain.HasCode(err, "unavailable"), "a store that is down")
	s.Unavailable(false)
	s.FailNext(memory.OpApproval, 1)
	_, _, err = s.Approval(ctx, "s1", "k")
	assert.True(t, domain.HasCode(err, "unavailable"))
	_, ok, err := s.Approval(ctx, "s1", "k")
	require.NoError(t, err)
	assert.False(t, ok)
}

// A failed call of each op the host's placement added fails once, and a
// failed change leaves the row as it was.
func TestHostFaults(t *testing.T) {
	ctx := context.Background()
	s := memory.New()
	_, _, err := s.Create(ctx, storetest.Remote("s1.r", "s1"))
	require.NoError(t, err)
	to := coding.HostPlacement{State: coding.HostOpen, Generation: 1}
	s.FailNext(memory.OpDelete, 1)
	_, _, err = s.Delete(ctx, "s1.r")
	assert.True(t, domain.HasCode(err, "unavailable"))

	s.FailNext(memory.OpSetHost, 1)
	_, _, err = s.SetHost(ctx, "s1.r", 0, to)
	assert.True(t, domain.HasCode(err, "unavailable"))
	w, swapped, err := s.SetHost(ctx, "s1.r", 0, to)
	require.NoError(t, err)
	assert.True(t, swapped, "only the next call fails, and it changed nothing")
	assert.Equal(t, coding.HostOpen, w.Host.State)

	s.FailNext(memory.OpHosts, 1)
	_, err = s.Hosts(ctx, []coding.HostState{coding.HostOpen}, "node-1", storetest.T0, 0)
	assert.True(t, domain.HasCode(err, "unavailable"))
	got, err := s.Hosts(ctx, []coding.HostState{coding.HostOpen}, "node-1", storetest.T0, 0)
	require.NoError(t, err)
	assert.Len(t, got, 1)

	s.FailNext(memory.OpAttend, 1)
	_, err = s.Attend(ctx, "s1.r", "node-1", storetest.T0, storetest.T0.Add(time.Minute))
	assert.True(t, domain.HasCode(err, "unavailable"))
	held, err := s.Attend(ctx, "s1.r", "node-1", storetest.T0, storetest.T0.Add(time.Minute))
	require.NoError(t, err)
	assert.True(t, held)

	s.FailNext(memory.OpRelease, 1)
	assert.True(t, domain.HasCode(s.Release(ctx, "s1.r", "node-1"), "unavailable"))
	w, err = s.Get(ctx, "s1.r")
	require.NoError(t, err)
	assert.Equal(t, "node-1", w.Host.AttendNode, "a failed release kept the lease")
	require.NoError(t, s.Release(ctx, "s1.r", "node-1"))
}
