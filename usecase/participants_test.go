package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// supportManifest is a support contact (model.md §7.9): the customer talks
// to front, a staff member is invited and talks to front and assist, an observer
// joins on their own; copilot declares no roles and so admits the
// principal role only.
const supportManifest = `{
  "app": "support",
  "session": {"roles": {
    "customer": {"max": 1, "principal": true},
    "staff": {"max": 2, "join": "invite", "may": ["session.terminate"]},
    "observer": {"max": 3}
  }, "exposed": ["front", "assist", "copilot"]},
  "roots": ["front", "assist", "copilot"],
  "agents": {
    "front": {"modules": {}, "participants": ["customer", "staff"]},
    "assist": {"modules": {}, "participants": ["staff"]},
    "copilot": {"modules": {}}
  }
}`

func supportSettings() domain.AppSettings {
	return domain.AppSettings{
		App: "support",
		Roles: map[string][]domain.Admit{
			"customer": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)},
			"staff":    {domain.AdmitAudience(domain.AudienceEmployee)},
			"observer": {domain.AdmitAudience(domain.AudienceEmployee)},
		},
	}
}

type participantsEnv struct {
	*env
	join     usecase.JoinParticipant
	leave    usecase.LeaveParticipant
	identify usecase.IdentifyParticipant
	list     usecase.ListParticipants
}

func newParticipantsEnv(t *testing.T) *participantsEnv {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, supportManifest)
	_, err := e.putSettings.Do(as(service), envDoc(supportSettings()))
	require.NoError(t, err)
	e.revise(t, "support")
	return &participantsEnv{env: e,
		join:     usecase.JoinParticipant{Coord: e.coord, Clock: e.clock, IDs: e.ids},
		leave:    usecase.LeaveParticipant{Coord: e.coord, Clock: e.clock, IDs: e.ids},
		identify: usecase.IdentifyParticipant{Coord: e.coord, Clock: e.clock, IDs: e.ids},
		list:     usecase.ListParticipants{},
	}
}

func (e *participantsEnv) createSupport(t *testing.T, id domain.Identity) usecase.CreateSessionResult {
	t.Helper()
	res, err := e.create.Do(as(id), usecase.CreateSessionCmd{App: "support"})
	require.NoError(t, err)
	return res
}

// clientEvents are the session facts due for an agent: what its binding to
// the session's facts delivered (the entry itself, of the fact's type).
func (e *participantsEnv) clientEvents(t *testing.T, agentID string) []domain.ParticipantEventPayload {
	t.Helper()
	var out []domain.ParticipantEventPayload
	for _, m := range e.dueFor(t, agentID) {
		if m.Via == nil || m.FromAgent != "" {
			continue
		}
		var p domain.ParticipantEventPayload
		require.NoError(t, json.Unmarshal(m.Payload, &p))
		p.Type = string(m.Kind)
		out = append(out, p)
	}
	return out
}

func participantKindsOf(t *testing.T, coord domain.CoordinationStore, sessionID string) []string {
	t.Helper()
	rows, err := coord.LedgerEvents(context.Background(), sessionID,
		[]string{domain.LedgerEventParticipantJoined, domain.LedgerEventParticipantLeft, domain.LedgerEventParticipantIdentified}, 0, 100)
	require.NoError(t, err)
	var out []string
	for _, r := range rows {
		var p domain.ParticipantEventPayload
		require.NoError(t, json.Unmarshal(r.Payload, &p))
		out = append(out, r.Kind+":"+p.Participant)
	}
	return out
}

var staffID = domain.Identity{Subject: "staff-1", Audience: domain.AudienceEmployee, Scopes: employeeScopes}

