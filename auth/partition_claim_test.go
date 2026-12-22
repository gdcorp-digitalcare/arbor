package auth_test

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
)

// The partition claim (docs/2026-10-04-design-access.md §6): minted by the BFF with
// InPartition, read by Verify onto the identity, never invented.
func TestUserTokenCarriesThePartitionClaim(t *testing.T) {
	iss, _ := newIssuer(t)
	tok, err := iss.MintUserToken(ctx, "pat", "player", nil, time.Hour, auth.InPartition("acme"))
	require.NoError(t, err)

	var claims jwt.MapClaims
	_, _, err = jwt.NewParser().ParseUnverified(tok, &claims)
	require.NoError(t, err)
	assert.Equal(t, "acme", claims["partition"])

	id, err := iss.Verify(ctx, tok)
	require.NoError(t, err)
	assert.Equal(t, "acme", id.Partition)
	assert.Equal(t, "pat", id.Subject)
}

func TestUserTokenWithoutTheClaimHasNone(t *testing.T) {
	iss, _ := newIssuer(t)
	tok, err := iss.MintUserToken(ctx, "pat", "player", nil, time.Hour)
	require.NoError(t, err)
	var claims jwt.MapClaims
	_, _, err = jwt.NewParser().ParseUnverified(tok, &claims)
	require.NoError(t, err)
	_, has := claims["partition"]
	assert.False(t, has, "no claim is written when none is asked for")

	id, err := iss.Verify(ctx, tok)
	require.NoError(t, err)
	assert.Equal(t, "", id.Partition)

	// a session token carries none either
	tok, err = iss.MintSessionToken(ctx, "s1")
	require.NoError(t, err)
	id, err = iss.Verify(ctx, tok)
	require.NoError(t, err)
	assert.Equal(t, "", id.Partition)
}

func TestMintRefusesAMalformedPartitionClaim(t *testing.T) {
	iss, _ := newIssuer(t)
	_, err := iss.MintUserToken(ctx, "pat", "player", nil, time.Hour, auth.InPartition("has space"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	assert.Equal(t, "partition", domain.As(err).Details[0].Field)
}

func TestVerifyRefusesAMalformedPartitionClaim(t *testing.T) {
	iss, _ := newIssuer(t)
	forged := jwt.MapClaims{"iss": "arbor-test", "sub": "pat", "aud": "player", "exp": t0.Add(time.Hour).Unix(), "partition": "no/slashes"}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, forged).SignedString(secret)
	require.NoError(t, err)
	_, err = iss.Verify(ctx, tok)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "%v", err)
}
