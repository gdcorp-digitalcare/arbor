package usecase_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	dirmem "github.com/loaapp/arbor/directory/store/memory"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

type identityRig struct {
	store   *dirmem.Store
	clock   *memory.Clock
	invite  usecase.InviteIdentity
	redeem  usecase.RedeemInvite
	revoke  usecase.RevokeIdentity
	reissue usecase.ReissueIdentity
	list    usecase.ListIdentities
	boot    usecase.Bootstrap
	minted  []directory.ManagedIdentity
}

type fakeMinter struct{ r *identityRig }

func (f fakeMinter) MintIdentityToken(_ context.Context, m directory.ManagedIdentity) (string, error) {
	f.r.minted = append(f.r.minted, m)
	return fmt.Sprintf("tok-%s-%d", m.Subject, m.Generation), nil
}

func newIdentityRig() *identityRig {
	r := &identityRig{store: dirmem.New(), clock: memory.NewClock(T0)}
	ids := memory.NewIDGen("id")
	n := 0
	codes := func() (string, error) { n++; return fmt.Sprintf("code-%d", n), nil }
	r.invite = usecase.InviteIdentity{Identities: r.store, Clock: r.clock, IDs: ids, Codes: codes}
	r.redeem = usecase.RedeemInvite{Identities: r.store, Clock: r.clock, Tokens: fakeMinter{r}}
	r.revoke = usecase.RevokeIdentity{Identities: r.store, Clock: r.clock}
	r.reissue = usecase.ReissueIdentity{Identities: r.store, Clock: r.clock, Codes: codes}
	r.list = usecase.ListIdentities{Identities: r.store}
	r.boot = usecase.Bootstrap{Identities: r.store, Clock: r.clock, IDs: ids, Codes: codes}
	return r
}

var adminCtx = domain.WithIdentity(context.Background(), domain.Identity{Subject: "u_admin", Audience: domain.AudienceEmployee, Scopes: employeeScopes})

