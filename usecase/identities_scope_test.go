package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// identities:write (F2): a service that mints invites holds a scope
// narrower than admin:write, and hands out only what it holds itself: an
// invitee's scopes (its audience's, by the deployment's table, and its
// scopes attribute) must all be the caller's, or the call is forbidden.
// Revoking and reissuing an identity follow the same rule, so the narrow
// scope cannot take over an operator's identity either.
func TestIdentitiesWriteHandsOutOnlyWhatItHolds(t *testing.T) {
	r := newIdentityRig()
	table := auth.DefaultScopes()
	r.invite.Audiences, r.revoke.Audiences, r.reissue.Audiences = table, table, table
	minter := domain.WithIdentity(context.Background(), domain.Identity{Subject: "svc-invites", Audience: "invites",
		Scopes: append(auth.UserScopes(), domain.ScopeIdentitiesWrite)})

	inv, err := r.invite.Do(minter, usecase.InviteIdentityCmd{Audience: domain.AudienceCustomer, Attributes: map[string]string{"groups": "players"}})
	require.NoError(t, err, "a customer holds the user scopes, which the minter holds")
	assert.Equal(t, "svc-invites", inv.CreatedBy)

	for name, cmd := range map[string]usecase.InviteIdentityCmd{
		"an operator audience":          {Audience: domain.AudienceEmployee},
		"the service audience":          {Audience: domain.AudienceService},
		"a scopes attribute it lacks":   {Audience: domain.AudienceCustomer, Attributes: map[string]string{directory.AttrScopes: domain.ScopeAdminRead}},
		"its own scope, admin:write":    {Audience: domain.AudienceCustomer, Attributes: map[string]string{directory.AttrScopes: domain.ScopeAdminWrite}},
		"sessions:read_all as an extra": {Audience: "player", Attributes: map[string]string{directory.AttrScopes: domain.ScopeSessionsReadAll}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := r.invite.Do(minter, cmd)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
		})
	}
	// handing out identities:write itself is handing out what it holds
	_, err = r.invite.Do(minter, usecase.InviteIdentityCmd{Audience: "invites", Attributes: map[string]string{directory.AttrScopes: domain.ScopeIdentitiesWrite}})
	require.NoError(t, err)

	// an operator's identity, invited by an admin, is out of the minter's reach
	op, err := r.invite.Do(adminWriteCtx(), usecase.InviteIdentityCmd{Audience: domain.AudienceEmployee})
	require.NoError(t, err)
	_, err = r.reissue.Do(minter, usecase.ReissueIdentityCmd{Subject: op.Subject})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "reissue: %v", err)
	_, err = r.revoke.Do(minter, op.Subject)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "revoke: %v", err)
	// the customer it invited is its to revoke and reissue
	_, err = r.revoke.Do(minter, inv.Subject)
	require.NoError(t, err)
	_, err = r.reissue.Do(minter, usecase.ReissueIdentityCmd{Subject: inv.Subject})
	require.NoError(t, err)
}

// admin:write hands out anything, as before; a use case wired with no
// table refuses a narrower caller, since it cannot tell what an audience
// holds.
func TestAdminWriteHandsOutAnythingAndNoTableRefusesTheNarrowScope(t *testing.T) {
	r := newIdentityRig()
	_, err := r.invite.Do(adminWriteCtx(), usecase.InviteIdentityCmd{Audience: domain.AudienceService, Attributes: map[string]string{directory.AttrScopes: domain.ScopeAdminWrite}})
	require.NoError(t, err)
	minter := domain.WithIdentity(context.Background(), domain.Identity{Subject: "svc", Audience: "invites", Scopes: append(auth.UserScopes(), domain.ScopeIdentitiesWrite)})
	_, err = r.invite.Do(minter, usecase.InviteIdentityCmd{Audience: domain.AudienceCustomer})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}

func adminWriteCtx() context.Context {
	return domain.WithIdentity(context.Background(), domain.Identity{Subject: "u_admin", Audience: domain.AudienceEmployee,
		Scopes: []string{domain.ScopeAdminWrite, domain.ScopeSessionsReadAll}})
}
