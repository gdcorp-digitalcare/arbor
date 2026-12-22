package memory

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/directory/directorytest"
	"github.com/loaapp/arbor/domain"
)

func TestContract(t *testing.T) {
	directorytest.Run(t, func(*testing.T) directory.Store { return New() })
}

func TestDown(t *testing.T) {
	directorytest.RunDown(t, func(*testing.T) (directory.Store, func()) {
		s := New()
		return s, func() { s.Unavailable(true) }
	})
}

func TestFaults(t *testing.T) {
	directorytest.RunFaults(t, func(*testing.T) directorytest.Faulty { return New() })
}

// The store keys an invite by the code's hash and keeps no clear code.
func TestInviteCodeIsKeptHashed(t *testing.T) {
	s := New()
	t0 := directorytest.T0
	inv := directory.Invite{Code: "clear-code-xyz", Subject: "u_a", Audience: domain.AudienceCustomer, CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}
	require.NoError(t, s.PutInvite(context.Background(), inv, t0))

	s.mu.Lock()
	defer s.mu.Unlock()
	require.Len(t, s.invites, 1)
	for key, stored := range s.invites {
		assert.Equal(t, directory.HashInviteCode("clear-code-xyz"), key)
		assert.Empty(t, stored.Code, "the stored copy holds no clear code")
	}
}
