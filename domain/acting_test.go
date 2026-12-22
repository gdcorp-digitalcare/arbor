package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func tableSession() domain.Session {
	left := time.Unix(10, 0)
	return domain.Session{Participants: []domain.Participant{
		{ID: "p1", Role: "gm", Subject: "house", Audience: domain.AudienceService, Name: "The House"},
		{ID: "p2", Role: "player", Subject: "ada", Audience: domain.AudienceCustomer, Name: "Wren"},
		{ID: "p3", Role: "player", Subject: "bob", Audience: domain.AudienceCustomer, Name: "Ash"},
		{ID: "p4", Role: "player", Subject: "cy", Audience: domain.AudienceCustomer, Name: "Moss", LeftAt: &left},
	}}
}

// A per-call addressee names a present participant by id or display name,
// case-insensitively; an unknown or ambiguous name is an error listing the
// valid names.
func TestResolveParticipant(t *testing.T) {
	s := tableSession()
	for _, ref := range []string{"p2", "P2", "Wren", "wren", "  WREN "} {
		p, err := domain.ResolveParticipant(s, ref)
		require.NoError(t, err, ref)
		assert.Equal(t, "p2", p.ID, ref)
	}
	_, err := domain.ResolveParticipant(s, "Moss")
	require.Error(t, err, "a participant who left is not addressable")
	assert.Contains(t, domain.As(err).Reason, `"Moss" names no participant present`)
	assert.Contains(t, domain.As(err).Reason, "Wren (p2, player)")
	assert.Contains(t, domain.As(err).Reason, "Ash (p3, player)")
	assert.NotContains(t, domain.As(err).Reason, "Moss (p4")
	_, err = domain.ResolveParticipant(s, "")
	assert.Contains(t, domain.As(err).Reason, "no participant named")

	s.Participants = append(s.Participants, domain.Participant{ID: "p5", Role: "player", Subject: "dee", Name: "wren"})
	_, err = domain.ResolveParticipant(s, "Wren")
	require.Error(t, err)
	assert.Contains(t, domain.As(err).Reason, "names more than one participant")
	p, err := domain.ResolveParticipant(s, "p5")
	require.NoError(t, err, "the id still names one")
	assert.Equal(t, "p5", p.ID)
}

// A service delegated for the addressee answers as them: by is the
// participant, posted_by the caller. Acting as anyone else is refused, even
// for a service that could answer as itself.
func TestCheckCallAnswerActingAsTheAddressee(t *testing.T) {
	s := tableSession()
	a := heldAgent(domain.HeldCall{CallID: "c2", Tool: "player_roll", Reason: domain.HoldClient, To: &domain.CallAddressee{Participant: "p2"}})
	svc := domain.Identity{Subject: "house", Audience: domain.AudienceService}
	ada := domain.Identity{Subject: "ada", Audience: domain.AudienceCustomer}
	bob := domain.Identity{Subject: "bob", Audience: domain.AudienceCustomer}

	ans, err := domain.CheckCallAnswer(a, acting(s, svc, ada), domain.AnswerInput{CallID: "c2", Result: json.RawMessage(`{"total":9}`)})
	require.NoError(t, err)
	assert.Equal(t, "ada", ans.By)
	assert.Equal(t, "house", ans.PostedBy)

	_, err = domain.CheckCallAnswer(a, acting(s, svc, bob), domain.AnswerInput{CallID: "c2", Result: json.RawMessage(`{}`)})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "acting as one who is not the addressee: %v", err)

	ans, err = domain.CheckCallAnswer(a, as(s, svc), domain.AnswerInput{CallID: "c2", Result: json.RawMessage(`{}`)})
	require.NoError(t, err, "a service answering as itself is still recorded as itself")
	assert.Equal(t, "house", ans.By)
	assert.Equal(t, "house", ans.PostedBy)
}