func TestInviteIdentityRedeemAndList(t *testing.T) {
	r := newIdentityRig()
	inv, err := r.invite.Do(adminCtx, usecase.InviteIdentityCmd{Audience: domain.AudienceCustomer, Attributes: map[string]string{"groups": "players"}})
	require.NoError(t, err)
	assert.Equal(t, "code-1", inv.Code)
	assert.Equal(t, "u_id1", inv.Subject, "pre-assigned: u_ and a short id")
	assert.Equal(t, "u_admin", inv.CreatedBy, "created_by is the caller")
	assert.Equal(t, T0.Add(directory.DefaultInviteTTL), inv.ExpiresAt, "24h by default")

	all, err := r.list.Do(adminCtx)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Nil(t, all[0].RedeemedAt, "pending until redeemed")
	assert.Equal(t, T0, all[0].InvitedAt)

	// anyone holding the code redeems it; the name is theirs when the invite left it empty
	r.clock.Advance(time.Minute)
	res, err := r.redeem.Do(context.Background(), usecase.RedeemInviteCmd{Code: "code-1", Name: " Sam "})
	require.NoError(t, err)
	assert.Equal(t, "tok-u_id1-1", res.Token)
	assert.Equal(t, "Sam", res.Identity.Name)
	assert.Equal(t, domain.AudienceCustomer, res.Identity.Audience)
	assert.Equal(t, map[string]string{"groups": "players"}, res.Identity.Attributes)

	_, err = r.redeem.Do(context.Background(), usecase.RedeemInviteCmd{Code: "code-1", Name: "Again"})
	assert.True(t, domain.HasCode(err, directory.CodeInviteRedeemed), "%v", err)
	_, err = r.redeem.Do(context.Background(), usecase.RedeemInviteCmd{Code: "nope"})
	assert.True(t, domain.HasCode(err, directory.CodeInviteNotFound), "%v", err)
	_, err = r.redeem.Do(context.Background(), usecase.RedeemInviteCmd{Code: " "})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

func TestInviteIdentityValidatesAndNeedsAnOperator(t *testing.T) {
	r := newIdentityRig()
	_, err := r.invite.Do(adminCtx, usecase.InviteIdentityCmd{Audience: domain.AudienceAnonymous})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = r.invite.Do(adminCtx, usecase.InviteIdentityCmd{Audience: domain.AudienceCustomer, TTL: time.Second})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = r.invite.Do(adminCtx, usecase.InviteIdentityCmd{Audience: domain.AudienceCustomer, Attributes: map[string]string{"scopes": "root"}})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	// that it needs an operator is the route table's (identities.*:
	// operators admin:read / admin:write)
}

func TestRedeemEnforcesTheTTL(t *testing.T) {
	r := newIdentityRig()
	_, err := r.invite.Do(adminCtx, usecase.InviteIdentityCmd{Name: "Dana", Audience: domain.AudienceEmployee, TTL: 10 * time.Minute})
	require.NoError(t, err)
	r.clock.Advance(10 * time.Minute)
	_, err = r.redeem.Do(context.Background(), usecase.RedeemInviteCmd{Code: "code-1"})
	assert.True(t, domain.HasCode(err, directory.CodeInviteExpired), "%v", err)
}

// Reissue revokes (which drops the open invites, so it comes first) and
// mints the invite; a failed invite write puts the identity back as it was
// rather than leaving it revoked with no invite to redeem, and the retry
// succeeds.
func TestReissueFailureNeverLeavesTheIdentityRevokedWithNoInvite(t *testing.T) {
	r := newIdentityRig()
	_, err := r.invite.Do(adminCtx, usecase.InviteIdentityCmd{Name: "DM", Audience: domain.AudienceEmployee})
	require.NoError(t, err)
	_, err = r.redeem.Do(context.Background(), usecase.RedeemInviteCmd{Code: "code-1"})
	require.NoError(t, err)

	r.store.FailNext(dirmem.OpPutInvite, domain.Unavailable("directory down", nil))
	_, err = r.reissue.Do(adminCtx, usecase.ReissueIdentityCmd{Subject: "u_id1"})
	require.Error(t, err)
	m, err := r.store.GetIdentity(adminCtx, "u_id1")
	require.NoError(t, err)
	assert.False(t, m.Revoked(), "the invite write failed: the identity is as it was")

	r.store.FailNext(dirmem.OpRevokeIdentity, domain.Unavailable("directory down", nil))
	_, err = r.reissue.Do(adminCtx, usecase.ReissueIdentityCmd{Subject: "u_id1"})
	require.Error(t, err)
	m, err = r.store.GetIdentity(adminCtx, "u_id1")
	require.NoError(t, err)
	assert.False(t, m.Revoked(), "the revoke failed: still live")

	inv, err := r.reissue.Do(adminCtx, usecase.ReissueIdentityCmd{Subject: "u_id1"})
	require.NoError(t, err, "the retry succeeds")
	res, err := r.redeem.Do(context.Background(), usecase.RedeemInviteCmd{Code: inv.Code})
	require.NoError(t, err)
	assert.Equal(t, 2, res.Identity.Generation)
}

func TestRevokeAndReissue(t *testing.T) {
	r := newIdentityRig()
	_, err := r.invite.Do(adminCtx, usecase.InviteIdentityCmd{Name: "DM", Audience: domain.AudienceEmployee, Attributes: map[string]string{"groups": "rpg-dm"}})
	require.NoError(t, err)
	_, err = r.redeem.Do(context.Background(), usecase.RedeemInviteCmd{Code: "code-1"})
	require.NoError(t, err)

	r.clock.Advance(time.Hour)
	m, err := r.revoke.Do(adminCtx, "u_id1")
	require.NoError(t, err)
	assert.Equal(t, T0.Add(time.Hour), *m.RevokedAt)
	_, err = r.revoke.Do(adminCtx, "u_id1")
	assert.True(t, domain.HasCode(err, directory.CodeIdentityRevoked), "%v", err)
	_, err = r.revoke.Do(adminCtx, "u_nobody")
	assert.True(t, domain.HasCode(err, directory.CodeIdentityNotFound), "%v", err)

	// reissuing a revoked identity is a fresh invite for the same subject, name, audience and attributes
	inv, err := r.reissue.Do(adminCtx, usecase.ReissueIdentityCmd{Subject: "u_id1"})
	require.NoError(t, err)
	assert.Equal(t, "u_id1", inv.Subject)
	assert.Equal(t, "DM", inv.Name)
	assert.Equal(t, domain.AudienceEmployee, inv.Audience)
	assert.Equal(t, map[string]string{"groups": "rpg-dm"}, inv.Attributes)
	res, err := r.redeem.Do(context.Background(), usecase.RedeemInviteCmd{Code: inv.Code})
	require.NoError(t, err)
	assert.Equal(t, 2, res.Identity.Generation)
	assert.Nil(t, res.Identity.RevokedAt)

	// reissuing a live identity revokes it first
	inv, err = r.reissue.Do(adminCtx, usecase.ReissueIdentityCmd{Subject: "u_id1"})
	require.NoError(t, err)
	got, err := r.store.GetIdentity(context.Background(), "u_id1")
	require.NoError(t, err)
	assert.NotNil(t, got.RevokedAt, "the old tokens stop at once, not at the redeem")
	assert.NotEmpty(t, inv.Code)

	_, err = r.reissue.Do(adminCtx, usecase.ReissueIdentityCmd{Subject: "u_nobody"})
	assert.True(t, domain.HasCode(err, directory.CodeIdentityNotFound), "%v", err)
}

func TestBootstrapMintsOnlyOnAnEmptyStoreUnlessForced(t *testing.T) {
	r := newIdentityRig()
	inv, minted, err := r.boot.Do(context.Background(), false)
	require.NoError(t, err)
	require.True(t, minted)
	assert.Equal(t, domain.AudienceEmployee, inv.Audience)
	assert.Equal(t, map[string]string{"bootstrap": "true", "scopes": "admin:write sessions:read_all"}, inv.Attributes,
		"read_all: the first admin reads any session whatever the deployment's operator audiences")
	assert.Equal(t, T0.Add(10*time.Minute), inv.ExpiresAt)
	assert.Equal(t, usecase.BootstrapCreator, inv.CreatedBy)

	_, minted, err = r.boot.Do(context.Background(), false)
	require.NoError(t, err)
	assert.False(t, minted, "an identity exists (even pending): no second setup URL")

	again, minted, err := r.boot.Do(context.Background(), true)
	require.NoError(t, err)
	assert.True(t, minted, "admin bootstrap forces one")
	assert.NotEqual(t, inv.Subject, again.Subject)

	res, err := r.redeem.Do(context.Background(), usecase.RedeemInviteCmd{Code: again.Code, Name: "Owner"})
	require.NoError(t, err)
	assert.Equal(t, []string{domain.ScopeAdminWrite, domain.ScopeSessionsReadAll}, res.Identity.AsIdentity().Scopes)
}

func TestWhoAmI(t *testing.T) {
	r := newIdentityRig()
	_, err := r.invite.Do(adminCtx, usecase.InviteIdentityCmd{Name: "Sam", Audience: domain.AudienceCustomer})
	require.NoError(t, err)
	_, err = r.redeem.Do(context.Background(), usecase.RedeemInviteCmd{Code: "code-1"})
	require.NoError(t, err)

	who := usecase.WhoAmI{Identities: r.store}
	m, err := who.Do(domain.WithIdentity(context.Background(), domain.Identity{Subject: "u_id1", Audience: domain.AudienceCustomer}))
	require.NoError(t, err)
	require.NotNil(t, m)
	assert.Equal(t, "Sam", m.Name)

	for _, id := range []domain.Identity{domain.Anonymous(), {Subject: "alice", Audience: domain.AudienceEmployee}, {Subject: "u_ghost", Audience: domain.AudienceCustomer}} {
		m, err = who.Do(domain.WithIdentity(context.Background(), id))
		require.NoError(t, err)
		assert.Nil(t, m, id.Subject)
	}
	m, err = usecase.WhoAmI{}.Do(domain.WithIdentity(context.Background(), domain.Identity{Subject: "u_id1", Audience: domain.AudienceCustomer}))
	require.NoError(t, err)
	assert.Nil(t, m, "no managed identities on this node")
}
