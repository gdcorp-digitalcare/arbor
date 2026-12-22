package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// Uploading is its own grant (docs/2026-10-04-design-access.md): a role uploads when
// its may names session.upload; posting does not carry it. Operators and
// services upload as ever.
func TestUploadIsItsOwnGrant(t *testing.T) {
	s := domain.Session{
		ID:           "s1",
		Definition:   domain.Definition{App: "tale"},
		Participants: []domain.Participant{{ID: "p1", Role: "player", Subject: "ana", Audience: "player"}},
		Grants: []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "player"},
			Actions: []domain.Action{domain.ActionRead, domain.ActionPost}}},
	}
	ana := domain.Identity{Subject: "ana", Audience: "player"}
	op := domain.Identity{Subject: "op", Audience: "staff", Scopes: []string{domain.ScopeSessionsReadAll}}
	svc := domain.Identity{Subject: "svc", Audience: domain.AudienceService}

	assert.Equal(t, domain.Action("session.upload"), domain.ActionUpload)
	assert.True(t, as(s, ana).May(domain.ActionPost))
	assert.False(t, as(s, ana).May(domain.ActionUpload), "a role that posts but was not granted upload may not")
	assert.True(t, as(s, op).May(domain.ActionUpload))
	assert.True(t, as(s, svc).May(domain.ActionUpload))

	s.Params = json.RawMessage(`{"may":{"player":["session.upload"]}}`)
	assert.True(t, as(s, ana).May(domain.ActionUpload))
	s.Params = json.RawMessage(`{"may":{"gm":["session.upload"]}}`)
	assert.False(t, as(s, ana).May(domain.ActionUpload), "another role's grant is not the player's")

	assert.True(t, domain.IsKernelGrant("session.upload"), "a role's may names it without declaring a module")
	assert.True(t, domain.IsKernelGrant("ledger.read"))
	assert.False(t, domain.IsKernelGrant("memory.read"))
}
