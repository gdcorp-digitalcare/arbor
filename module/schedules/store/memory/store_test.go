package memory_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/schedules"
	"github.com/loaapp/arbor/module/schedules/store/memory"
	"github.com/loaapp/arbor/module/schedules/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(*testing.T) schedules.Store { return memory.New() })
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(*testing.T) (schedules.Store, func()) {
		s := memory.New()
		return s, func() { s.Unavailable(true) }
	})
}

// The failure modes the store models: down, and one call of an op.
func TestFaults(t *testing.T) {
	ctx := context.Background()
	s := memory.New()
	s.Unavailable(true)
	_, err := s.Arm(ctx, "brief", "morning", "every 5m", storetest.T0, storetest.T0)
	assert.True(t, domain.HasCode(err, "unavailable"))
	s.Unavailable(false)
	_, err = s.Arm(ctx, "brief", "morning", "every 5m", storetest.T0, storetest.T0)
	require.NoError(t, err)
	s.FailNext(memory.OpClaim, 1)
	_, err = s.Claim(ctx, "brief", "morning", storetest.T0, "n1", storetest.T0.Add(time.Minute), storetest.T0)
	assert.True(t, domain.HasCode(err, "unavailable"))
	ok, err := s.Claim(ctx, "brief", "morning", storetest.T0, "n1", storetest.T0.Add(time.Minute), storetest.T0)
	require.NoError(t, err, "only the next call fails")
	assert.True(t, ok)
}