func TestCreateSession_CreatorJoinsAsP1(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, domain.Anonymous())
	ses := res.Session
	assert.Equal(t, []domain.Participant{{ID: "p1", Role: "customer", Subject: domain.SessionTokenSubject(ses.ID), Audience: domain.AudienceAnonymous, JoinedAt: T0}}, ses.Participants)
	assert.Equal(t, []string{"participant_joined:p1"}, participantKindsOf(t, e.coord, ses.ID))

	// Role grants: post and tail on each root, per role it admits.
	front, assist, copilot := res.Roots["front"], res.Roots["assist"], res.Roots["copilot"]
	creator := domain.Identity{Subject: domain.SessionTokenSubject(ses.ID), Audience: domain.AudienceAnonymous}
	assert.True(t, holds(ses, creator).Reaches(domain.ActionPost, domain.AgentByID(front)))
	assert.True(t, holds(ses, creator).Reaches(domain.ActionTail, domain.AgentByID(copilot)), "copilot declares no roles: it admits the principal role")
	assert.False(t, holds(ses, creator).Reaches(domain.ActionPost, domain.AgentByID(assist)), "assist admits staff only")

	// The creator's own join writes the ledger event above, but wakes no
	// root: front admits customer (the creator's role) and would be woken
	// by a later join or leave, yet creation delivers it no client_event.
	assert.Empty(t, e.clientEvents(t, front), "the creator's join at creation delivers no client_event")

	// An employee creating a session at front joins as the first role its gate takes that the
	// role map gives them (it admits employees to staff and observer; front's gate takes staff)
	res2 := e.createSupport(t, employee)
	assert.Equal(t, "staff", res2.Session.Participants[0].Role, "employees are admitted to staff (and observer); staff sorts first")
}

func TestJoinParticipant_SelfAndInvite(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, customer)
	sid := res.Session.ID
	front, assist, copilot := res.Roots["front"], res.Roots["assist"], res.Roots["copilot"]
	e.clock.Advance(time.Minute)

	// Self-join: an observer (employee, admitted to observer).
	obs, err := call(as(employee), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer", Name: "Olive"})
	require.NoError(t, err)
	assert.Equal(t, domain.Participant{ID: "p2", Role: "observer", Subject: "emp-1", Audience: domain.AudienceEmployee,
		Scopes: domain.NormalizeScopes(employeeScopes), Name: "Olive", JoinedAt: T0.Add(time.Minute)}, obs, "a self-join keeps the joiner's scopes")

	// Self-join refusals.
	_, err = call(as(staffID), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff"})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "staff is joined by invitation")
	_, err = call(as(stranger), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer"})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "customers are not admitted to observer")
	_, err = call(as(stranger), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "customer"})
	assert.True(t, domain.HasCode(err, domain.CodeParticipantsFull), "one customer; got %v", err)
	_, err = call(as(domain.Anonymous()), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "customer"})
	assert.Equal(t, domain.CodeUnauthenticated, domain.CodeOf(err))
	_, err = call(as(employee), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "chef"})
	assert.Equal(t, []string{"role:unknown_role"}, codesOf(err))
	_, err = call(as(employee), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{})
	assert.Equal(t, []string{"role:required"}, codesOf(err))
	// A different role for a subject already present stays refused; the same role is a retry (below).
	_, err = call(as(employee), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff"})
	assert.True(t, domain.HasCode(err, domain.CodeParticipantPresent) || domain.HasCode(err, domain.CodeForbidden), "another role; got %v", err)

	// Invite: needs session.grant (a service holds it).
	_, err = call(as(customer), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "staff-1"})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err))
	g, err := call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "staff-1", Name: "Gus"})
	require.NoError(t, err)
	assert.Equal(t, domain.Participant{ID: "p3", Role: "staff", Subject: "staff-1", Audience: domain.AudienceEmployee, Name: "Gus", JoinedAt: T0.Add(time.Minute)}, g,
		"the audience defaults to the first the settings admit to the role")
	_, err = call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "staff-2", Audience: "Martian!"})
	assert.Equal(t, []string{"audience:format.audience"}, codesOf(err), "the audience set is open, but an audience is an id")

	// The staff's grants derive from participation.
	ses, err := e.coord.GetSession(context.Background(), sid)
	require.NoError(t, err)
	assert.True(t, holds(ses, staffID).Reaches(domain.ActionPost, domain.AgentByID(assist)))
	assert.True(t, holds(ses, staffID).Reaches(domain.ActionPost, domain.AgentByID(front)))
	assert.False(t, holds(ses, staffID).Reaches(domain.ActionPost, domain.AgentByID(copilot)))
	assert.True(t, holds(ses, staffID).Reaches(domain.ActionTerminate, domain.AgentByID(front)), "the staff role's may")
	assert.True(t, holds(ses, staffID).Reaches(domain.ActionRead, domain.AgentByID("")))
	other := domain.Identity{Subject: "staff-2", Audience: domain.AudienceEmployee, Scopes: employeeScopes}
	assert.False(t, holds(ses, other).Reaches(domain.ActionPost, domain.AgentByID(front)), "only the invited subject holds the role")

	// Client events go to each root that admits the role, through its
	// binding to the session's facts of the roles it admits (field report
	// 2026-10-28, finding 9): no root admits observer, so Olive's join
	// reaches none; Gus's reaches front and assist; copilot admits the
	// principal role only.
	assert.Equal(t, []domain.ParticipantEventPayload{
		{Type: domain.LedgerEventParticipantJoined, Participant: "p3", Role: "staff", Subject: "staff-1", Audience: domain.AudienceEmployee, Name: "Gus"}},
		e.clientEvents(t, assist))
	assert.Len(t, e.clientEvents(t, front), 1)
	assert.Empty(t, e.clientEvents(t, copilot))
}

