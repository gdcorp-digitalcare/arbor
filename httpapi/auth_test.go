package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// fakeAuth decides identities by a credential of its own scheme ("who"),
// standing in for a deployment's authenticator.
type fakeAuth struct{}

func (fakeAuth) Authenticate(_ context.Context, c domain.Credential) (domain.Identity, bool, error) {
	if c.Scheme != "who" {
		return domain.Identity{}, false, nil
	}
	switch who := c.Token; who {
	case "broken":
		return domain.Identity{}, true, domain.Unauthenticated("bad badge")
	default:
		return domain.Identity{Subject: who, Audience: domain.AudienceEmployee}, true, nil
	}
}

type scopesFn func(domain.Identity) []string

func (f scopesFn) Scopes(id domain.Identity) []string { return f(id) }

// The edge authenticates through whatever chain it is given and adds the
// authorizer's scopes to what the credential carried.
func TestAuthenticatorAndAuthorizerAreSeams(t *testing.T) {
	e := newEnv(t)
	e.deps.Authentication = auth.Delegation{Next: auth.Chain{Links: []domain.Authenticator{fakeAuth{}}}}
	e.deps.Authorizer = scopesFn(func(id domain.Identity) []string {
		if id.Audience == domain.AudienceEmployee {
			return []string{domain.ScopeAdminRead}
		}
		return nil
	})
	var seen domain.Identity
	e.deps.FindSessions = findFn(func(ctx context.Context, _ domain.SessionFilter) ([]domain.Session, error) {
		seen = domain.IdentityFrom(ctx)
		return nil, nil
	})

	rec := do(t, e.handler(), http.MethodGet, "/v1/sessions", nil, header("Authorization", "Who ops"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "ops", seen.Subject)
	assert.Contains(t, seen.Scopes, domain.ScopeAdminRead, "the authorizer's scope let the operator in")

	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions", nil, header("Authorization", "Who broken"))
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())

	// nobody: anonymous with the anonymous scopes, so the admin route is closed
	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions", nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())

	// a JWT is not this chain's to judge: the fake steps aside, and a
	// credential no authenticator handles is refused, never anonymous
	rec = do(t, e.handler(), http.MethodGet, "/v1/sessions", nil, bearer(e.token(t, "alice", domain.AudienceService, domain.ScopeAdminRead)))
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	_ = usecase.ReadLedgerQuery{}
}
