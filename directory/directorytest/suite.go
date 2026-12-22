// Package directorytest is the contract suite every directory.Store passes:
// Run on the in-memory store and on each real one (a behavior difference
// between them is a bug in the abstraction), RunFaults on a store that can
// be made to fail (the in-memory one).
package directorytest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
)

// T0 is the suite's clock origin.
var T0 = time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)

// Run runs every scenario on a fresh store from open.
func Run(t *testing.T, open func(t *testing.T) directory.Store) {
	for _, sc := range []struct {
		name string
		run  func(t *testing.T, s directory.Store)
	}{
		{"Identities", identities},
		{"IdentityReissue", identityReissue},
		{"IdentityConcurrentRedeems", identityConcurrentRedeems},
		{"InviteCodeDuplicate", inviteCodeDuplicate},
		{"DoneContextChangesNothing", doneContextChangesNothing},
		{"InstantsReadBackToTheMicrosecond", instantsReadBackToTheMicrosecond},
		{"BoundsAreCutLikeStoredTimes", boundsAreCutLikeStoredTimes},
	} {
		t.Run(sc.name, func(t *testing.T) { sc.run(t, open(t)) })
	}
}

// Managed identities (model.md §4, tier 2): an invite creates a pending
// identity row; redeeming it once fills the name and bumps the generation;
// a second redeem is conflict.invite_redeemed, an expired one
// auth.invite_expired; a revoked identity stays listed with revoked_at.
func identities(t *testing.T, s directory.Store) {
	ctx := context.Background()

	got, err := s.ListIdentities(ctx)
	require.NoError(t, err)
	assert.NotNil(t, got)
	assert.Empty(t, got)
	_, err = s.GetIdentity(ctx, "u_nobody")
	assert.True(t, domain.HasCode(err, directory.CodeIdentityNotFound), "%v", err)
	_, err = s.RedeemInvite(ctx, "nope", "Sam", T0)
	assert.True(t, domain.HasCode(err, directory.CodeInviteNotFound), "%v", err)
	_, err = s.RevokeIdentity(ctx, "u_nobody", T0)
	assert.True(t, domain.HasCode(err, directory.CodeIdentityNotFound), "%v", err)

	inv := directory.Invite{Code: "code-sam", Subject: "u_sam", Audience: domain.AudienceCustomer,
		Attributes: map[string]string{"groups": "players"}, CreatedBy: "admin", CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}
	require.NoError(t, s.PutInvite(ctx, inv, T0))
	pending, err := s.GetIdentity(ctx, "u_sam")
	require.NoError(t, err)
	lapses := T0.Add(time.Hour)
	assert.Equal(t, directory.ManagedIdentity{Subject: "u_sam", Audience: domain.AudienceCustomer, Attributes: map[string]string{"groups": "players"},
		CreatedBy: "admin", CreatedAt: T0, InvitedAt: T0, InviteExpiresAt: &lapses}, pending, "an invite creates a pending row, with when its invite lapses")

	// the store keeps the code's hash: the hash is not a code
	_, err = s.RedeemInvite(ctx, directory.HashInviteCode("code-sam"), "Sam", T0.Add(30*time.Second))
	assert.True(t, domain.HasCode(err, directory.CodeInviteNotFound), "the hash of a code does not redeem: %v", err)

	m, err := s.RedeemInvite(ctx, "code-sam", "Sam", T0.Add(time.Minute))
	require.NoError(t, err)
	redeemed := T0.Add(time.Minute)
	want := directory.ManagedIdentity{Subject: "u_sam", Name: "Sam", Audience: domain.AudienceCustomer, Attributes: map[string]string{"groups": "players"},
		CreatedBy: "admin", CreatedAt: T0, InvitedAt: T0, RedeemedAt: &redeemed, Generation: 1}
	assert.Equal(t, want, m)
	read, err := s.GetIdentity(ctx, "u_sam")
	require.NoError(t, err)
	assert.Equal(t, want, read)

	_, err = s.RedeemInvite(ctx, "code-sam", "Sam again", T0.Add(2*time.Minute))
	assert.True(t, domain.HasCode(err, directory.CodeInviteRedeemed), "one time: %v", err)

	// expired
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "code-late", Subject: "u_late", Name: "Late", Audience: domain.AudienceEmployee,
		CreatedBy: "admin", CreatedAt: T0, ExpiresAt: T0.Add(10 * time.Minute)}, T0.Add(time.Second)))
	_, err = s.RedeemInvite(ctx, "code-late", "", T0.Add(10*time.Minute))
	assert.True(t, domain.HasCode(err, directory.CodeInviteExpired), "%v", err)
	late, err := s.GetIdentity(ctx, "u_late")
	require.NoError(t, err)
	assert.Nil(t, late.RedeemedAt, "an expired redeem changes nothing")
	assert.Equal(t, "Late", late.Name, "the invite's name is on the pending row")
	require.NotNil(t, late.InviteExpiresAt, "and its expiry, past now")
	assert.Equal(t, T0.Add(10*time.Minute), *late.InviteExpiresAt)

	// a redeem that names no one where the invite named no one either
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "code-anon", Subject: "u_anon", Audience: domain.AudienceCustomer,
		CreatedBy: "admin", CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}, T0.Add(2*time.Second)))
	_, err = s.RedeemInvite(ctx, "code-anon", "  ", T0.Add(time.Minute))
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	de := domain.As(err)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "name", de.Details[0].Field, "the redeemer is told which field")
	_, err = s.RedeemInvite(ctx, "code-anon", "Anon", T0.Add(time.Minute))
	require.NoError(t, err, "a refused redeem leaves the invite open")
	_, err = s.RevokeIdentity(ctx, "u_anon", T0.Add(time.Minute))
	require.NoError(t, err)

	// revoke
	r, err := s.RevokeIdentity(ctx, "u_sam", T0.Add(time.Hour))
	require.NoError(t, err)
	require.NotNil(t, r.RevokedAt)
	assert.Equal(t, T0.Add(time.Hour), *r.RevokedAt)
	_, err = s.RevokeIdentity(ctx, "u_sam", T0.Add(2*time.Hour))
	assert.True(t, domain.HasCode(err, directory.CodeIdentityRevoked), "%v", err)

	all, err := s.ListIdentities(ctx)
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, "u_sam", all[0].Subject, "by created_at, then subject")
	assert.Equal(t, "u_late", all[1].Subject)
	assert.Equal(t, "u_anon", all[2].Subject)
	require.NotNil(t, all[0].RevokedAt, "a revoked identity is listed with revoked_at")
	assert.Equal(t, T0.Add(time.Hour), *all[0].RevokedAt)

	// a reissue's invite with no name: the redeem keeps the name it had
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "code-sam-2", Subject: "u_sam", Audience: domain.AudienceCustomer,
		CreatedBy: "admin", CreatedAt: T0.Add(2 * time.Hour), ExpiresAt: T0.Add(3 * time.Hour)}, T0.Add(2*time.Hour)))
	reissued, err := s.GetIdentity(ctx, "u_sam")
	require.NoError(t, err)
	require.NotNil(t, reissued.InviteExpiresAt, "a reissue's invite is the one that lapses")
	assert.Equal(t, T0.Add(3*time.Hour), *reissued.InviteExpiresAt)
	back, err := s.RedeemInvite(ctx, "code-sam-2", " ", T0.Add(2*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, "Sam", back.Name)
	assert.Nil(t, back.RevokedAt)
	assert.Equal(t, 2, back.Generation)

	// PutIdentity upserts as given
	put := directory.ManagedIdentity{Subject: "u_svc", Name: "Front door", Audience: domain.AudienceService, CreatedBy: "ops", CreatedAt: T0.Add(3 * time.Hour), InvitedAt: T0.Add(3 * time.Hour)}
	require.NoError(t, s.PutIdentity(ctx, put))
	put.Name = "Front door 2"
	revoked := T0.Add(4 * time.Hour)
	put.RevokedAt, put.Generation, put.Attributes = &revoked, 7, map[string]string{directory.AttrScopes: "admin:read"}
	require.NoError(t, s.PutIdentity(ctx, put))
	read, err = s.GetIdentity(ctx, "u_svc")
	require.NoError(t, err)
	assert.Equal(t, put, read)
}

