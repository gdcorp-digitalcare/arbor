package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The roles' one seam (docs/2026-10-04-design-access.md part 4c): every decision about a
// seat is Seats', made before the kernel is asked; the kernel keeps only the
// atomic seat count and one seat per subject (PlanJoin).
func TestSeatsDecideJoinLeaveIdentifyAndOpenRoles(t *testing.T) {
	m := domain.Manifest{Session: domain.SessionDecl{Roles: map[string]domain.ParticipantRole{
		"gm":     {Max: 1, Principal: true, Join: domain.ParticipantJoinInvite},
		"player": {Max: 2},
	}}}
	s := domain.Session{
		ID:           "s1",
		Definition:   domain.Definition{Params: json.RawMessage(`{"roles":{"player":["player",{"attrs":{"groups":"guests"}}],"gm":["dm"]}}`)},
		Participants: []domain.Participant{{ID: "p1", Role: "gm", Subject: "gus", Audience: "dm"}},
		Grants:       []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "gm"}, Actions: []domain.Action{domain.ActionGrant}}},
	}
	seats := domain.SeatsOf(s, m)
	gus := domain.SessionCaller(domain.Identity{Subject: "gus", Audience: "dm"}, s)
	ana := domain.SessionCaller(domain.Identity{Subject: "ana", Audience: "player"}, s)
	guest := domain.SessionCaller(domain.Identity{Subject: "gil", Audience: "visitor", Attributes: map[string][]string{"groups": {"guests"}}}, s)
	zed := domain.SessionCaller(domain.Identity{Subject: "zed", Audience: "visitor"}, s)
	anon := domain.SessionCaller(domain.Anonymous(), s)

	p, max, err := seats.Join(ana, domain.JoinRequest{Role: "player", Name: "Ana"})
	require.NoError(t, err)
	assert.Equal(t, domain.Participant{Role: "player", Subject: "ana", Audience: "player", Name: "Ana"}, p, "the caller's own identity, no id yet")
	assert.Equal(t, 2, max, "the seat count is the kernel's, atomically")
	_, _, err = seats.Join(guest, domain.JoinRequest{Role: "player"})
	assert.NoError(t, err, "admitted by attribute")
	_, _, err = seats.Join(zed, domain.JoinRequest{Role: "player"})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "%v", err)
	_, _, err = seats.Join(anon, domain.JoinRequest{Role: "player"})
	assert.True(t, domain.HasCode(err, "auth.unauthenticated"), "%v", err)
	_, _, err = seats.Join(ana, domain.JoinRequest{Role: "gm"})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "joined by invitation: %v", err)
	_, _, err = seats.Join(ana, domain.JoinRequest{Role: "bard"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, _, err = seats.Join(ana, domain.JoinRequest{Role: "player", Audience: "dm"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a self-join takes the caller's audience: %v", err)

	p, _, err = seats.Join(gus, domain.JoinRequest{Role: "player", Subject: "bo"})
	require.NoError(t, err, "a grant holder invites")
	assert.Equal(t, domain.Audience("player"), p.Audience, "the first audience the role admits")
	_, _, err = seats.Join(ana, domain.JoinRequest{Role: "player", Subject: "bo"})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "inviting needs session.grant: %v", err)
	_, _, err = seats.Join(gus, domain.JoinRequest{Role: "player", Subject: "bo", Audience: domain.AudienceService})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "the service audience is not the gm's to hand out: %v", err)

	assert.NoError(t, seats.Leave(gus, "p1"), "the participant themselves")
	assert.True(t, domain.HasCode(seats.Leave(ana, "p1"), "auth.forbidden"))
	assert.NoError(t, domain.SeatsOf(s, m).Leave(gus, "p9"), "a grant holder is let through; the kernel answers not_found")

	sub, aud, err := seats.Identify(gus, domain.IdentifyRequest{ParticipantID: "p1", Subject: "gus-2", Audience: "dm"})
	require.NoError(t, err)
	assert.Equal(t, "gus-2", sub)
	assert.Equal(t, domain.Audience("dm"), aud)
	_, _, err = seats.Identify(ana, domain.IdentifyRequest{ParticipantID: "p1", Subject: "x", Audience: "dm"})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "%v", err)
	_, _, err = seats.Identify(ana, domain.IdentifyRequest{ParticipantID: "p1", Proof: &domain.Identity{Subject: "gus"}})
	require.NoError(t, err, "the person themselves, holding the participant's session token")

	assert.Nil(t, seats.Open(gus), "a seated caller is offered no other seat")
	assert.Equal(t, []domain.JoinOption{{Role: "player", How: domain.ParticipantJoinSelf}}, seats.Open(ana))
	assert.Empty(t, seats.Open(zed))
	full := s
	full.Participants = append(full.Participants, domain.Participant{ID: "p2", Role: "player", Subject: "a"}, domain.Participant{ID: "p3", Role: "player", Subject: "b"})
	assert.Empty(t, domain.SeatsOf(full, m).Open(domain.SessionCaller(domain.Identity{Subject: "ana", Audience: "player"}, full)), "a full role is not open")
}
