package usecase_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The open-audience sweep (model.md §4 "Audiences are the authenticator's
// vocabulary; roles are the app's"): operator status is a scope, any
// well-formed audience is accepted, and a role admits by audience or by an
// attribute the authenticator exposed. A caller opens a session at a root
// when the role map puts them in a role the root's gate admits.

// The admin reads gate on an operator scope, not on the audience employee:
// a dm audience holding admin:read reads settings and prompts; an employee
// holding only the session scopes is refused.
func TestOperatorReadsFollowScopesNotAudience(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, supportManifest)
	_, err := e.putSettings.Do(as(service), envDoc(supportSettings()))
	require.NoError(t, err)

	dm := domain.Identity{Subject: "dana", Audience: "dm", Scopes: []string{domain.ScopeSessionsRead, domain.ScopeAdminRead}}
	plainEmployee := domain.Identity{Subject: "eve", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}}
	prompts := usecase.ListPrompts{Prompts: e.cat}

	_, err = e.getSettings.Do(as(dm), "support")
	assert.NoError(t, err)
	_, err = prompts.Do(as(dm), "support")
	assert.NoError(t, err)
	// plainEmployee holds no admin scope: the route table refuses it the
	// settings and prompts routes (TestRouteAccess)
	_ = plainEmployee
}

// The RPG shape: dm admitted by attribute (groups=rpg-dm), players by
// audience. Settings with open audiences validate; the attribute holder
// self-joins as dm whatever her audience; a player audience cannot.
func TestJoinParticipant_AdmissionByAttribute(t *testing.T) {
	e := newParticipantsEnv(t)
	s := supportSettings()
	s.Roles = map[string][]domain.Admit{
		"customer": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience("player")},
		"observer": {domain.AdmitAttr("groups", "rpg-dm")},
		"staff":    {domain.AdmitAttr("groups", "rpg-dm")},
	}
	s.Version = 1
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err, "dm and player are well-formed audiences")
	e.revise(t, "support")

	res := e.createSupport(t, domain.Identity{Subject: "u_sam", Audience: "player"})
	sid := res.Session.ID
	assert.Equal(t, "customer", res.Session.Participants[0].Role)
	e.clock.Advance(time.Minute)

	dana := domain.Identity{Subject: "u_dana", Audience: domain.AudienceCustomer, Attributes: map[string][]string{"groups": {"players", "rpg-dm"}}}
	p, err := call(as(dana), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer"})
	require.NoError(t, err, "the attribute admits her")
	assert.Equal(t, domain.AudienceCustomer, p.Audience, "a participant keeps the caller's own audience")

	_, err = call(as(domain.Identity{Subject: "u_pat", Audience: "player"}), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer"})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "player carries no rpg-dm attribute")

	// Inviting into a role admitted by attribute only: no audience to
	// default to, so the inviter names one.
	_, err = call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "u_gm"})
	assert.Equal(t, []string{"audience:required"}, codesOf(err))
	g, err := call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "u_gm", Audience: "dm"})
	require.NoError(t, err)
	assert.Equal(t, domain.Audience("dm"), g.Audience)

	ses, err := e.coord.GetSession(t.Context(), sid)
	require.NoError(t, err)
	m, err := domain.ParseManifest([]byte(supportManifest))
	require.NoError(t, err)
	roles := domain.SessionRoles(ses, m)
	assert.Equal(t, []domain.Admit{domain.AdmitAttr("groups", "rpg-dm")}, roles["staff"].Admits)
}

