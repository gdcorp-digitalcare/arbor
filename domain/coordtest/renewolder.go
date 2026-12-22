package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A renewal sets the lease to the time it carries plus the ttl, whatever
// the lease held: one carrying an older time than the claim's shortens it
// (docs/tasks.md K-9: it is the call's own time, not a maximum, in every
// store). The consequence is the claim: another node's, made past the
// shortened expiry and before the original one, is granted, at a higher
// epoch, and the first holder's epoch is fenced.
var renewOlderScenarios = map[string]func(*testing.T, ClaimsStore){
	"ARenewalCarryingAnOlderTimeShortensTheLease": testARenewalCarryingAnOlderTime,
}

func testARenewalCarryingAnOlderTime(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	claimedAt := T0().Add(time.Minute)
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, claimedAt)
	require.NoError(t, err)
	require.True(t, ok)
	a, err := s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	require.Equal(t, claimedAt.Add(ttl), *a.LeaseExpiresAt)

	older := claimedAt.Add(-50 * time.Second)
	renewed, err := s.RenewLeases(ctx, nodeA, []string{f.one.ID}, ttl, older)
	require.NoError(t, err)
	assert.Equal(t, []string{f.one.ID}, renewed)
	a, err = s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Equal(t, older.Add(ttl), *a.LeaseExpiresAt, "the renewal's time plus the ttl, not the later of the two")

	// past the shortened expiry, before the claim's own: another node's claim is granted
	stolen, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeB, ttl, older.Add(ttl+time.Second))
	require.NoError(t, err)
	require.True(t, ok, "the lease the renewal left has lapsed")
	assert.Greater(t, stolen.Agent.Epoch, c.Agent.Epoch)
	assert.Equal(t, nodeB, stolen.Agent.LeaseHolder)
	assert.True(t, domain.HasCode(s.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch), domain.CodeStaleEpoch), "the first holder is fenced")
}
