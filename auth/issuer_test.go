package auth_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

var (
	ctx    = context.Background()
	t0     = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	secret = []byte("test-secret-do-not-use")
)

func newIssuer(t *testing.T, opts ...auth.Option) (*auth.Issuer, *memory.Clock) {
	t.Helper()
	clock := memory.NewClock(t0)
	return auth.NewIssuer(secret, "arbor-test", clock, opts...), clock
}

func TestSessionTokenRoundTrip(t *testing.T) {
	iss, _ := newIssuer(t)
	tok, err := iss.MintSessionToken(ctx, "s1")
	require.NoError(t, err)
	require.NotEmpty(t, tok)

	id, err := iss.Verify(ctx, tok)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionTokenSubject("s1"), id.Subject)
	assert.Equal(t, domain.AudienceAnonymous, id.Audience)
	assert.True(t, id.IsAnonymous())
	assert.True(t, id.HasScope(domain.ScopeSessionsCreate))
	assert.True(t, id.HasScope(domain.ScopeSessionsWrite))
	assert.False(t, id.HasScope(domain.ScopeAdminRead))

	// The wire claims: sub, aud, sid, exp = now + 24h, iss.
	var claims jwt.MapClaims
	_, _, err = jwt.NewParser().ParseUnverified(tok, &claims)
	require.NoError(t, err)
	assert.Equal(t, "session:s1", claims["sub"])
	assert.Equal(t, "s1", claims["sid"])
	assert.Equal(t, "arbor-test", claims["iss"])
	aud, err := claims.GetAudience()
	require.NoError(t, err)
	assert.Equal(t, jwt.ClaimStrings{"anonymous"}, aud)
	exp, err := claims.GetExpirationTime()
	require.NoError(t, err)
	assert.Equal(t, t0.Add(24*time.Hour).Unix(), exp.Unix())
}

func TestSessionTTLOption(t *testing.T) {
	iss, _ := newIssuer(t, auth.WithSessionTTL(time.Minute))
	tok, err := iss.MintSessionToken(ctx, "s1")
	require.NoError(t, err)
	var claims jwt.MapClaims
	_, _, err = jwt.NewParser().ParseUnverified(tok, &claims)
	require.NoError(t, err)
	exp, err := claims.GetExpirationTime()
	require.NoError(t, err)
	assert.Equal(t, t0.Add(time.Minute).Unix(), exp.Unix())
}

func TestExpiryUsesInjectedClock(t *testing.T) {
	iss, clock := newIssuer(t)
	tok, err := iss.MintSessionToken(ctx, "s1")
	require.NoError(t, err)

	clock.Advance(24*time.Hour - time.Second)
	_, err = iss.Verify(ctx, tok)
	require.NoError(t, err, "still valid one second before expiry")

	clock.Advance(2 * time.Second)
	_, err = iss.Verify(ctx, tok)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "got %v", err)
	assert.Contains(t, domain.As(err).Reason, "expired")
}

func TestTamperedToken(t *testing.T) {
	iss, _ := newIssuer(t)
	tok, err := iss.MintSessionToken(ctx, "s1")
	require.NoError(t, err)

	parts := strings.Split(tok, ".")
	require.Len(t, parts, 3)
	// Flip a character in the payload; the signature no longer matches.
	payload := []byte(parts[1])
	if payload[0] == 'a' {
		payload[0] = 'b'
	} else {
		payload[0] = 'a'
	}
	tampered := parts[0] + "." + string(payload) + "." + parts[2]

	_, err = iss.Verify(ctx, tampered)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "got %v", err)
}

func TestWrongSecret(t *testing.T) {
	iss, _ := newIssuer(t)
	tok, err := iss.MintSessionToken(ctx, "s1")
	require.NoError(t, err)

	other := auth.NewIssuer([]byte("another-secret"), "arbor-test", memory.NewClock(t0))
	_, err = other.Verify(ctx, tok)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "got %v", err)
}

func TestMissingAndMalformedToken(t *testing.T) {
	iss, _ := newIssuer(t)
	for _, tok := range []string{"", "not-a-jwt", "a.b.c"} {
		_, err := iss.Verify(ctx, tok)
		require.Error(t, err, "token %q", tok)
		assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "token %q: %v", tok, err)
	}
}

func TestAlgorithmConfusionRejected(t *testing.T) {
	// A token signed with "none" must never verify, even with a valid shape.
	iss, _ := newIssuer(t)
	tok, err := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{
		"sub": "alice", "aud": "service", "exp": t0.Add(time.Hour).Unix(),
	}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err)
	_, err = iss.Verify(ctx, tok)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "got %v", err)
}