// A reissue is a revoke and a fresh invite for the same subject: the
// revoke voids the subject's unredeemed invites, the fresh invite replaces
// any other outstanding one, and redeeming it restores the identity at the
// next generation.
func identityReissue(t *testing.T, s directory.Store) {
	ctx := context.Background()
	inv := func(code string, at time.Time) directory.Invite {
		return directory.Invite{Code: code, Subject: "u_dm", Name: "DM", Audience: domain.AudienceEmployee, CreatedBy: "admin", CreatedAt: at, ExpiresAt: at.Add(time.Hour)}
	}
	require.NoError(t, s.PutInvite(ctx, inv("first", T0), T0))
	_, err := s.RedeemInvite(ctx, "first", "", T0.Add(time.Minute))
	require.NoError(t, err)

	require.NoError(t, s.PutInvite(ctx, inv("stale", T0.Add(2*time.Minute)), T0.Add(2*time.Minute)))
	_, err = s.RevokeIdentity(ctx, "u_dm", T0.Add(3*time.Minute))
	require.NoError(t, err)
	_, err = s.RedeemInvite(ctx, "stale", "", T0.Add(4*time.Minute))
	assert.True(t, domain.HasCode(err, directory.CodeInviteNotFound), "a revoke voids the subject's open invites: %v", err)

	require.NoError(t, s.PutInvite(ctx, inv("second", T0.Add(5*time.Minute)), T0.Add(5*time.Minute)))
	require.NoError(t, s.PutInvite(ctx, inv("third", T0.Add(6*time.Minute)), T0.Add(6*time.Minute)))
	_, err = s.RedeemInvite(ctx, "second", "", T0.Add(7*time.Minute))
	assert.True(t, domain.HasCode(err, directory.CodeInviteNotFound), "one live invite per identity: %v", err)

	m, err := s.RedeemInvite(ctx, "third", "", T0.Add(8*time.Minute))
	require.NoError(t, err)
	assert.Nil(t, m.RevokedAt, "the reissue's redeem restores it")
	assert.Equal(t, 2, m.Generation)
	assert.Equal(t, T0, m.CreatedAt, "the row is the same identity")
	assert.Equal(t, T0.Add(6*time.Minute), m.InvitedAt)
}

