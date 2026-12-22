package auth_test

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/directory"
	dirmem "github.com/loaapp/arbor/directory/store/memory"
	"github.com/loaapp/arbor/domain"
)

// redeemed puts an invite for subject and redeems it, returning the row.
func redeemed(t *testing.T, s *dirmem.Store, code, subject string, attrs map[string]string) directory.ManagedIdentity {
	t.Helper()
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: code, Subject: subject, Audience: domain.AudienceEmployee, Attributes: attrs,
		CreatedBy: "admin", CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}, t0))
	m, err := s.RedeemInvite(ctx, code, "Sam", t0)
	require.NoError(t, err)
	return m
}

func withBearer(tok string) domain.Credential {
	if tok == "" {
		return domain.Credential{}
	}
	return domain.Credential{Scheme: domain.CredentialBearer, Token: tok}
}

func TestIdentityTokenCarriesIIDAndGenerationAndLivesLong(t *testing.T) {
	iss, _ := newIssuer(t)
	s := dirmem.New()
	m := redeemed(t, s, "c1", "u_sam", nil)
	tok, err := iss.MintIdentityToken(ctx, m)
	require.NoError(t, err)

	var claims jwt.MapClaims
	_, _, err = jwt.NewParser().ParseUnverified(tok, &claims)
	require.NoError(t, err)
	assert.Equal(t, "u_sam", claims["sub"])
	assert.Equal(t, "u_sam", claims["iid"])
	assert.EqualValues(t, 1, claims["gen"])
	assert.Equal(t, []any{"employee"}, claims["aud"])
	assert.Nil(t, claims["scopes"], "scopes are read off the row, never carried")
	exp, err := claims.GetExpirationTime()
	require.NoError(t, err)
	assert.Equal(t, t0.Add(auth.DefaultIdentityTTL), exp.UTC())

	iss2, _ := newIssuer(t, auth.WithIdentityTTL(time.Hour))
	tok, err = iss2.MintIdentityToken(ctx, m)
	require.NoError(t, err)
	_, _, err = jwt.NewParser().ParseUnverified(tok, &claims)
	require.NoError(t, err)
	exp, _ = claims.GetExpirationTime()
	assert.Equal(t, t0.Add(time.Hour), exp.UTC())

	_, err = iss.MintIdentityToken(ctx, directory.ManagedIdentity{Subject: "u_pending", Audience: domain.AudienceEmployee})
	assert.Error(t, err, "a pending identity (generation 0) gets no token")
}

// The plain JWT verifier refuses a managed token: without the users
// authenticator nothing would check its revocation.
func TestVerifyRefusesAManagedToken(t *testing.T) {
	iss, _ := newIssuer(t)
	m := redeemed(t, dirmem.New(), "c1", "u_sam", nil)
	tok, err := iss.MintIdentityToken(ctx, m)
	require.NoError(t, err)
	_, err = iss.Verify(ctx, tok)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "%v", err)
	_, _, err = auth.JWT{Verifier: iss}.Authenticate(ctx, withBearer(tok))
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "%v", err)
}

func TestUsersAuthenticatesAManagedTokenFromTheRow(t *testing.T) {
	iss, _ := newIssuer(t)
	s := dirmem.New()
	m := redeemed(t, s, "c1", "u_sam", map[string]string{"scopes": "admin:write", "groups": "dm"})
	tok, err := iss.MintIdentityToken(ctx, m)
	require.NoError(t, err)
	users := auth.Users{Tokens: iss, Identities: s}

	id, handled, err := users.Authenticate(ctx, withBearer(tok))
	require.NoError(t, err)
	assert.True(t, handled)
	assert.Equal(t, "u_sam", id.Subject)
	assert.Equal(t, domain.AudienceEmployee, id.Audience)
	assert.Equal(t, []string{"admin:write"}, id.Scopes, "the attribute's scopes; the authorizer adds the audience's at the edge")
	assert.Equal(t, map[string][]string{"scopes": {"admin:write"}, "groups": {"dm"}}, id.Attributes)
}

