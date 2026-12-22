package domain_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

func TestIdentityFrom_DefaultsToAnonymous(t *testing.T) {
	id := domain.IdentityFrom(context.Background())
	assert.True(t, id.IsAnonymous())
	assert.Equal(t, domain.AudienceAnonymous, id.Audience)
	assert.Equal(t, domain.Anonymous(), id)
}

func TestIdentityFrom_RoundTripsThroughContext(t *testing.T) {
	want := domain.Identity{Subject: "cust-123", Audience: domain.AudienceCustomer, Scopes: []string{"sessions:write"}}
	ctx := domain.WithIdentity(context.Background(), want)
	assert.Equal(t, want, domain.IdentityFrom(ctx))
	assert.False(t, domain.IdentityFrom(ctx).IsAnonymous())
}

func TestIdentity_HasScope(t *testing.T) {
	id := domain.Identity{Subject: "svc", Audience: domain.AudienceService, Scopes: []string{"admin:read"}}
	assert.True(t, id.HasScope("admin:read"))
	assert.False(t, id.HasScope("admin:write"))
	assert.False(t, domain.Anonymous().HasScope("anything"))
}

// The app's door (docs/2026-11-06-design-exposure.md D1): the role map admits the
// caller to a role an exposed root admits (anonymous only when an admit
// names it), and the anonymous rule is derived from the map.
func TestSettings_OpenThroughTheDoor(t *testing.T) {
	m := domain.Manifest{App: "app", Roots: []string{"front"}, Agents: map[string]domain.AgentDef{"front": {}},
		Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front"}}}}
	cases := []struct {
		name     string
		identity domain.Identity
		allowed  []domain.Audience
		wantCode string
	}{
		{"anonymous allowed on anonymous agent", domain.Anonymous(), []domain.Audience{domain.AudienceAnonymous, domain.AudienceCustomer}, ""},
		{"anonymous on customer-only agent is unauthenticated", domain.Anonymous(), []domain.Audience{domain.AudienceCustomer}, domain.CodeUnauthenticated},
		{"customer on customer agent ok", domain.Identity{Subject: "c", Audience: domain.AudienceCustomer}, []domain.Audience{domain.AudienceCustomer}, ""},
		{"customer on employee agent is forbidden", domain.Identity{Subject: "c", Audience: domain.AudienceCustomer}, []domain.Audience{domain.AudienceEmployee}, domain.CodeForbidden},
		{"service on employee agent is forbidden", domain.Identity{Subject: "s", Audience: domain.AudienceService}, []domain.Audience{domain.AudienceEmployee}, domain.CodeForbidden},
		{"authenticated admits any signed-in caller", domain.Identity{Subject: "s", Audience: domain.AudienceService}, []domain.Audience{domain.AudienceAuthenticated}, ""},
		{"authenticated is not anonymous", domain.Anonymous(), []domain.Audience{domain.AudienceAuthenticated}, domain.CodeUnauthenticated},
		{"an empty role map denies everyone", domain.Identity{Subject: "e", Audience: domain.AudienceEmployee}, nil, domain.CodeForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			admits := []domain.Admit{}
			for _, a := range tc.allowed {
				admits = append(admits, domain.AdmitAudience(a))
			}
			s := domain.AppSettings{App: "app", Roles: map[string][]domain.Admit{"user": admits}}
			_, err := s.OpenRole(m, "front", tc.identity)
			if tc.wantCode == "" {
				assert.NoError(t, err)
				return
			}
			assert.Equal(t, tc.wantCode, domain.CodeOf(err))
		})
	}
}

// The audience set is open (model.md §4): any id matching
// ^[a-z][a-z0-9_-]{0,31}$; anonymous and service are the two reserved names.
func TestAudience_WellFormedAndReserved(t *testing.T) {
	for _, a := range []domain.Audience{"dm", "player", "customer", "employee", "anonymous", "service", "a", "x_1-y", "abcdefghijklmnopqrstuvwxyz012345"} {
		assert.True(t, domain.ValidAudience(a), a)
		assert.Nil(t, domain.AudienceDetail("audience", a), a)
	}
	for _, a := range []domain.Audience{"", "DM", "1dm", "-dm", "d m", "dm!", "abcdefghijklmnopqrstuvwxyz0123456", "player,dm"} {
		assert.False(t, domain.ValidAudience(a), a)
		d := domain.AudienceDetail("audiences[0]", a)
		if assert.NotNil(t, d, a) {
			assert.Equal(t, "audiences[0]", d.Field)
			assert.Equal(t, "format.audience", d.Code)
		}
	}
	assert.True(t, domain.AudienceAnonymous.Reserved())
	assert.True(t, domain.AudienceService.Reserved())
	for _, a := range []domain.Audience{"employee", "customer", "dm"} {
		assert.False(t, a.Reserved(), a)
	}
}