func TestLeaveParticipant(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, customer)
	sid, assist := res.Session.ID, res.Roots["assist"]
	_, err := call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "staff-1"})
	require.NoError(t, err)
	_, err = call(as(employee), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer"})
	require.NoError(t, err)

	_, err = call(as(customer), e.leave.Coord, sid, "", e.leave.Do, usecase.LeaveParticipantCmd{ParticipantID: "p2"})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "the customer cannot remove the staff")
	_, err = call(as(employee), e.leave.Coord, sid, "", e.leave.Do, usecase.LeaveParticipantCmd{ParticipantID: "p9"})
	assert.True(t, domain.HasCode(err, "not_found.participant"), "got %v", err)

	e.clock.Advance(time.Minute)
	left, err := call(as(staffID), e.leave.Coord, sid, "", e.leave.Do, usecase.LeaveParticipantCmd{ParticipantID: "p2"})
	require.NoError(t, err, "a participant leaves on their own")
	require.NotNil(t, left.LeftAt)
	assert.Equal(t, T0.Add(time.Minute), *left.LeftAt)
	_, err = call(as(service), e.leave.Coord, sid, "", e.leave.Do, usecase.LeaveParticipantCmd{ParticipantID: "p3"})
	require.NoError(t, err, "a session.grant holder removes anyone")
	_, err = call(as(service), e.leave.Coord, sid, "", e.leave.Do, usecase.LeaveParticipantCmd{ParticipantID: "p3"})
	require.NoError(t, err, "leaving twice is not an error")

	ses, err := e.coord.GetSession(context.Background(), sid)
	require.NoError(t, err)
	assert.False(t, holds(ses, staffID).Reaches(domain.ActionPost, domain.AgentByID(assist)), "a participant who left keeps nothing")
	assert.Equal(t, []string{"participant_joined:p1", "participant_joined:p2", "participant_joined:p3", "participant_left:p2", "participant_left:p3"},
		participantKindsOf(t, e.coord, sid))
	evs := e.clientEvents(t, assist)
	require.Len(t, evs, 2, "the staff p2 joined and left; assist admits no observer, so p3 is not its to hear")
	assert.Equal(t, []string{"participant_joined:p2", "participant_left:p2"},
		[]string{evs[0].Type + ":" + evs[0].Participant, evs[1].Type + ":" + evs[1].Participant})

	list, err := call0(as(customer), e.coord, sid, e.list.Do)
	require.NoError(t, err)
	assert.Equal(t, []string{"p1", "p2", "p3"}, []string{list[0].ID, list[1].ID, list[2].ID}, "the list keeps who left")
	_, err = call0(as(stranger), e.coord, sid, e.list.Do)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err))
}

