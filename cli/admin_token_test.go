package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// arbor admin token --partition binds the token to a partition (the
// partition claim, docs/2026-10-04-design-access.md §6); without it the token carries
// none.
func TestAdminTokenPartitionClaim(t *testing.T) {
	mint := func(args ...string) (string, error) {
		var err error
		out := capture(t, func() {
			root := newRoot()
			root.SetArgs(append([]string{"admin", "token", "--secret", "s3cret", "--subject", "pat", "--audience", "player"}, args...))
			err = root.ExecuteContext(context.Background())
		})
		return strings.TrimSpace(out), err
	}
	claimsOf := func(tok string) jwt.MapClaims {
		var c jwt.MapClaims
		_, _, err := jwt.NewParser().ParseUnverified(tok, &c)
		require.NoError(t, err)
		return c
	}

	tok, err := mint("--partition", "acme")
	require.NoError(t, err)
	assert.Equal(t, "acme", claimsOf(tok)["partition"])

	tok, err = mint()
	require.NoError(t, err)
	_, has := claimsOf(tok)["partition"]
	assert.False(t, has)

	_, err = mint("--partition", "not a key")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
}