func TestUserTokenUnionsScopes(t *testing.T) {
	iss, _ := newIssuer(t)
	tok, err := iss.MintUserToken(ctx, "alice", domain.AudienceEmployee, []string{"custom:x", domain.ScopeSessionsRead}, time.Hour)
	require.NoError(t, err)

	id, err := iss.Verify(ctx, tok)
	require.NoError(t, err)
	assert.Equal(t, "alice", id.Subject)
	assert.Equal(t, domain.AudienceEmployee, id.Audience)
	assert.False(t, id.IsAnonymous())
	for _, s := range []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeAdminRead, "custom:x"} {
		assert.True(t, id.HasScope(s), "missing %s in %v", s, id.Scopes)
	}
	assert.False(t, id.HasScope(domain.ScopeAdminWrite))
	// No duplicates from the union.
	seen := map[string]bool{}
	for _, s := range id.Scopes {
		assert.False(t, seen[s], "duplicate scope %s", s)
		seen[s] = true
	}
}

func TestServiceHasAdminWrite(t *testing.T) {
	iss, _ := newIssuer(t)
	tok, err := iss.MintUserToken(ctx, "svc", domain.AudienceService, nil, time.Hour)
	require.NoError(t, err)
	id, err := iss.Verify(ctx, tok)
	require.NoError(t, err)
	assert.True(t, id.HasScope(domain.ScopeAdminWrite))
}

// The audience set is open (model.md §4): a well-formed audience the
// platform has never heard of verifies, and holds what the scope table gives
// an audience with no row; a malformed one is refused at mint and at verify.
func TestOpenAudienceVerifiesMalformedRejected(t *testing.T) {
	iss, _ := newIssuer(t)
	tok, err := iss.MintUserToken(ctx, "x", domain.Audience("martian"), nil, time.Hour)
	require.NoError(t, err)
	id, err := iss.Verify(ctx, tok)
	require.NoError(t, err)
	assert.Equal(t, domain.Audience("martian"), id.Audience)
	assert.Equal(t, auth.UserScopes(), id.Scopes, "an unmapped audience holds the user scopes")

	_, err = iss.MintUserToken(ctx, "x", domain.Audience("Mar tian"), nil, time.Hour)
	assert.True(t, domain.HasCode(err, "req.invalid"), "got %v", err)

	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": "arbor-test", "sub": "x", "aud": "Mar tian", "iat": t0.Unix(), "exp": t0.Add(time.Hour).Unix(),
	}).SignedString(secret)
	require.NoError(t, err)
	_, err = iss.Verify(ctx, raw)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "got %v", err)
	assert.Contains(t, domain.As(err).Reason, "audience")
}

func TestWrongIssuerRejected(t *testing.T) {
	other := auth.NewIssuer(secret, "someone-else", memory.NewClock(t0))
	tok, err := other.MintUserToken(ctx, "x", domain.AudienceCustomer, nil, time.Hour)
	require.NoError(t, err)
	iss, _ := newIssuer(t)
	_, err = iss.Verify(ctx, tok)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "got %v", err)
}

func TestCustomScopeResolver(t *testing.T) {
	custom := auth.StaticScopes{domain.AudienceCustomer: {"only:this"}}
	iss, _ := newIssuer(t, auth.WithScopes(custom))
	tok, err := iss.MintUserToken(ctx, "bob", domain.AudienceCustomer, nil, time.Hour)
	require.NoError(t, err)
	id, err := iss.Verify(ctx, tok)
	require.NoError(t, err)
	assert.Equal(t, []string{"only:this"}, id.Scopes)
}

