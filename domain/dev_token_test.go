package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A development node's participant token (POST /v1/dev/tokens, field
// report finding 10): a subject (or one made of the name), an audience no
// one reserved, and the participant's three session scopes.
func TestDevTokenRequest(t *testing.T) {
	r, err := domain.DevTokenRequest{Subject: "pat", Audience: "customer"}.Normalize()
	require.NoError(t, err)
	assert.Equal(t, domain.DevTokenRequest{Subject: "pat", Audience: "customer"}, r)

	r, err = domain.DevTokenRequest{Audience: "employee", Name: "  Sam O'Neil "}.Normalize()
	require.NoError(t, err)
	assert.Equal(t, "dev-sam-o-neil", r.Subject, "no subject: dev-<the name's slug>")
	assert.Equal(t, "Sam O'Neil", r.Name)

	for _, c := range []struct {
		name  string
		req   domain.DevTokenRequest
		field string
	}{
		{"no subject and no name", domain.DevTokenRequest{Audience: "customer"}, "subject"},
		{"a name with nothing to slug", domain.DevTokenRequest{Audience: "customer", Name: "!!"}, "subject"},
		{"a session token's subject", domain.DevTokenRequest{Subject: "session:s1", Audience: "customer"}, "subject"},
		{"a space", domain.DevTokenRequest{Subject: "pat smith", Audience: "customer"}, "subject"},
		{"no audience", domain.DevTokenRequest{Subject: "pat"}, "audience"},
		{"a malformed audience", domain.DevTokenRequest{Subject: "pat", Audience: "Customer"}, "audience"},
		{"anonymous", domain.DevTokenRequest{Subject: "pat", Audience: domain.AudienceAnonymous}, "audience"},
		{"service", domain.DevTokenRequest{Subject: "pat", Audience: domain.AudienceService}, "audience"},
		{"authenticated", domain.DevTokenRequest{Subject: "pat", Audience: domain.AudienceAuthenticated}, "audience"},
	} {
		_, err := c.req.Normalize()
		require.Error(t, err, c.name)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", c.name, err)
		assert.Equal(t, c.field, domain.As(err).Details[0].Field, c.name)
	}

	assert.Equal(t, []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}, domain.DevTokenScopes())
}