func TestUsersStepsAsideForEverythingElse(t *testing.T) {
	iss, _ := newIssuer(t)
	users := auth.Users{Tokens: iss, Identities: dirmem.New()}
	plain, err := iss.MintUserToken(ctx, "alice", domain.AudienceEmployee, nil, time.Hour)
	require.NoError(t, err)
	session, err := iss.MintSessionToken(ctx, "s1")
	require.NoError(t, err)
	for name, r := range map[string]domain.Credential{
		"no header":     withBearer(""),
		"plain jwt":     withBearer(plain),
		"session token": withBearer(session),
		"static token":  withBearer("4f1c0ffee"),
		"basic auth":    {Scheme: "basic", Token: "Zm9vOmJhcg=="},
	} {
		_, handled, err := users.Authenticate(ctx, r)
		assert.NoError(t, err, name)
		assert.False(t, handled, name)
	}
}

func TestUsersRefusesRevokedUnknownReissuedAndExpired(t *testing.T) {
	iss, clock := newIssuer(t, auth.WithIdentityTTL(48*time.Hour))
	s := dirmem.New()
	users := auth.Users{Tokens: iss, Identities: s}
	m := redeemed(t, s, "c1", "u_sam", nil)
	old, err := iss.MintIdentityToken(ctx, m)
	require.NoError(t, err)

	// unknown: a token for a row that does not exist
	ghost, err := iss.MintIdentityToken(ctx, directory.ManagedIdentity{Subject: "u_ghost", Audience: domain.AudienceCustomer, Generation: 1})
	require.NoError(t, err)
	_, handled, err := users.Authenticate(ctx, withBearer(ghost))
	assert.True(t, handled)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "%v", err)

	// revoked
	_, err = s.RevokeIdentity(ctx, "u_sam", t0.Add(time.Minute))
	require.NoError(t, err)
	_, handled, err = users.Authenticate(ctx, withBearer(old))
	assert.True(t, handled)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "%v", err)

	// reissued: the fresh invite's redeem restores the row at the next
	// generation; the old token stays refused, the new one works
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "c2", Subject: "u_sam", Audience: domain.AudienceEmployee, CreatedBy: "admin", CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}, t0.Add(2*time.Minute)))
	m, err = s.RedeemInvite(ctx, "c2", "", t0.Add(3*time.Minute))
	require.NoError(t, err)
	fresh, err := iss.MintIdentityToken(ctx, m)
	require.NoError(t, err)
	_, handled, err = users.Authenticate(ctx, withBearer(old))
	assert.True(t, handled)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "the reissue retired it: %v", err)
	id, _, err := users.Authenticate(ctx, withBearer(fresh))
	require.NoError(t, err)
	assert.Equal(t, "u_sam", id.Subject)

	// expired
	clock.Advance(49 * time.Hour)
	_, handled, err = users.Authenticate(ctx, withBearer(fresh))
	assert.True(t, handled)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "%v", err)
}

// In a chain users goes first: it takes managed tokens, and a plain token
// falls through to jwt as before.
func TestChainWithUsersFirst(t *testing.T) {
	iss, _ := newIssuer(t)
	s := dirmem.New()
	chain := auth.Chain{Links: []domain.Authenticator{auth.Builtin(auth.Users{Tokens: iss, Identities: s}), auth.Builtin(auth.JWT{Verifier: iss})}}
	m := redeemed(t, s, "c1", "u_sam", nil)
	managed, err := iss.MintIdentityToken(ctx, m)
	require.NoError(t, err)
	plain, err := iss.MintUserToken(ctx, "alice", domain.AudienceService, nil, time.Hour)
	require.NoError(t, err)

	id, _, err := chain.Authenticate(ctx, withBearer(managed))
	require.NoError(t, err)
	assert.Equal(t, "u_sam", id.Subject)
	id, _, err = chain.Authenticate(ctx, withBearer(plain))
	require.NoError(t, err)
	assert.Equal(t, "alice", id.Subject)
}