// Concurrent redeems of one code resolve to exactly one winner.
func identityConcurrentRedeems(t *testing.T, s directory.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "race", Subject: "u_race", Audience: domain.AudienceCustomer, CreatedBy: "admin", CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}, T0))
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.RedeemInvite(ctx, "race", fmt.Sprintf("racer %d", i), T0.Add(time.Minute))
		}(i)
	}
	wg.Wait()
	wins := 0
	for _, err := range errs {
		if err == nil {
			wins++
			continue
		}
		assert.True(t, domain.HasCode(err, directory.CodeInviteRedeemed), "%v", err)
	}
	assert.Equal(t, 1, wins)
	m, err := s.GetIdentity(ctx, "u_race")
	require.NoError(t, err)
	assert.Equal(t, 1, m.Generation)
}

// A code already stored is conflict.duplicate, and the refused invite
// changes nothing: the first one still redeems, for its own subject.
func inviteCodeDuplicate(t *testing.T, s directory.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "same", Subject: "u_a", Name: "A", Audience: domain.AudienceCustomer, CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}, T0))
	err := s.PutInvite(ctx, directory.Invite{Code: "same", Subject: "u_b", Name: "B", Audience: domain.AudienceCustomer, CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}, T0)
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "%v", err)
	_, err = s.GetIdentity(ctx, "u_b")
	assert.True(t, domain.HasCode(err, directory.CodeIdentityNotFound), "the refused invite created no row: %v", err)
	m, err := s.RedeemInvite(ctx, "same", "", T0.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, "u_a", m.Subject)
}