func TestIdentifyParticipant(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, domain.Anonymous())
	sid, front := res.Session.ID, res.Roots["front"]
	token := domain.Identity{Subject: domain.SessionTokenSubject(sid), Audience: domain.AudienceAnonymous}

	_, err := call(as(customer), e.identify.Coord, sid, "", e.identify.Do, usecase.IdentifyParticipantCmd{ParticipantID: "p1"})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "no proof of the session token")
	wrong := domain.Identity{Subject: "session:other", Audience: domain.AudienceAnonymous}
	_, err = call(as(customer), e.identify.Coord, sid, "", e.identify.Do, usecase.IdentifyParticipantCmd{ParticipantID: "p1", Proof: &wrong})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "another session's token proves nothing")
	_, err = call(as(domain.Anonymous()), e.identify.Coord, sid, "", e.identify.Do, usecase.IdentifyParticipantCmd{ParticipantID: "p1", Proof: &token})
	assert.Equal(t, domain.CodeUnauthenticated, domain.CodeOf(err))

	e.clock.Advance(time.Minute)
	p, err := call(as(customer), e.identify.Coord, sid, "", e.identify.Do, usecase.IdentifyParticipantCmd{ParticipantID: "p1", Proof: &token})
	require.NoError(t, err)
	assert.Equal(t, domain.Participant{ID: "p1", Role: "customer", Subject: "cust-1", Audience: domain.AudienceCustomer, JoinedAt: T0}, p)
	ses, err := e.coord.GetSession(context.Background(), sid)
	require.NoError(t, err)
	assert.True(t, holds(ses, customer).Reaches(domain.ActionPost, domain.AgentByID(front)), "the signed-in identity holds the role's grants")

	// Idempotent on the same subject; a different one is a conflict.
	_, err = call(as(service), e.identify.Coord, sid, "", e.identify.Do, usecase.IdentifyParticipantCmd{ParticipantID: "p1", Subject: "cust-1", Audience: domain.AudienceCustomer})
	require.NoError(t, err)
	_, err = call(as(service), e.identify.Coord, sid, "", e.identify.Do, usecase.IdentifyParticipantCmd{ParticipantID: "p1", Subject: "cust-9", Audience: domain.AudienceCustomer})
	assert.True(t, domain.HasCode(err, domain.CodeSessionPrincipal), "got %v", err)
	_, err = call(as(stranger), e.identify.Coord, sid, "", e.identify.Do, usecase.IdentifyParticipantCmd{ParticipantID: "p1", Subject: "cust-9", Audience: domain.AudienceCustomer})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "naming the subject needs session.grant")

	assert.Equal(t, []string{"participant_joined:p1", "participant_identified:p1"}, participantKindsOf(t, e.coord, sid))
	evs := e.clientEvents(t, front)
	require.Len(t, evs, 1, "one identified event; the repeat delivers none")
	assert.Equal(t, domain.ParticipantEventPayload{Type: domain.LedgerEventParticipantIdentified, Participant: "p1", Role: "customer", Subject: "cust-1", Audience: domain.AudienceCustomer}, evs[0])
}

