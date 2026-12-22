package usecase_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A participant's name is the identity's (docs/2026-11-11-design-identity.md §4.6)
// when the request names none: the creator's row at an open, and a
// self-join's. A name the join request gives wins, and a caller with no
// name joins with none, as before.
func TestParticipantTakesTheIdentitysName(t *testing.T) {
	r := newRPG(t)
	named := employee
	named.Name = "Erin Example"
	res, err := r.create.Do(as(named), usecase.CreateSessionCmd{App: "rpg"})
	require.NoError(t, err)
	got, err := r.coord.GetSession(as(named), res.Session.ID)
	require.NoError(t, err)
	creator, ok := domain.FindParticipant(got, "p1")
	require.True(t, ok)
	assert.Equal(t, "Erin Example", creator.Name, "the creator's row takes the identity's name")

	// the node's own caller with no name: unchanged
	plain, ok := domain.FindParticipant(r.res.Session, "p1")
	require.True(t, ok)
	assert.Empty(t, plain.Name)

	cass := domain.Identity{Subject: "cust-3", Audience: domain.AudienceCustomer, Name: "Cass"}
	p, err := call(as(cass), r.join.Coord, res.Session.ID, "", r.join.Do, usecase.JoinParticipantCmd{Role: "player"})
	require.NoError(t, err)
	assert.Equal(t, "Cass", p.Name, "a self-join with no name takes the identity's")

	dee := domain.Identity{Subject: "cust-4", Audience: domain.AudienceCustomer, Name: "Dee"}
	p, err = call(as(dee), r.join.Coord, res.Session.ID, "", r.join.Do, usecase.JoinParticipantCmd{Role: "player", Name: "Captain Dee"})
	require.NoError(t, err)
	assert.Equal(t, "Captain Dee", p.Name, "the request's name wins")

	p, err = call(as(stranger), r.join.Coord, res.Session.ID, "", r.join.Do, usecase.JoinParticipantCmd{Role: "player"})
	require.NoError(t, err)
	assert.Empty(t, p.Name, "no name, none")
}
