package memory_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/outbound"
	"github.com/loaapp/arbor/module/outbound/store/memory"
	"github.com/loaapp/arbor/module/outbound/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(*testing.T) outbound.Store { return memory.New() })
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(*testing.T) (outbound.Store, func()) {
		s := memory.New()
		return s, func() { s.Unavailable(true) }
	})
}

// The failure modes the store models: down, and one call of an op.
func TestFaults(t *testing.T) {
	ctx := context.Background()
	s := memory.New()
	s.Unavailable(true)
	assert.True(t, domain.HasCode(s.Open(ctx, storetest.Cursor("s1", "sms")), "unavailable"))
	s.Unavailable(false)
	require.NoError(t, s.Open(ctx, storetest.Cursor("s1", "sms")))
	s.FailNext(memory.OpAdvance, 1)
	assert.True(t, domain.HasCode(s.Advance(ctx, "s1", "sms", 1, 1, storetest.T0), "unavailable"))
	require.NoError(t, s.Advance(ctx, "s1", "sms", 1, 1, storetest.T0), "only the next call fails")
	cs, err := s.Cursors(ctx, outbound.CursorQuery{Session: "s1"})
	require.NoError(t, err)
	assert.Equal(t, int64(1), cs[0].Position)
}
