package usecase_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// meManifestJSON is a one-root app with two participant roles: customer
// self-joins (principal, max 1), staff is invited only (max 2).
const meManifestJSON = `{
  "app": "meapp",
  "session": {"roles": {
    "customer": {"max": 1, "principal": true},
    "staff": {"max": 2, "join": "invite"}
  }, "exposed": ["front"]},
  "roots": ["front"],
  "agents": {
    "front": {"modules": {}, "participants": ["customer", "staff"]}
  }
}`

// meSettings pins customer self-join to anonymous/customer and staff
// self-join to employee (moot: staff's join mode is invite); only a service
// caller holds session.grant.
func meSettings() domain.AppSettings {
	return domain.AppSettings{
		App: "meapp",
		Roles: map[string][]domain.Admit{
			"customer": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)},
			"staff":    {domain.AdmitAudience(domain.AudienceEmployee)},
		},
	}
}

// createMeApp publishes meapp and creates a session as id.
func (e *env) createMeApp(t *testing.T, id domain.Identity) usecase.CreateSessionResult {
	t.Helper()
	e.publishManifest(t, meManifestJSON)
	_, err := e.putSettings.Do(as(service), envDoc(meSettings()))
	require.NoError(t, err)
	e.revise(t, "meapp")
	res, err := e.create.Do(as(id), usecase.CreateSessionCmd{App: "meapp"})
	require.NoError(t, err)
	return res
}

// GetSession's Me is the caller's own view (model.md §4 "Participants",
// the UI composer's gate): what the UI showed as a working composer that
// failed only on send, found live (2026-10-03), is what Me now answers
// ahead of time.

// A participant sees post:true (and tail, from front admitting customer)
// and no way in, because they are already in.
func TestGetSession_Me_Participant(t *testing.T) {
	e := newEnv(t)
	res := e.createMeApp(t, customer)
	got, err := call0(as(customer), e.get.Coord, res.Session.ID, e.get.Do)
	require.NoError(t, err)
	require.NotNil(t, got.Me.Participant)
	assert.Equal(t, "customer", got.Me.Participant.Role)
	assert.True(t, got.Me.May.Post)
	assert.True(t, got.Me.May.Tail)
	assert.Empty(t, got.Me.Join)
}

// An operator holding only session.grant (no participation) sees post:false
// and the one role still open: staff, by invite (customer is full; staff's
// join mode is invite regardless of audience).
func TestGetSession_Me_GrantHolderOnly(t *testing.T) {
	e := newEnv(t)
	res := e.createMeApp(t, customer)
	got, err := call0(as(service), e.get.Coord, res.Session.ID, e.get.Do)
	require.NoError(t, err)
	assert.Nil(t, got.Me.Participant)
	assert.False(t, got.Me.May.Post)
	assert.True(t, got.Me.May.Grant)
	assert.Equal(t, []domain.JoinOption{{Role: "staff", How: domain.ParticipantJoinInvite}}, got.Me.Join)
}

// The creator of a single-participant app (no participants section: the
// implicit "user" role) sees post:true and join:[] — the role is already
// full, and they already hold it.
func TestGetSession_Me_SingleParticipantCreator(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	got, err := call0(as(customer), e.get.Coord, created.Session.ID, e.get.Do)
	require.NoError(t, err)
	require.NotNil(t, got.Me.Participant)
	assert.Equal(t, domain.ImplicitParticipantRole, got.Me.Participant.Role)
	assert.True(t, got.Me.May.Post)
	assert.Empty(t, got.Me.Join)
}

// Roles carries every role the manifest declares, joined with the
// audiences the session pinned for each at creation: what an
// inviter uses to pick an admitted audience for a role (model.md §4
// "Participants").
func TestGetSession_Roles(t *testing.T) {
	e := newEnv(t)
	res := e.createMeApp(t, customer)
	got, err := call0(as(customer), e.get.Coord, res.Session.ID, e.get.Do)
	require.NoError(t, err)
	assert.Equal(t, map[string]domain.SessionRole{
		"customer": {Max: 1, Principal: true, Join: domain.ParticipantJoinSelf, Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)}},
		"staff":    {Max: 2, Join: domain.ParticipantJoinInvite, Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)}},
	}, got.Roles)
}

// An app with no participants section gets the implicit "user" role,
// admitted the manifest's audiences (no settings pinned its own, a v1 app).
func TestGetSession_Roles_Implicit(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	got, err := call0(as(customer), e.get.Coord, created.Session.ID, e.get.Do)
	require.NoError(t, err)
	assert.Equal(t, map[string]domain.SessionRole{
		domain.ImplicitParticipantRole: {Max: 1, Principal: true, Join: domain.ParticipantJoinSelf, Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)}},
	}, got.Roles)
}