// A caller that gave up is told the store is unavailable, and nothing it
// asked for is applied.
func doneContextChangesNothing(t *testing.T, s directory.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "kept", Subject: "u_k", Name: "K", Audience: domain.AudienceCustomer, CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}, T0))
	done, cancel := context.WithCancel(ctx)
	cancel()
	unavailable := func(err error) {
		t.Helper()
		assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	}
	unavailable(s.PutIdentity(done, directory.ManagedIdentity{Subject: "u_x", Audience: domain.AudienceCustomer, CreatedAt: T0, InvitedAt: T0}))
	_, err := s.GetIdentity(done, "u_k")
	unavailable(err)
	_, err = s.ListIdentities(done)
	unavailable(err)
	_, err = s.RevokeIdentity(done, "u_k", T0)
	unavailable(err)
	unavailable(s.PutInvite(done, directory.Invite{Code: "other", Subject: "u_y", Audience: domain.AudienceCustomer, CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}, T0))
	_, err = s.RedeemInvite(done, "kept", "", T0)
	unavailable(err)

	all, err := s.ListIdentities(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1, "no row was written")
	assert.Nil(t, all[0].RevokedAt)
	assert.Nil(t, all[0].RedeemedAt)
	m, err := s.RedeemInvite(ctx, "kept", "", T0.Add(time.Minute))
	require.NoError(t, err, "the invite is still open")
	assert.Equal(t, 1, m.Generation)
}

// RunDown runs the scenario of a store that cannot be reached, on every
// store: open gives a fresh store and what takes it down (the memory
// store's Unavailable, a closed database, a closed pool). A store that is
// down answers every call unavailable and retryable, never internal: the
// caller may try again, and the edge answers 503, not 500.
func RunDown(t *testing.T, open func(t *testing.T) (s directory.Store, down func())) {
	t.Run("DownIsUnavailable", func(t *testing.T) {
		s, down := open(t)
		ctx := context.Background()
		require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "kept", Subject: "u_k", Name: "K", Audience: domain.AudienceCustomer, CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}, T0))
		down()
		unavailable := func(op string, err error) {
			t.Helper()
			assert.True(t, domain.HasCode(err, "unavailable"), "%s: %v", op, err)
			assert.True(t, domain.IsRetryable(err), "%s is retryable: %v", op, err)
		}
		unavailable("PutIdentity", s.PutIdentity(ctx, directory.ManagedIdentity{Subject: "u_x", Audience: domain.AudienceCustomer, CreatedAt: T0, InvitedAt: T0}))
		_, err := s.GetIdentity(ctx, "u_k")
		unavailable("GetIdentity", err)
		_, err = s.ListIdentities(ctx)
		unavailable("ListIdentities", err)
		_, err = s.RevokeIdentity(ctx, "u_k", T0)
		unavailable("RevokeIdentity", err)
		unavailable("PutInvite", s.PutInvite(ctx, directory.Invite{Code: "other", Subject: "u_y", Audience: domain.AudienceCustomer, CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}, T0))
		_, err = s.RedeemInvite(ctx, "kept", "", T0)
		unavailable("RedeemInvite", err)
	})
}

// RunProgrammingError runs the scenario of a call that fails for a reason
// that is not the store's availability, on the SQL stores: open gives a
// fresh store and what corrupts the identity row u_bad (a raw statement
// through the test's handle, making a column unreadable as the Go type the
// store scans it into). The store's read of it fails in its own code, not
// at the database, and that is internal and not retryable: reported as
// unavailable it would be retried forever and read as an outage.
func RunProgrammingError(t *testing.T, open func(t *testing.T) (s directory.Store, corrupt func(t *testing.T))) {
	t.Run("ScanErrorIsInternal", func(t *testing.T) {
		s, corrupt := open(t)
		ctx := context.Background()
		require.NoError(t, s.PutIdentity(ctx, directory.ManagedIdentity{Subject: "u_bad", Audience: domain.AudienceCustomer, CreatedAt: T0, InvitedAt: T0}))
		corrupt(t)
		_, err := s.GetIdentity(ctx, "u_bad")
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, "internal"), "%v", err)
		assert.False(t, domain.HasCode(err, "unavailable"), "%v", err)
		assert.False(t, domain.IsRetryable(err), "a programming error is never retried: %v", err)
		_, err = s.ListIdentities(ctx)
		assert.True(t, domain.HasCode(err, "internal") && !domain.IsRetryable(err), "%v", err)
		require.NoError(t, s.PutIdentity(ctx, directory.ManagedIdentity{Subject: "u_ok", Audience: domain.AudienceCustomer, CreatedAt: T0, InvitedAt: T0}), "the store is up")
	})
}