// A participant's row keeps the scopes its identity carried (model.md §4.1
// "The identity a turn runs as"): the creator's at creation, a self-join's,
// the identity a participant was identified as; an invitee's are unknown
// until they post. A post by the same subject with another set refreshes
// the row before the message lands; a post with the same set, another
// subject's post, and a delegated post leave it alone.
func TestParticipantScopes(t *testing.T) {
	e := newParticipantsEnv(t)
	ctx := context.Background()
	creator := domain.Identity{Subject: "cust-1", Audience: domain.AudienceCustomer, Scopes: []string{domain.ScopeSessionsWrite, domain.ScopeSessionsCreate}}
	res := e.createSupport(t, creator)
	sid, front := res.Session.ID, res.Roots["front"]
	e.bootAgent(t, front)
	row := func(pid string) domain.Participant {
		t.Helper()
		ses, err := e.coord.GetSession(ctx, sid)
		require.NoError(t, err)
		p, ok := domain.FindParticipant(ses, pid)
		require.True(t, ok, pid)
		return p
	}
	assert.Equal(t, domain.NormalizeScopes(creator.Scopes), row("p1").Scopes, "the creator's scopes at creation")

	observer := domain.Identity{Subject: "obs-1", Audience: domain.AudienceEmployee, Scopes: employeeScopes}
	p, err := call(as(observer), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer"})
	require.NoError(t, err)
	assert.Equal(t, domain.NormalizeScopes(employeeScopes), p.Scopes, "a self-join records the joining identity's scopes")
	invited, err := call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "staff-1"})
	require.NoError(t, err)
	assert.Nil(t, invited.Scopes, "an invitee's scopes are not the inviter's")

	post := func(id domain.Identity) {
		t.Helper()
		_, err := call(as(id), e.post.Coord, sid, "", e.post.Do, usecase.PostMessageCmd{AgentID: front, Payload: json.RawMessage(`{"text":"hi"}`)})
		require.NoError(t, err)
	}
	more := creator
	more.Scopes = []string{domain.ScopeSessionsWrite, domain.ScopeSettingsWrite}
	post(more)
	assert.Equal(t, domain.NormalizeScopes(more.Scopes), row("p1").Scopes, "a post with another set refreshes the row")
	assert.Equal(t, domain.NormalizeScopes(employeeScopes), row(p.ID).Scopes, "another participant's row is untouched")
	post(staffID)
	assert.Equal(t, domain.NormalizeScopes(staffID.Scopes), row(invited.ID).Scopes, "the invitee's first post records theirs")
	assert.Equal(t, domain.NormalizeScopes(more.Scopes), row("p1").Scopes, "another subject's post leaves p1 alone")
	delegated := domain.Delegated(domain.Identity{Subject: "cust-1", Audience: domain.AudienceCustomer}, service)
	post(delegated)
	assert.Equal(t, domain.NormalizeScopes(more.Scopes), row("p1").Scopes, "a service posting for the person is not the person signing in")
	assert.Equal(t, []string{"participant_joined:p1", "participant_joined:p2", "participant_joined:p3"}, participantKindsOf(t, e.coord, sid),
		"a refresh writes no event")

	// identifying the anonymous creator takes the signed-in identity's scopes
	anon := e.createSupport(t, domain.Anonymous())
	token := domain.Identity{Subject: domain.SessionTokenSubject(anon.Session.ID), Audience: domain.AudienceAnonymous}
	got, err := call(as(more), e.identify.Coord, anon.Session.ID, "", e.identify.Do, usecase.IdentifyParticipantCmd{ParticipantID: "p1", Proof: &token})
	require.NoError(t, err)
	assert.Equal(t, domain.NormalizeScopes(more.Scopes), got.Scopes)
	// a grant holder repeating the identify keeps them
	again, err := call(as(service), e.identify.Coord, anon.Session.ID, "", e.identify.Do, usecase.IdentifyParticipantCmd{ParticipantID: "p1", Subject: "cust-1", Audience: domain.AudienceCustomer})
	require.NoError(t, err)
	assert.Equal(t, got.Scopes, again.Scopes, "a grant holder naming the same subject does not speak for its scopes")
}