// A managed identity whose row is written "rpg-dm, players" is, at the
// edge, an identity carrying both values (directory's AsIdentity), and is
// admitted exactly as when the identity's attribute was one string split at
// the match (docs/2026-11-11-design-identity.md §5): she opens as the staff member by
// attribute and joins as an observer by it.
func TestManagedIdentityWithSeveralValuesAdmittedAsBefore(t *testing.T) {
	e := newParticipantsEnv(t)
	s := supportSettings()
	s.Roles = map[string][]domain.Admit{
		"customer": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience("player")},
		"observer": {domain.AdmitAttr("groups", "rpg-dm")},
		"staff":    {domain.AdmitAttr("groups", "rpg-dm")},
	}
	s.Version = 1
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	e.revise(t, "support")

	dana := directory.ManagedIdentity{Subject: "u_dana", Audience: "dm", Attributes: map[string]string{"groups": "rpg-dm, players"}}.AsIdentity()
	res := e.createSupport(t, dana)
	assert.Equal(t, "staff", res.Session.Participants[0].Role, "by attribute, one of the row's two values")
	sid := res.Session.ID

	sam := directory.ManagedIdentity{Subject: "u_sam", Audience: domain.AudienceCustomer, Attributes: map[string]string{"groups": "players,rpg-dm"}}.AsIdentity()
	_, err = call(as(sam), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer"})
	require.NoError(t, err, "the second of a comma-separated row admits him")

	pat := directory.ManagedIdentity{Subject: "u_pat", Audience: domain.AudienceCustomer, Attributes: map[string]string{"groups": "players rpg-dm-old"}}.AsIdentity()
	_, err = call(as(pat), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer"})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "a prefix is not a member")
}

// The reserved service audience is handed out only by a service or an
// admin:write holder: a grant holder of another audience (an observer,
// whose role's may is session.grant) may invite with any other audience,
// never service.
func TestJoinParticipant_ServiceAudienceIsReserved(t *testing.T) {
	e := newParticipantsEnv(t)
	e.publishManifest(t, strings.Replace(supportManifest, `"observer": {"max": 3}`, `"observer": {"max": 3, "may": ["session.grant"]}`, 1))
	s := supportSettings()
	s.Roles["observer"] = append(s.Roles["observer"], domain.AdmitAudience("partner"))
	s.Version = 1
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	e.revise(t, "support")
	res := e.createSupport(t, customer)
	sid := res.Session.ID
	holder := domain.Identity{Subject: "holder", Audience: "partner", Scopes: []string{domain.ScopeSessionsWrite}}
	_, err = call(as(holder), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer"})
	require.NoError(t, err, "the holder joins as an observer")

	_, err = call(as(holder), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "bot", Audience: domain.AudienceService})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err))
	_, err = call(as(holder), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "g-1", Audience: "dm"})
	assert.NoError(t, err, "any other well-formed audience")
	_, err = call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "bot", Audience: domain.AudienceService})
	assert.NoError(t, err, "a service may")
}

// An invite binds any well-formed audience; service only by a caller that
// may hand it out.
func TestInviteIdentity_OpenAudiences(t *testing.T) {
	r := newIdentityRig()
	inv, err := r.invite.Do(adminCtx, usecase.InviteIdentityCmd{Name: "Dana", Audience: "dm", Attributes: map[string]string{"groups": "rpg-dm"}})
	require.NoError(t, err)
	assert.Equal(t, domain.Audience("dm"), inv.Audience)

	readOnly := domain.WithIdentity(t.Context(), domain.Identity{Subject: "u_ro", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead}})
	_, err = r.invite.Do(readOnly, usecase.InviteIdentityCmd{Audience: domain.AudienceService})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err))
	_, err = r.invite.Do(adminCtx, usecase.InviteIdentityCmd{Audience: domain.AudienceAnonymous})
	assert.True(t, domain.HasCode(err, "req.invalid"), "got %v", err)
}

// The open rule on the role map: a caller opens at a root as the first
// role its gate admits that the role map puts them in, by audience or by
// an attribute; a caller the map puts in none of them is refused, naming
// the role.
func TestCreateSession_OpensAsTheFirstServedRoleTheMapAdmits(t *testing.T) {
	e := newParticipantsEnv(t)
	s := supportSettings()
	s.Roles = map[string][]domain.Admit{
		"customer": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience("player")},
		"staff":    {domain.AdmitAttr("groups", "rpg-dm")},
	}
	s.Version = 1
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	e.revise(t, "support")

	res := e.createSupport(t, domain.Identity{Subject: "u_sam", Audience: "player"})
	assert.Equal(t, "customer", res.Session.Participants[0].Role, "by audience")

	res = e.createSupport(t, domain.Identity{Subject: "u_dana", Audience: "dm", Attributes: map[string][]string{"groups": {"rpg-dm"}}})
	assert.Equal(t, "staff", res.Session.Participants[0].Role, "by attribute: customer does not admit dm")

	_, err = e.create.Do(as(domain.Identity{Subject: "u_pat", Audience: "dm"}), usecase.CreateSessionCmd{App: "support"})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "the map puts her in no role the root's gate admits")
	var found bool
	for _, d := range domain.As(err).Details {
		if d.Field == "role" && d.Code == "not_admitted" {
			found = true
		}
	}
	assert.True(t, found, "the refusal names the roles: %v", err)
}