// Faulty is a store whose failures a test provokes (the in-memory store).
type Faulty interface {
	directory.Store
	// Unavailable makes every call fail as unavailable (true) or work
	// again (false).
	Unavailable(down bool)
	// FailNext makes the next call of the named method (its Go name, e.g.
	// "PutInvite") fail once with err (unavailable when nil), applying
	// nothing.
	FailNext(op string, err error)
}

// RunFaults runs the failure-mode scenarios on a fresh store from open.
func RunFaults(t *testing.T, open func(t *testing.T) Faulty) {
	t.Run("UnavailableThenBack", func(t *testing.T) { unavailableThenBack(t, open(t)) })
	t.Run("FailNextOnce", func(t *testing.T) { failNextOnce(t, open(t)) })
	t.Run("FailNextEveryMethod", func(t *testing.T) { failNextEveryMethod(t, open(t)) })
}

// A store that is down refuses every call as unavailable and applies
// nothing; back up, it has what it had.
func unavailableThenBack(t *testing.T, s Faulty) {
	ctx := context.Background()
	inv := directory.Invite{Code: "c", Subject: "u_a", Audience: domain.AudienceCustomer, CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}
	require.NoError(t, s.PutInvite(ctx, inv, T0))
	s.Unavailable(true)
	unavailable := func(err error) {
		t.Helper()
		assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
		assert.True(t, domain.As(err).Retryable, "unavailable is worth retrying")
	}
	_, err := s.RedeemInvite(ctx, "c", "Sam", T0.Add(time.Minute))
	unavailable(err)
	_, err = s.GetIdentity(ctx, "u_a")
	unavailable(err)
	_, err = s.ListIdentities(ctx)
	unavailable(err)
	unavailable(s.PutIdentity(ctx, directory.ManagedIdentity{Subject: "u_b"}))
	_, err = s.RevokeIdentity(ctx, "u_a", T0)
	unavailable(err)
	unavailable(s.PutInvite(ctx, directory.Invite{Code: "d", Subject: "u_c", Audience: domain.AudienceCustomer, CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}, T0))

	s.Unavailable(false)
	all, err := s.ListIdentities(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Nil(t, all[0].RedeemedAt)
	m, err := s.RedeemInvite(ctx, "c", "Sam", T0.Add(time.Minute))
	require.NoError(t, err, "the refused redeem left the invite open")
	assert.Equal(t, 1, m.Generation)
}

// FailNext fails the named method's next call once, with the error given;
// other methods work meanwhile, and the call after it works.
func failNextOnce(t *testing.T, s Faulty) {
	ctx := context.Background()
	boom := domain.Internal("injected", errors.New("boom"))
	s.FailNext("PutInvite", boom)
	inv := directory.Invite{Code: "c", Subject: "u_a", Audience: domain.AudienceCustomer, CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}
	err := s.PutInvite(ctx, inv, T0)
	assert.ErrorIs(t, err, boom)
	all, err := s.ListIdentities(ctx)
	require.NoError(t, err, "other methods still work")
	assert.Empty(t, all, "the failed call applied nothing")
	require.NoError(t, s.PutInvite(ctx, inv, T0), "the next call works")

	s.FailNext("RedeemInvite", nil)
	_, err = s.RedeemInvite(ctx, "c", "Sam", T0.Add(time.Minute))
	assert.True(t, domain.HasCode(err, "unavailable"), "no error given: unavailable: %v", err)
	m, err := s.RedeemInvite(ctx, "c", "Sam", T0.Add(time.Minute))
	require.NoError(t, err, "the failed redeem consumed nothing")
	assert.Equal(t, 1, m.Generation)
}

// Every method honors FailNext.
func failNextEveryMethod(t *testing.T, s Faulty) {
	ctx := context.Background()
	inv := directory.Invite{Code: "c", Subject: "u_a", Audience: domain.AudienceCustomer, CreatedAt: T0, ExpiresAt: T0.Add(time.Hour)}
	for op, call := range map[string]func() error{
		"PutIdentity":    func() error { return s.PutIdentity(ctx, directory.ManagedIdentity{Subject: "u_z"}) },
		"GetIdentity":    func() error { _, err := s.GetIdentity(ctx, "u_a"); return err },
		"ListIdentities": func() error { _, err := s.ListIdentities(ctx); return err },
		"RevokeIdentity": func() error { _, err := s.RevokeIdentity(ctx, "u_a", T0); return err },
		"PutInvite":      func() error { return s.PutInvite(ctx, inv, T0) },
		"RedeemInvite":   func() error { _, err := s.RedeemInvite(ctx, "c", "Sam", T0.Add(time.Minute)); return err },
	} {
		s.FailNext(op, nil)
		err := call()
		assert.True(t, domain.HasCode(err, "unavailable"), "%s: %v", op, err)
	}
	_, err := s.GetIdentity(ctx, "u_a")
	assert.True(t, domain.HasCode(err, directory.CodeIdentityNotFound), "nothing was applied: %v", err)
}

// An instant with a sub-microsecond part is read back to the microsecond,
// the finest time Postgres keeps, by every store. The part is below half a
// microsecond, so cutting and rounding agree.
func instantsReadBackToTheMicrosecond(t *testing.T, s directory.Store) {
	ctx := context.Background()
	fine := T0.Add(1234*time.Microsecond + 400*time.Nanosecond)
	cut := T0.Add(1234 * time.Microsecond)
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "code-fine", Subject: "u_fine", Audience: domain.AudienceCustomer,
		CreatedBy: "admin", CreatedAt: fine, ExpiresAt: fine.Add(time.Hour)}, fine))
	got, err := s.GetIdentity(ctx, "u_fine")
	require.NoError(t, err)
	assert.Equal(t, cut, got.CreatedAt, "created_at")
	assert.Equal(t, cut, got.InvitedAt, "invited_at")
	require.NotNil(t, got.InviteExpiresAt)
	assert.Equal(t, cut.Add(time.Hour), *got.InviteExpiresAt, "invite_expires_at")
	red, err := s.RedeemInvite(ctx, "code-fine", "Fine", fine.Add(time.Minute))
	require.NoError(t, err)
	require.NotNil(t, red.RedeemedAt)
	assert.Equal(t, cut.Add(time.Minute), *red.RedeemedAt, "redeemed_at")
	rev, err := s.RevokeIdentity(ctx, "u_fine", fine.Add(time.Hour))
	require.NoError(t, err)
	require.NotNil(t, rev.RevokedAt)
	assert.Equal(t, cut.Add(time.Hour), *rev.RevokedAt, "revoked_at")
}

// A time a read is bounded by is cut the way a stored time is: a value
// written at an instant X with a sub-microsecond part is found by a bound
// equal to X uncut, as the contract's inclusive or exclusive answer says.
func boundsAreCutLikeStoredTimes(t *testing.T, s directory.Store) {
	ctx := context.Background()
	x := T0.Add(time.Hour + 400*time.Nanosecond)
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "code-a", Subject: "u_a", Audience: domain.AudienceCustomer,
		CreatedBy: "admin", CreatedAt: T0, ExpiresAt: x}, T0))
	_, err := s.RedeemInvite(ctx, "code-a", "A", x.Add(-time.Microsecond))
	require.NoError(t, err, "an invite expiring at X redeems a microsecond before it")
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "code-b", Subject: "u_b", Audience: domain.AudienceCustomer,
		CreatedBy: "admin", CreatedAt: T0, ExpiresAt: x}, T0))
	_, err = s.RedeemInvite(ctx, "code-b", "B", x)
	assert.Error(t, err, "and is expired at X")
}
