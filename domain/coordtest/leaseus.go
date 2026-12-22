package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testALeasesEndIsWholeMicroseconds: a lease's end is the kernel's time
// contract, whole microseconds, on every store, whatever the caller's now
// and TTL carry below one: the claim's now and its TTL each cut to the
// microsecond and added (as Postgres's claim_agent, renew_leases and
// claim_due compute it, the driver handing both at that resolution), so a
// lease reads back the same on memory, SQLite and Postgres.
func testALeasesEndIsWholeMicroseconds(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	now := T0().Add(1500 * time.Nanosecond)
	odd := ttl + 700*time.Nanosecond
	want := now.Truncate(time.Microsecond).Add(odd.Truncate(time.Microsecond))

	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, odd, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, c.Agent.LeaseExpiresAt)
	assert.True(t, want.Equal(*c.Agent.LeaseExpiresAt), "the claim's lease ends at %s, not %s", want, c.Agent.LeaseExpiresAt)
	a, err := s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.True(t, want.Equal(*a.LeaseExpiresAt), "and reads back so: %s", a.LeaseExpiresAt)

	later := now.Add(time.Second)
	_, err = s.RenewLeases(ctx, nodeA, []string{f.one.ID}, odd, later)
	require.NoError(t, err)
	a, err = s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	wantRenew := later.Truncate(time.Microsecond).Add(odd.Truncate(time.Microsecond))
	assert.True(t, wantRenew.Equal(*a.LeaseExpiresAt), "a renewal's end %s, not %s", wantRenew, a.LeaseExpiresAt)

	claims, err := s.ClaimDue(ctx, nodeB, odd, 10, now)
	require.NoError(t, err)
	for _, c := range claims {
		require.NotNil(t, c.Agent.LeaseExpiresAt)
		assert.True(t, want.Equal(*c.Agent.LeaseExpiresAt), "ClaimDue's lease of %s ends at %s, not %s", c.Agent.ID, want, c.Agent.LeaseExpiresAt)
	}
	require.NotEmpty(t, claims, "the second root's boot is due")
}