// What a caller is, is read from its audience's reserved name (service) and
// its scopes (sessions:read_all: an operator), never from any other
// audience string. The admin-class scopes are the route table's coarse
// grants, not a kind.
func TestKindOfFromScopes(t *testing.T) {
	for name, tc := range map[string]struct {
		id   domain.Identity
		kind domain.CallerKind
	}{
		"employee with no scopes":           {domain.Identity{Subject: "e", Audience: domain.AudienceEmployee}, domain.CallerOutsider},
		"service with no scopes":            {domain.Identity{Subject: "s", Audience: domain.AudienceService}, domain.CallerService},
		"dm with admin:read and read_all":   {domain.Identity{Subject: "d", Audience: "dm", Scopes: []string{domain.ScopeAdminRead, domain.ScopeSessionsReadAll}}, domain.CallerOperator},
		"customer with admin:write":         {domain.Identity{Subject: "c", Audience: domain.AudienceCustomer, Scopes: []string{domain.ScopeAdminWrite}}, domain.CallerOutsider},
		"read_all alone":                    {domain.Identity{Subject: "c", Audience: "auditor", Scopes: []string{domain.ScopeSessionsReadAll}}, domain.CallerOperator},
		"session scopes only":               {domain.Identity{Subject: "c", Audience: "player", Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}}, domain.CallerOutsider},
		"anonymous holding operator scopes": {domain.Identity{Subject: "session:x", Audience: domain.AudienceAnonymous, Scopes: domain.CoarseScopes()}, domain.CallerOutsider},
	} {
		assert.Equal(t, tc.kind, domain.KindOf(tc.id, false), name)
	}
	assert.Equal(t, domain.CallerParticipant, domain.KindOf(domain.Identity{Subject: "c", Audience: "player"}, true))
	assert.Equal(t, domain.CallerParticipant, domain.KindOf(domain.Identity{Subject: "session:x", Audience: domain.AudienceAnonymous}, true), "the anonymous creator is a participant")

	svc := domain.ServiceIdentity("arbor-node")
	assert.Equal(t, domain.AudienceService, svc.Audience)
	assert.Equal(t, domain.CallerService, domain.KindOf(svc, false))
}

// Naming someone else's audience: well formed; service only by a service or
// an admin:write holder.
func TestMayAssignAudience(t *testing.T) {
	player := domain.Identity{Subject: "p", Audience: "player", Scopes: []string{domain.ScopeSessionsWrite}}
	admin := domain.Identity{Subject: "a", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminWrite}}
	svc := domain.Identity{Subject: "s", Audience: domain.AudienceService}
	assert.NoError(t, domain.MayAssignAudience(player, "audience", "dm"))
	assert.NoError(t, domain.MayAssignAudience(player, "audience", domain.AudienceAnonymous))
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(domain.MayAssignAudience(player, "audience", domain.AudienceService)))
	assert.NoError(t, domain.MayAssignAudience(admin, "audience", domain.AudienceService))
	assert.NoError(t, domain.MayAssignAudience(svc, "audience", domain.AudienceService))
	err := domain.MayAssignAudience(admin, "audience", "Not Ok")
	assert.True(t, domain.HasCode(err, "req.invalid"), "got %v", err)
}

// identities:write (F2) is implied by admin:write, and bounds what its
// holder hands out to what it holds itself.
func TestIdentitiesWriteScope(t *testing.T) {
	admin := domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminWrite}}
	minter := domain.Identity{Subject: "svc", Audience: "invites", Scopes: []string{domain.ScopeIdentitiesWrite, domain.ScopeSessionsRead}}
	reader := domain.Identity{Subject: "viewer", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead}}
	assert.True(t, admin.Holds(domain.ScopeIdentitiesWrite))
	assert.True(t, minter.Holds(domain.ScopeIdentitiesWrite))
	assert.False(t, reader.Holds(domain.ScopeIdentitiesWrite))
	assert.False(t, minter.Holds(domain.ScopeAdminWrite), "the narrow scope implies nothing wider")
	assert.Contains(t, domain.CoarseScopes(), domain.ScopeIdentitiesWrite)

	assert.NoError(t, domain.MayHandOut(admin, []string{domain.ScopeAdminWrite}), "admin:write hands out anything")
	assert.NoError(t, domain.MayHandOut(minter, []string{domain.ScopeSessionsRead}))
	err := domain.MayHandOut(minter, []string{domain.ScopeSessionsRead, domain.ScopeAdminRead})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.Contains(t, err.Error(), domain.ScopeAdminRead, "the refusal names what the caller lacks")
}
