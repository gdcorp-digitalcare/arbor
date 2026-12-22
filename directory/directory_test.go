package directory_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
)

var mt0 = time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)

func TestPlanInviteCreatesAPendingRowOrReinvitesTheExistingOne(t *testing.T) {
	inv := directory.Invite{Code: "c1", Subject: "u_a", Name: "Sam", Audience: domain.AudienceCustomer, Attributes: map[string]string{"team": "red"}, CreatedBy: "admin", ExpiresAt: mt0.Add(time.Hour)}
	m := directory.PlanInvite(nil, inv, mt0)
	lapses := mt0.Add(time.Hour)
	assert.Equal(t, directory.ManagedIdentity{Subject: "u_a", Name: "Sam", Audience: domain.AudienceCustomer, Attributes: map[string]string{"team": "red"}, CreatedBy: "admin", CreatedAt: mt0, InvitedAt: mt0, InviteExpiresAt: &lapses}, m)

	revoked := mt0.Add(time.Minute)
	m.RevokedAt, m.Generation = &revoked, 2
	inv2 := directory.Invite{Code: "c2", Subject: "u_a", Audience: domain.AudienceEmployee, CreatedBy: "other", ExpiresAt: mt0.Add(2 * time.Hour)}
	again := directory.PlanInvite(&m, inv2, mt0.Add(time.Hour))
	assert.Equal(t, "Sam", again.Name, "an invite without a name keeps the row's")
	assert.Equal(t, "admin", again.CreatedBy, "the creator of the row never changes")
	assert.Equal(t, mt0, again.CreatedAt)
	assert.Equal(t, mt0.Add(time.Hour), again.InvitedAt)
	assert.Equal(t, domain.AudienceEmployee, again.Audience)
	assert.Equal(t, &revoked, again.RevokedAt, "still revoked until redeemed")
	assert.Equal(t, 2, again.Generation)
	require.NotNil(t, again.InviteExpiresAt)
	assert.Equal(t, mt0.Add(2*time.Hour), *again.InviteExpiresAt, "the newest invite's expiry")
}

func TestPlanRedeem(t *testing.T) {
	inv := directory.Invite{Code: "c1", Subject: "u_a", Audience: domain.AudienceCustomer, Attributes: map[string]string{"k": "v"}, ExpiresAt: mt0.Add(time.Hour)}
	cur := directory.PlanInvite(nil, inv, mt0)

	_, _, err := directory.PlanRedeem(inv, cur, "  ", mt0)
	assert.True(t, domain.HasCode(err, "req.invalid"), "the invite left the name empty: the redeemer must pick one: %v", err)

	gotInv, m, err := directory.PlanRedeem(inv, cur, " Sam ", mt0.Add(time.Minute))
	require.NoError(t, err)
	require.NotNil(t, gotInv.RedeemedAt)
	assert.Equal(t, mt0.Add(time.Minute), *gotInv.RedeemedAt)
	assert.Equal(t, "Sam", m.Name)
	assert.Equal(t, 1, m.Generation)
	assert.Equal(t, mt0.Add(time.Minute), *m.RedeemedAt)
	assert.Nil(t, m.RevokedAt)

	_, _, err = directory.PlanRedeem(gotInv, m, "Sam", mt0.Add(2*time.Minute))
	assert.True(t, domain.HasCode(err, directory.CodeInviteRedeemed), "%v", err)

	_, _, err = directory.PlanRedeem(inv, cur, "Sam", mt0.Add(time.Hour))
	assert.True(t, domain.HasCode(err, directory.CodeInviteExpired), "the TTL is enforced at ExpiresAt: %v", err)
	assert.Equal(t, "auth", domain.Category(err))

	named := inv
	named.Name = "Dana"
	_, m, err = directory.PlanRedeem(named, cur, "Someone else", mt0)
	require.NoError(t, err)
	assert.Equal(t, "Dana", m.Name, "the invite's name wins when it set one")

	revoked := mt0
	cur.RevokedAt, cur.Generation = &revoked, 3
	_, m, err = directory.PlanRedeem(inv, cur, "Sam", mt0.Add(time.Minute))
	require.NoError(t, err)
	assert.Nil(t, m.RevokedAt, "a reissue's redeem restores the identity")
	assert.Equal(t, 4, m.Generation, "and retires the tokens of the generation before")
	cur.Name = "Sam"
	_, m, err = directory.PlanRedeem(inv, cur, "", mt0.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, "Sam", m.Name, "a reissue's redeem with no name keeps the one it had")
}

func TestPlanRevoke(t *testing.T) {
	m, err := directory.PlanRevoke(directory.ManagedIdentity{Subject: "u_a"}, mt0)
	require.NoError(t, err)
	require.NotNil(t, m.RevokedAt)
	assert.True(t, m.Revoked())
	_, err = directory.PlanRevoke(m, mt0.Add(time.Minute))
	assert.True(t, domain.HasCode(err, directory.CodeIdentityRevoked), "%v", err)
}

