package memory_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections"
	"github.com/loaapp/arbor/module/connections/store/memory"
	"github.com/loaapp/arbor/module/connections/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(*testing.T) connections.Store { return memory.New() })
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(*testing.T) (connections.Store, func()) {
		s := memory.New()
		return s, func() { s.Unavailable(true) }
	})
}

// The failure modes the store models: down, and one call of an op.
func TestFaults(t *testing.T) {
	ctx := context.Background()
	s := memory.New()
	h := connections.ParticipantHolder("support", "okta|alice")
	s.Unavailable(true)
	err := s.PutStatus(ctx, connections.Status{Holder: h, Name: "jira"})
	assert.True(t, domain.HasCode(err, "unavailable"))
	s.Unavailable(false)
	require.NoError(t, s.PutStatus(ctx, connections.Status{Holder: h, Name: "jira"}))
	s.FailNext(memory.OpClaimRefresh, 1)
	_, err = s.ClaimRefresh(ctx, h, "jira", "n1", storetest.T0(), storetest.T0())
	assert.True(t, domain.HasCode(err, "unavailable"))
	ok, err := s.ClaimRefresh(ctx, h, "jira", "n1", storetest.T0(), storetest.T0())
	require.NoError(t, err, "only the next call fails")
	assert.True(t, ok)
	s.FailNext(memory.OpTakeState, 1)
	_, err = s.TakeState(ctx, "x", storetest.T0())
	assert.True(t, domain.HasCode(err, "unavailable"), "a failed take is not a missing state")
}