func TestPostMessage_StampsTheSpeaker(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, customer)
	sid, front := res.Session.ID, res.Roots["front"]
	e.bootAgent(t, front)
	_, err := call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "staff-1"})
	require.NoError(t, err)

	_, err = call(as(customer), e.post.Coord, sid, "", e.post.Do, usecase.PostMessageCmd{AgentID: front, Payload: json.RawMessage(`{"text":"hi"}`)})
	require.NoError(t, err)
	_, err = call(as(staffID), e.post.Coord, sid, "", e.post.Do, usecase.PostMessageCmd{AgentID: front, Payload: json.RawMessage(`{"text":"hello, I'm Gus"}`)})
	require.NoError(t, err)
	_, err = call(as(customer), e.post.Coord, sid, "", e.post.Do, usecase.PostMessageCmd{AgentID: front, Payload: json.RawMessage(`{"text":"x","speaker":{"participant":"p2","role":"staff"}}`)})
	assert.Equal(t, []string{"payload.speaker:not_allowed"}, codesOf(err), "a client never names the speaker")
	_, err = call(as(customer), e.post.Coord, sid, "", e.post.Do, usecase.PostMessageCmd{AgentID: front, Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"type":"x","speaker":{}}`)})
	assert.Equal(t, []string{"payload.speaker:not_allowed"}, codesOf(err))

	var texts []string
	var speakers []*domain.Speaker
	for _, m := range e.dueFor(t, front) {
		if m.Kind == domain.KindUserMsg {
			texts = append(texts, string(m.Payload))
			speakers = append(speakers, m.Speaker)
		}
	}
	require.Len(t, texts, 2)
	assert.JSONEq(t, `{"text":"hi"}`, texts[0], "the speaker is the message's field, not the payload's (defect pass P5)")
	assert.JSONEq(t, `{"text":"hello, I'm Gus"}`, texts[1])
	assert.Equal(t, []*domain.Speaker{{Participant: "p1", Role: "customer"}, {Participant: "p2", Role: "staff"}}, speakers)
}

func TestPostMessage_NonParticipantHasNoSpeaker(t *testing.T) {
	// A service posting (the app's backend) is no participant: the message
	// carries no speaker.
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	_, err := call(as(service), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Payload: json.RawMessage(`{"text":"op"}`)})
	require.NoError(t, err)
	due := e.dueFor(t, one)
	require.Len(t, due, 1)
	assert.JSONEq(t, `{"text":"op"}`, string(due[0].Payload))
}

// codesOf is a req.invalid error's details as field:code.
func codesOf(err error) []string {
	if !domain.HasCode(err, domain.CodeInvalidParams) {
		return []string{"not req.invalid: " + domain.CodeOf(err)}
	}
	var got []string
	for _, d := range domain.As(err).Details {
		got = append(got, d.Field+":"+d.Code)
	}
	return got
}

// A root hears only the joins of roles it admits (field report 2026-10-28,
// finding 9): assist admits staff only, and observer is a role the bundle
// declares that no root's gate takes. An observer joining delivers assist nothing, so nothing in its
// inbox can wake it; a staff member joining still reaches it.
func TestJoinParticipant_RootHearsOnlyRolesItAdmits(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, customer)
	sid, assist := res.Session.ID, res.Roots["assist"]
	e.clock.Advance(time.Minute)

	_, err := call(as(employee), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer"})
	require.NoError(t, err)
	inbox, err := e.coord.PeekDue(context.Background(), assist, e.clock.Now().Add(24*time.Hour))
	require.NoError(t, err)
	var facts []domain.Message
	for _, m := range inbox {
		if m.Kind != domain.KindBoot { // the boot is the open's, due before any join
			facts = append(facts, m)
		}
	}
	assert.Empty(t, facts, "an observer's join delivers nothing to a root that admits staff only")

	_, err = call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "staff-1"})
	require.NoError(t, err)
	evs := e.clientEvents(t, assist)
	require.Len(t, evs, 1, "the staff's join reaches it")
	assert.Equal(t, "staff", evs[0].Role)
}

// K-63: a join retried after the first landed answers the row the subject
// holds (same role, same name), marked repeated; another role, another
// name, or another audience is still refused.
func TestJoinParticipant_RetryAnswersTheRow(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, customer)
	sid := res.Session.ID
	e.clock.Advance(time.Minute)

	first, err := call(as(employee), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer", Name: "Olive"})
	require.NoError(t, err)
	e.clock.Advance(time.Minute)

	again, err := call(as(employee), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer", Name: "Olive"})
	require.NoError(t, err, "the retry of a join that landed is answered")
	assert.Equal(t, first, again, "the row the first join made, JoinedAt untouched")

	ps, err := e.coord.GetSession(context.Background(), sid)
	require.NoError(t, err)
	assert.Len(t, ps.Participants, 2, "no second row")

	_, err = call(as(employee), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer", Name: "Other"})
	assert.True(t, domain.HasCode(err, domain.CodeParticipantPresent), "another name is not a retry; got %v", err)

	// An invitation retried: the same subject, role and audience.
	g1, err := call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "staff-1"})
	require.NoError(t, err)
	g2, err := call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "staff-1"})
	require.NoError(t, err)
	assert.Equal(t, g1, g2)
	_, err = call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "observer", Subject: "staff-1"})
	assert.True(t, domain.HasCode(err, domain.CodeParticipantPresent), "another role is not a retry; got %v", err)
}
