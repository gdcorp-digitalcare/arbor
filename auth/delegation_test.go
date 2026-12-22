package auth_test

import (
	"context"
	"testing"
	"time"

	dirmem "github.com/loaapp/arbor/directory/store/memory"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// fixed authenticates every credential as id.
type fixed struct{ id *domain.Identity }

func (f fixed) Authenticate(context.Context, domain.Credential) (domain.Identity, bool, error) {
	if f.id == nil {
		return domain.Identity{}, false, nil
	}
	return *f.id, true, nil
}

// subjects resolves the subjects it holds.
type subjects map[string]domain.Identity

func (s subjects) ResolveSubject(_ context.Context, subject string) (domain.Identity, bool, error) {
	id, ok := s[subject]
	return id, ok, nil
}

// Delegation is the authentication middleware's (docs/2026-10-04-design-access.md §4
// "Decided" 2): a service presents its own credentials and names a person
// in X-Arbor-On-Behalf-Of; the result is ONE identity, the person's,
// carrying the service as its actor. Only a service may; an operator only
// on a development node; an unknown subject is refused; a request that
// names nobody is the chain's alone.
func TestDelegationTurnsAServiceAndASubjectIntoThePerson(t *testing.T) {
	ctx := context.Background()
	people := subjects{"ana": {Subject: "ana", Audience: "player", Attributes: map[string][]string{"groups": {"rpg"}}}}
	house := domain.Identity{Subject: "house", Audience: domain.AudienceService, Scopes: []string{domain.ScopeAdminWrite}}
	op := domain.Identity{Subject: "op", Audience: domain.AudienceEmployee}
	ana := domain.Identity{Subject: "ana", Audience: "player"}
	scopes := auth.DefaultScopes() // employee is an operator audience: sessions:read_all
	chain := func(id *domain.Identity, dev bool) auth.Delegation {
		return auth.Delegation{Next: fixed{id}, Scopes: scopes, Subjects: people, Dev: dev}
	}
	c := cred(false, "Bearer whoever")

	got, handled, err := chain(&house, false).Authenticate(ctx, c, "ana")
	require.NoError(t, err, "a service delegates, on any node")
	assert.True(t, handled)
	assert.Equal(t, "ana", got.Subject)
	assert.Equal(t, domain.Audience("player"), got.Audience)
	assert.Equal(t, map[string][]string{"groups": {"rpg"}}, got.Attributes, "the person's own attributes")
	assert.Empty(t, got.Scopes, "the person's scopes are the edge's authorizer's, by the person's audience")
	require.NotNil(t, got.Actor)
	assert.Equal(t, domain.IdentityRef{Subject: "house", Audience: domain.AudienceService}, *got.Actor, "who really called")

	_, _, err = chain(&op, false).Authenticate(ctx, c, "ana")
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "an operator, not on a development node: %v", err)
	got, _, err = chain(&op, true).Authenticate(ctx, c, "ana")
	require.NoError(t, err, "an operator on a --dev node")
	assert.Equal(t, "ana", got.Subject)
	assert.Equal(t, "op", got.Actor.Subject)

	_, _, err = chain(&ana, true).Authenticate(ctx, c, "ana")
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "a non-service, even naming herself: %v", err)
	anon := domain.Anonymous()
	anon.Scopes = domain.CoarseScopes()
	_, _, err = chain(&anon, true).Authenticate(ctx, c, "ana")
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "anonymous, whatever its scopes: %v", err)
	_, _, err = chain(nil, true).Authenticate(ctx, c, "ana")
	assert.True(t, domain.HasCode(err, "auth.unauthenticated"), "delegation needs the caller's own credentials: %v", err)

	_, _, err = chain(&house, false).Authenticate(ctx, c, "nobody")
	assert.True(t, domain.HasCode(err, "req.invalid"), "an unknown subject: %v", err)
	assert.Equal(t, auth.HeaderOnBehalfOf, domain.As(err).Details[0].Field)

	got, handled, err = chain(&op, false).Authenticate(ctx, c, "")
	require.NoError(t, err, "no header: the chain alone")
	assert.True(t, handled)
	assert.Equal(t, op, got)
	assert.Nil(t, got.Actor)
}

// The deployment's resolver: a managed identity (a revoked one is
// unknown), else a present participant of a session of this deployment.
func TestSubjectsResolveManagedIdentitiesAndParticipants(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)
	coord, dir := memory.NewCoordinationStore(), dirmem.New()
	require.NoError(t, dir.PutIdentity(ctx, directory.ManagedIdentity{Subject: "ana", Audience: "player", Attributes: map[string]string{"groups": "rpg"}, CreatedAt: t0, InvitedAt: t0}))
	require.NoError(t, dir.PutIdentity(ctx, directory.ManagedIdentity{Subject: "gone", Audience: "player", CreatedAt: t0, InvitedAt: t0}))
	_, err := dir.RevokeIdentity(ctx, "gone", t0)
	require.NoError(t, err)
	require.NoError(t, coord.CreateSession(ctx, domain.Session{ID: "s1", Definition: domain.Definition{App: "tale"}, Status: domain.SessionRunning, CreatedAt: t0}, nil, nil, nil))
	_, err = coord.JoinParticipant(ctx, "s1", domain.Participant{Role: "player", Subject: "session:s1", Audience: domain.AudienceAnonymous, JoinedAt: t0}, 0)
	require.NoError(t, err)
	s := auth.Subjects{Identities: dir, Sessions: coord}

	id, ok, err := s.ResolveSubject(ctx, "ana")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, domain.Audience("player"), id.Audience)
	assert.Equal(t, []string{"rpg"}, id.Attributes["groups"])
	_, ok, err = s.ResolveSubject(ctx, "gone")
	require.NoError(t, err)
	assert.False(t, ok, "a revoked identity is nobody")
	id, ok, err = s.ResolveSubject(ctx, "session:s1")
	require.NoError(t, err)
	require.True(t, ok, "a participant of a session")
	assert.Equal(t, domain.AudienceAnonymous, id.Audience)
	_, ok, err = s.ResolveSubject(ctx, "zed")
	require.NoError(t, err)
	assert.False(t, ok)
	_, ok, err = auth.Subjects{Sessions: coord}.ResolveSubject(ctx, "ana")
	require.NoError(t, err)
	assert.False(t, ok, "without managed identities, only participants resolve")
}
