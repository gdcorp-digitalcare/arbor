package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// The rules of an entrance (an app's ingress in a request's path) are the
// caller's, written once (docs/2026-10-04-design-access.md §5: no handler decides
// access): a private ingress opens for an operator or a service only; a
// party reaches a session through an ingress when it is the app's, came
// through that ingress (an operator or a service through any) and the
// caller holds a seat in it (or is an operator or a service); an instance
// opens in a session of the app that came through this ingress or none.
func TestTheCallersEntranceRules(t *testing.T) {
	op := domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}
	ana := domain.Identity{Subject: "ana", Audience: "player"}
	cy := domain.Identity{Subject: "cy", Audience: "player"}
	s := domain.Session{ID: "s1", Definition: domain.Definition{App: "tale"}, Labels: map[string]string{domain.LabelIngress: "agents"},
		Participants: []domain.Participant{{ID: "p1", Subject: "ana", Audience: "player", Role: "player"}}}

	assert.True(t, domain.AppCaller(ana, "tale").OpensThrough(true), "a public ingress opens for anyone its role map admits")
	assert.False(t, domain.AppCaller(ana, "tale").OpensThrough(false), "a private one for no participant")
	assert.True(t, domain.AppCaller(op, "tale").OpensThrough(false), "and for an operator")

	assert.True(t, as(s, ana).PartyThrough("tale", "agents"), "a seat, through the ingress the session came through")
	assert.False(t, as(s, ana).PartyThrough("tale", "other"), "not through another")
	assert.False(t, as(s, ana).PartyThrough("saga", "agents"), "not of another app")
	assert.False(t, as(s, cy).PartyThrough("tale", "agents"), "no seat")
	assert.True(t, as(s, op).PartyThrough("tale", "other"), "an operator through any")
	assert.False(t, domain.AppCaller(op, "tale").PartyThrough("tale", "agents"), "a caller resolved against no session")

	assert.NoError(t, as(s, ana).CameThrough("tale", "agents"))
	assert.True(t, domain.HasCode(as(s, ana).CameThrough("tale", "other"), domain.CodeInvalidParams), "a session that came through another ingress")
	assert.True(t, domain.HasCode(as(s, ana).CameThrough("saga", "agents"), "not_found.session"), "another app's session reads as none")
	plain := s
	plain.Labels = nil
	assert.NoError(t, as(plain, ana).CameThrough("tale", "other"), "a session that came through none")
	assert.True(t, domain.HasCode(domain.AppCaller(ana, "tale").CameThrough("tale", "agents"), domain.CodeInternal), "no session to judge")
}
