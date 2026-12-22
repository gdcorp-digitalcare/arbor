package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

func TestSession_Allows(t *testing.T) {
	s := domain.Session{Grants: []domain.Grant{
		{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust-1"}, Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: "one"},
		{Principal: domain.Principal{Kind: domain.PrincipalAudience, Value: "employee"}, Actions: []domain.Action{domain.ActionTail}},
	}}
	cust := domain.Identity{Subject: "cust-1", Audience: domain.AudienceCustomer}
	emp := domain.Identity{Subject: "emp-9", Audience: domain.AudienceEmployee}

	assert.True(t, as(s, cust).Reaches(domain.ActionPost, domain.AgentByID("one")))
	assert.False(t, as(s, cust).Reaches(domain.ActionPost, domain.AgentByID("two")), "grant is scoped to agent one")
	assert.False(t, as(s, cust).Reaches(domain.ActionTerminate, domain.AgentByID("one")))
	assert.True(t, as(s, emp).Reaches(domain.ActionTail, domain.AgentByID("two")), "audience grant is session-wide")
	assert.False(t, as(s, emp).Reaches(domain.ActionPost, domain.AgentByID("one")))
	assert.False(t, as(s, domain.Anonymous()).Reaches(domain.ActionRead, domain.AgentByID("one")))
}

// Reading a session is the one read rule for its read models (the session,
// its costs, its exchanges, its ledger): a read grant, the operator's
// sessions:read_all scope, whatever the audience is called (model.md §4:
// the operator moved from the audience employee to a scope), or the
// service (the platform's machinery, which may do everything); the edge
// still requires the coarse read scope.
func TestSession_MayRead(t *testing.T) {
	s := domain.Session{Grants: []domain.Grant{
		{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust-1"}, Actions: []domain.Action{domain.ActionRead, domain.ActionTerminate}},
	}}
	readAll := []string{domain.ScopeSessionsRead, domain.ScopeSessionsReadAll}
	for name, tc := range map[string]struct {
		id   domain.Identity
		want bool
	}{
		"creator customer":                 {domain.Identity{Subject: "cust-1", Audience: domain.AudienceCustomer}, true},
		"non-creator customer":             {domain.Identity{Subject: "cust-2", Audience: domain.AudienceCustomer}, false},
		"employee holding read_all":        {domain.Identity{Subject: "richard", Audience: domain.AudienceEmployee, Scopes: readAll}, true},
		"employee without read_all":        {domain.Identity{Subject: "richard", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsRead, domain.ScopeAdminRead}}, false},
		"service holding read_all":         {domain.Identity{Subject: "svc-1", Audience: domain.AudienceService, Scopes: readAll}, true},
		"service without read_all":         {domain.Identity{Subject: "svc-1", Audience: domain.AudienceService}, true},
		"a dm audience holding read_all":   {domain.Identity{Subject: "dana", Audience: "dm", Scopes: readAll}, true},
		"anonymous, even holding read_all": {domain.Identity{Subject: "session:x", Audience: domain.AudienceAnonymous, Scopes: readAll}, false},
		"anonymous":                        {domain.Anonymous(), false},
		"no audience, no grant":            {domain.Identity{Subject: "x"}, false},
	} {
		assert.Equal(t, tc.want, as(s, tc.id).MayOnSession(domain.ActionRead), name)
	}
}
