package memory_test

import (
	"context"
	"testing"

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
	s.FailNext(memory.OpApproval, 1)
	_, _, err = s.Approval(ctx, "s1", "k")
	assert.True(t, domain.HasCode(err, "unavailable"))
	_, ok, err := s.Approval(ctx, "s1", "k")
	require.NoError(t, err)
	assert.False(t, ok)
}