func TestDefaultScopesTable(t *testing.T) {
	s := auth.DefaultScopes()
	sessions := []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
	// every audience but anonymous may pull the node's packages (docs/2026-10-10-design-application.md §8)
	user := append(slices.Clone(sessions), domain.ScopePackagesRead)
	assert.ElementsMatch(t, sessions, s.Scopes(domain.Identity{Audience: domain.AudienceAnonymous}), "anonymous holds no packages:read")
	assert.ElementsMatch(t, user, auth.UserScopes())
	assert.ElementsMatch(t, user, s.Scopes(domain.Identity{Subject: "c", Audience: domain.AudienceCustomer}))
	assert.ElementsMatch(t, append(slices.Clone(user), domain.ScopeAdminRead, domain.ScopeSessionsReadAll),
		s.Scopes(domain.Identity{Subject: "e", Audience: domain.AudienceEmployee}), "employee is a default operator audience")
	assert.ElementsMatch(t, append(slices.Clone(user), domain.ScopeAdminRead, domain.ScopeAdminWrite, domain.ScopeSessionsReadAll),
		s.Scopes(domain.Identity{Subject: "s", Audience: domain.AudienceService}), "service is a default operator audience")
	assert.ElementsMatch(t, user, s.Scopes(domain.Identity{Subject: "m", Audience: "martian"}), "an audience with no row: the user scopes")
	assert.Equal(t, []domain.Audience{domain.AudienceCustomer, domain.AudienceEmployee, domain.AudienceService}, s.Audiences())
}

// The mapping is deployment config (--operator-audiences, --audience-scopes):
// the RPG deployment makes dm its operator and gives player a narrow row.
func TestScopeTableFromConfig(t *testing.T) {
	rows, err := auth.ParseAudienceScopes("dm=sessions:create+sessions:read+sessions:write, player=sessions:read+sessions:write,ghost=")
	require.NoError(t, err)
	assert.Equal(t, map[domain.Audience][]string{
		"dm":     {domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite},
		"player": {domain.ScopeSessionsRead, domain.ScopeSessionsWrite},
		"ghost":  {},
	}, rows)
	tbl, err := auth.NewScopeTable([]domain.Audience{"dm", domain.AudienceService}, rows)
	require.NoError(t, err)

	dm := domain.Identity{Subject: "d", Audience: "dm"}
	assert.ElementsMatch(t, []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}, tbl.Scopes(dm))
	assert.Equal(t, domain.CallerOperator, domain.KindOf(auth.Authorize(dm, tbl), false))
	assert.ElementsMatch(t, []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}, tbl.Scopes(domain.Identity{Subject: "p", Audience: "player"}))
	assert.Empty(t, tbl.Scopes(domain.Identity{Subject: "g", Audience: "ghost"}))
	emp := auth.Authorize(domain.Identity{Subject: "e", Audience: domain.AudienceEmployee}, tbl)
	assert.ElementsMatch(t, []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopePackagesRead, domain.ScopeAdminRead}, emp.Scopes,
		"employee keeps its default row but is no operator here")
	assert.Equal(t, domain.CallerOutsider, domain.KindOf(emp, false))
	assert.Equal(t, []domain.Audience{"customer", "dm", "employee", "ghost", "player", "service"}, tbl.Audiences())

	for name, tc := range map[string]struct {
		operators []domain.Audience
		rows      map[domain.Audience][]string
		field     string
	}{
		"anonymous as an operator":    {[]domain.Audience{domain.AudienceAnonymous}, nil, "operator_audiences"},
		"a malformed operator":        {[]domain.Audience{"D M"}, nil, "operator_audiences"},
		"anonymous given read_all":    {nil, map[domain.Audience][]string{domain.AudienceAnonymous: {domain.ScopeSessionsReadAll}}, "audience_scopes.anonymous"},
		"anonymous given admin:read":  {nil, map[domain.Audience][]string{domain.AudienceAnonymous: {domain.ScopeAdminRead}}, "audience_scopes.anonymous"},
		"anonymous given packages":    {nil, map[domain.Audience][]string{domain.AudienceAnonymous: {domain.ScopePackagesRead}}, "audience_scopes.anonymous"},
		"an unknown scope":            {nil, map[domain.Audience][]string{"dm": {"root"}}, "audience_scopes.dm"},
		"a malformed mapped audience": {nil, map[domain.Audience][]string{"DM": {domain.ScopeSessionsRead}}, "audience_scopes.DM"},
	} {
		_, err := auth.NewScopeTable(tc.operators, tc.rows)
		de := domain.As(err)
		if assert.NotNil(t, de, name) {
			assert.Equal(t, tc.field, de.Details[0].Field, name)
		}
	}
	_, err = auth.ParseAudienceScopes("dm")
	assert.True(t, domain.HasCode(err, "req.invalid"), "no = is a format error")

	// anonymous is never an operator, whatever its scopes
	anon := auth.Authorize(domain.Identity{Subject: "session:s", Audience: domain.AudienceAnonymous}, tbl)
	assert.Equal(t, domain.CallerOutsider, domain.KindOf(anon, false))
}

var _ domain.TokenIssuer = (*auth.Issuer)(nil)
