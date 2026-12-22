package auth_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// cred is a credential as the edge reads it: local says the request came
// from loopback with no forwarding header; header is an Authorization
// header's "<scheme> <token>", "" for none.
func cred(local bool, header string) domain.Credential {
	c := domain.Credential{Local: local}
	if scheme, tok, ok := strings.Cut(header, " "); ok {
		c.Scheme, c.Token = strings.ToLower(scheme), tok
	}
	return c
}

// remote and loopback are an empty credential from another machine (or
// proxied) and from this one.
var (
	remote   = cred(false, "")
	loopback = cred(true, "")
)

func TestLocalTrustsLoopbackWithoutCredentialsOnlyWhenAsked(t *testing.T) {
	ctx := context.Background()
	l := auth.Local{TrustLoopback: true}
	id, handled, err := l.Authenticate(ctx, loopback)
	require.NoError(t, err)
	assert.True(t, handled)
	assert.Equal(t, "local", id.Subject)
	assert.Equal(t, domain.AudienceEmployee, id.Audience)
	assert.ElementsMatch(t, auth.AllScopes(), id.Scopes, "the operator holds every coarse scope")
	assert.ElementsMatch(t, domain.CoarseScopes(), auth.AllScopes(), "every one: packages:read too, so npm on this machine pulls from the local node with no token")

	_, handled, _ = l.Authenticate(ctx, remote)
	assert.False(t, handled, "another machine, or a proxied request, is nobody (the edge decides Local: TestTheEdgeBuildsTheCredential)")
	_, handled, _ = auth.Local{}.Authenticate(ctx, loopback)
	assert.False(t, handled, "not without TrustLoopback")
	for addr, want := range map[string]bool{"127.0.0.1:5000": true, "[::1]:5000": true, "localhost:1": true, "10.0.0.7:5000": false, "[2001:db8::1]:1": false} {
		assert.Equal(t, want, auth.IsLoopback(addr), addr)
	}
}

func TestLocalTokenIsTheOperatorAndOtherTokensAreNotItsToJudge(t *testing.T) {
	ctx := context.Background()
	l := auth.Local{Token: "s3cret", Subject: "ops", Audience: domain.AudienceService, Scopes: []string{domain.ScopeAdminRead}}
	id, handled, err := l.Authenticate(ctx, cred(false, "Bearer s3cret"))
	require.NoError(t, err)
	assert.True(t, handled)
	assert.Equal(t, domain.Identity{Subject: "ops", Audience: domain.AudienceService, Scopes: []string{domain.ScopeAdminRead}}, id)
	_, handled, err = l.Authenticate(ctx, cred(false, "Bearer eyJ.some.jwt"))
	require.NoError(t, err)
	assert.False(t, handled, "another credential: the next authenticator's")
	_, handled, _ = auth.Local{}.Authenticate(ctx, cred(true, "Bearer anything"))
	assert.False(t, handled, "no static token configured")
}

func TestChainFirstHandledWinsAndNoneIsAnonymous(t *testing.T) {
	ctx := context.Background()
	iss := auth.NewIssuer([]byte("k"), "arbor", memory.NewClock(time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)))
	tok, err := iss.MintUserToken(ctx, "alice", domain.AudienceCustomer, nil, time.Hour)
	require.NoError(t, err)
	chain := auth.Chain{Links: []domain.Authenticator{auth.Builtin(auth.Local{Token: "s3cret", TrustLoopback: true}), auth.Builtin(auth.JWT{Verifier: iss})}}

	id, handled, err := chain.Authenticate(ctx, cred(false, "Bearer "+tok))
	require.NoError(t, err)
	assert.True(t, handled)
	assert.Equal(t, "alice", id.Subject, "a JWT falls through Local to JWT")
	assert.Contains(t, id.Scopes, domain.ScopeSessionsRead, "the issuer's audience scopes ride on the identity")

	id, handled, err = chain.Authenticate(ctx, cred(false, "Bearer s3cret"))
	require.NoError(t, err)
	assert.True(t, handled)
	assert.Equal(t, "local", id.Subject)

	_, handled, err = chain.Authenticate(ctx, cred(false, "Bearer garbage"))
	require.Error(t, err, "a recognized scheme with a bad token is handled, with an error")
	assert.True(t, handled)
	assert.True(t, domain.HasCode(err, "auth.unauthenticated"))

	_, handled, err = chain.Authenticate(ctx, cred(false, "Basic abc"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "auth.unauthenticated"), "a scheme no authenticator handles")

	id, handled, err = chain.Authenticate(ctx, remote)
	require.NoError(t, err)
	assert.False(t, handled)
	assert.Equal(t, domain.Anonymous(), id)

	none := auth.Chain{Links: []domain.Authenticator{auth.Builtin(auth.None{})}}
	id, handled, err = none.Authenticate(ctx, loopback)
	require.NoError(t, err)
	assert.False(t, handled, "none: a caller with no credentials is anonymous")
	assert.Equal(t, domain.Anonymous(), id)
	_, handled, err = none.Authenticate(ctx, cred(true, "Bearer "+tok))
	assert.True(t, handled)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "none: a credential presented and handled by nobody is refused, never anonymous: %v", err)
	assert.Equal(t, "credential scheme not accepted", domain.As(err).Reason)
}

func TestAuthorizeUnionsTheResolversScopes(t *testing.T) {
	id := domain.Identity{Subject: "bob", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsWrite}}
	out := auth.Authorize(id, auth.DefaultScopes())
	assert.ElementsMatch(t, []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopePackagesRead, domain.ScopeAdminRead, domain.ScopeSessionsReadAll}, out.Scopes,
		"employee is a default operator audience: it also holds sessions:read_all")
	assert.Equal(t, id, auth.Authorize(id, nil), "nil adds nothing")
}

// Only the node's own authenticators may produce the reserved service
// audience, or anything else no credential carries: the chain turns such
// an identity from an authenticator the root did not mark into
// internal.authenticator (500) and refuses it, whatever the authenticator
// is; the same identity from a marked one passes.
func TestTheChainRefusesAReservedIdentityFromAnAuthenticatorItDidNotMark(t *testing.T) {
	ctx := context.Background()
	tok := cred(false, "Bearer outside")
	for name, id := range map[string]domain.Identity{
		"service":            {Subject: "svc", Audience: domain.AudienceService},
		"anonymous":          {Subject: "session:s1", Audience: domain.AudienceAnonymous},
		"authenticated":      {Subject: "x", Audience: domain.AudienceAuthenticated},
		"no subject":         {Audience: "player"},
		"malformed audience": {Subject: "x", Audience: "Not An Audience"},
		"internal":           {Subject: "x", Audience: "player", Internal: true},
	} {
		outside := auth.NewStatic(map[string]domain.Identity{"outside": id})
		_, handled, err := auth.Chain{Links: []domain.Authenticator{outside}}.Authenticate(ctx, tok)
		assert.True(t, handled, name)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, auth.CodeAuthenticator), "%s: %v", name, err)

		got, _, err := auth.Chain{Links: []domain.Authenticator{auth.Builtin(outside)}}.Authenticate(ctx, tok)
		require.NoError(t, err, "%s: the node's own may", name)
		assert.Equal(t, id.Subject, got.Subject, name)
	}
	ok := auth.NewStatic(map[string]domain.Identity{"outside": {Subject: "ana", Audience: "player"}})
	got, handled, err := auth.Chain{Links: []domain.Authenticator{ok}}.Authenticate(ctx, tok)
	require.NoError(t, err, "an ordinary identity from an outside authenticator passes")
	assert.True(t, handled)
	assert.Equal(t, "ana", got.Subject)
}
