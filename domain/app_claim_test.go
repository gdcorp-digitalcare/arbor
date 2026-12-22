package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The audience claim (docs/2026-11-11-design-identity.md §4.4): an identity from an
// outside issuer names the apps its token is for, and is held to them; the
// node's own identities name none and stand at every app.
func TestIdentityInApp(t *testing.T) {
	own := domain.Identity{Subject: "alice", Audience: domain.AudienceCustomer}
	operator := domain.Identity{Subject: "op", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminWrite, domain.ScopeSessionsReadAll}}
	outside := domain.Identity{Subject: "user:95c9", Audience: "member", Issuer: "https://id.example.test/t/1", Apps: []string{"demo"}}
	two := domain.Identity{Subject: "user:95c9", Audience: "member", Issuer: "https://id.example.test/t/1", Apps: []string{"demo", "desk"}}

	for _, app := range []string{"demo", "other", ""} {
		assert.NoError(t, own.InApp(app), "the node's own token names no apps: %q", app)
		assert.NoError(t, operator.InApp(app), "an operator's own token names no apps: %q", app)
	}
	assert.NoError(t, outside.InApp("demo"))
	assert.NoError(t, two.InApp("demo"))
	assert.NoError(t, two.InApp("desk"))

	for _, c := range []struct {
		id  domain.Identity
		app string
	}{{outside, "other"}, {outside, ""}, {two, "other"}, {outside, "dem"}, {outside, "Demo"}} {
		err := c.id.InApp(c.app)
		require.Error(t, err, "%v at %q", c.id.Apps, c.app)
		assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
		d := domain.As(err).Details
		require.Len(t, d, 1)
		assert.Equal(t, "aud", d[0].Field)
		assert.Equal(t, domain.CodeAppClaim, d[0].Code)
		assert.Equal(t, "app_claim", d[0].Code, "the wire's detail code")
		assert.Contains(t, d[0].Value, "demo", "the detail names the token's apps")
	}
	assert.Equal(t, "demo,desk", domain.As(two.InApp("other")).Details[0].Value)

	// an outside identity naming no app at all stands at none: an empty list
	// is never the node's own "no claim"
	none := domain.Identity{Subject: "user:95c9", Audience: "member", Issuer: "https://id.example.test/t/1", Apps: []string{}}
	assert.True(t, domain.HasCode(none.InApp("demo"), domain.CodeForbidden))
	assert.True(t, domain.HasCode(domain.Identity{Subject: "user:1", Audience: "member", Issuer: "https://id.example.test/t/1"}.InApp("demo"), domain.CodeForbidden))
}

// A delegating actor held to apps keeps the person it acts for held to
// them: delegating never widens where the caller stands (as the partition
// claim, TestDelegatedKeepsTheActorsClaim).
func TestDelegatedKeepsTheActorsApps(t *testing.T) {
	person := domain.Identity{Subject: "pat", Audience: "player"}
	free := domain.Identity{Subject: "bff", Audience: domain.AudienceService}
	assert.Nil(t, domain.Delegated(person, free).Apps)
	assert.NoError(t, domain.Delegated(person, free).InApp("other"))

	bound := domain.Identity{Subject: "agent:1", Audience: "agent", Issuer: "https://id.example.test/t/1", Apps: []string{"demo"}}
	got := domain.Delegated(person, bound)
	assert.Equal(t, []string{"demo"}, got.Apps)
	assert.Equal(t, bound.Issuer, got.Issuer)
	assert.NoError(t, got.InApp("demo"))
	assert.True(t, domain.HasCode(got.InApp("other"), domain.CodeForbidden))

	// a person already held to apps is held to those the actor's also name
	held := domain.Identity{Subject: "user:2", Audience: "member", Issuer: "https://id.example.test/t/1", Apps: []string{"demo", "desk"}}
	both := domain.Delegated(held, domain.Identity{Subject: "agent:1", Audience: "agent", Issuer: held.Issuer, Apps: []string{"desk", "ops"}})
	assert.Equal(t, []string{"desk"}, both.Apps)
}