func TestValidateInvite(t *testing.T) {
	require.NoError(t, directory.ValidateInvite("", domain.AudienceCustomer, nil, directory.DefaultInviteTTL))
	require.NoError(t, directory.ValidateInvite("Sam", domain.AudienceEmployee, map[string]string{"scopes": "admin:write", "groups": "rpg-dm"}, 10*time.Minute))

	err := directory.ValidateInvite(strings.Repeat("x", 65), domain.AudienceAnonymous, map[string]string{"Bad Key": "v", "scopes": "root"}, time.Second)
	de := domain.As(err)
	require.NotNil(t, de)
	fields := map[string]bool{}
	for _, d := range de.Details {
		fields[d.Field] = true
	}
	assert.Equal(t, map[string]bool{"name": true, "audience": true, "attributes.Bad Key": true, "attributes.scopes": true, "ttl": true}, fields)
}

// An invite binds any well-formed audience but anonymous (the set is open,
// model.md §4); whether the caller may hand out service is the use case's
// rule (domain.MayAssignAudience).
func TestValidateInvite_OpenAudiences(t *testing.T) {
	for _, a := range []domain.Audience{"dm", "player", domain.AudienceService, domain.AudienceEmployee} {
		assert.NoError(t, directory.ValidateInvite("", a, nil, directory.DefaultInviteTTL), a)
	}
	for a, code := range map[domain.Audience]string{"": "required", domain.AudienceAnonymous: "reserved", "Dungeon Master": "format.audience"} {
		de := domain.As(directory.ValidateInvite("", a, nil, directory.DefaultInviteTTL))
		require.NotNil(t, de, a)
		require.Len(t, de.Details, 1)
		assert.Equal(t, "audience", de.Details[0].Field)
		assert.Equal(t, code, de.Details[0].Code, a)
	}
	require.NoError(t, directory.ValidateInvite("", "dm", map[string]string{"scopes": "sessions:read_all admin:read"}, directory.DefaultInviteTTL), "read_all is a coarse scope an identity may carry")
}

func TestManagedIdentityAsIdentityCarriesAttributeScopes(t *testing.T) {
	m := directory.ManagedIdentity{Subject: "u_a", Audience: domain.AudienceEmployee, Attributes: map[string]string{"scopes": "admin:write bogus admin:write", "bootstrap": "true"}}
	id := m.AsIdentity()
	assert.Equal(t, "u_a", id.Subject)
	assert.Equal(t, domain.AudienceEmployee, id.Audience)
	assert.Equal(t, []string{"admin:write"}, id.Scopes, "known scopes only, once")
	assert.Equal(t, []string{"true"}, id.Attributes["bootstrap"])
}

// The directory keeps one string an attribute; the identity it is at the
// edge carries that string's values as a list (docs/2026-11-11-design-identity.md §5),
// so a row written "rpg-dm, players" admits on either value as before.
func TestManagedIdentityAsIdentitySplitsAttributeValues(t *testing.T) {
	m := directory.ManagedIdentity{Subject: "u_d", Audience: "dm", Attributes: map[string]string{"groups": "rpg-dm, players", "tier": "gold"}}
	id := m.AsIdentity()
	assert.Equal(t, map[string][]string{"groups": {"rpg-dm", "players"}, "tier": {"gold"}}, id.Attributes)
	assert.Equal(t, map[string]string{"groups": "rpg-dm, players", "tier": "gold"}, m.Attributes, "the row is unchanged")
	assert.Nil(t, directory.ManagedIdentity{Subject: "u_e", Audience: "dm"}.AsIdentity().Attributes, "no attributes, none")
}

// A managed identity's display name is its identity's (domain.Identity.Name:
// GET /v1/me's name, a participant row's when the request names none).
func TestManagedIdentityAsIdentityCarriesItsName(t *testing.T) {
	assert.Equal(t, "Dana", directory.ManagedIdentity{Subject: "u_d", Audience: "dm", Name: "Dana"}.AsIdentity().Name)
	assert.Empty(t, directory.ManagedIdentity{Subject: "u_e", Audience: "dm"}.AsIdentity().Name)
}

func TestManagedSubjectAndInviteURL(t *testing.T) {
	assert.Equal(t, "u_3f2a9c1b7d4e4f60", directory.ManagedSubject("3F2A9C1B-7D4E-4F60-9A1B-000000000000"))
	assert.Equal(t, "u_id7", directory.ManagedSubject("id-7"))
	assert.Equal(t, "https://h:8080/ui/join?code=ab-_c", directory.InviteURL("https://h:8080/ui/", "ab-_c"))
}
