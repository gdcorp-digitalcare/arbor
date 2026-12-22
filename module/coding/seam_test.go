package coding_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine/fault"
)

// The seam between Arbor's error (domain.Error) and the workspace engine's
// (the workspace module's engine/fault): neither package imports the other, and each reads
// the other's error by the envelope's four methods. These tests hold the
// two real types to each other; each package's own tests hold it to a
// stand-in.

// An embedder's error crosses into the engine intact: Arbor's domain.Error
// is read by fault.As with its code, reason, retryable hint and details,
// its cause still wrapped. The engine imports nothing of Arbor's for it:
// the two types share only the envelope's four methods.
func TestADomainErrorIsReadByTheEngine(t *testing.T) {
	root := errors.New("connection refused")
	theirs := domain.Unavailable("the secret plane", root).WithDetails(
		domain.Detail{Field: "ref", Code: "unresolved", Message: "no such secret", Value: "secret:gh_token"},
		domain.Detail{Message: "set it with arbor secret set"})
	err := fmt.Errorf("resolve: %w", theirs)

	fe := fault.As(err)
	require.NotNil(t, fe)
	assert.Equal(t, "unavailable", fe.Code)
	assert.Equal(t, "the secret plane", fe.Reason)
	assert.True(t, fe.Retryable)
	assert.Equal(t, []fault.Detail{
		{Field: "ref", Code: "unresolved", Message: "no such secret", Value: "secret:gh_token"},
		{Message: "set it with arbor secret set"},
	}, fe.Details)
	assert.ErrorIs(t, fe, root, "the cause stays wrapped")
	assert.True(t, fault.HasCode(err, "unavailable"))
	assert.True(t, fault.IsRetryable(err))

	refused := domain.New("auth.forbidden.connection_principal", "send the work to the participant's actor")
	assert.True(t, fault.HasCode(refused, "auth.forbidden"))
	assert.False(t, fault.IsRetryable(refused))
}

// And the engine's error crosses into the embedder the same way, there
// and back: nothing is lost in a round trip.
func TestAnEnginesErrorSurvivesTheRoundTrip(t *testing.T) {
	root := errors.New("exit status 128")
	ours := fault.New("conflict.git", "the push was refused").WithRetryable(true).WithCause(root).WithDetails(
		fault.Detail{Field: "remote", Code: "refused", Message: "non-fast-forward", Value: "origin"})

	de := domain.As(fmt.Errorf("push: %w", ours))
	require.NotNil(t, de)
	assert.Equal(t, "conflict.git", de.Code)
	assert.Equal(t, "the push was refused", de.Reason)
	assert.True(t, de.Retryable)
	assert.Equal(t, []domain.Detail{{Field: "remote", Code: "refused", Message: "non-fast-forward", Value: "origin"}}, de.Details)
	assert.ErrorIs(t, de, root)

	back := fault.As(fmt.Errorf("again: %w", de))
	require.NotNil(t, back)
	assert.Equal(t, ours.Code, back.Code)
	assert.Equal(t, ours.Reason, back.Reason)
	assert.Equal(t, ours.Retryable, back.Retryable)
	assert.Equal(t, ours.Details, back.Details)
	assert.ErrorIs(t, back, root)
}

// The outermost envelope in a chain is the one read, whichever package
// made it.
func TestTheOutermostEnvelopeIsReadAcrossTheSeam(t *testing.T) {
	inner := domain.NotFound("secret", "gh_token")
	outer := fault.New("unavailable.coding_credential", "the repository's credential does not resolve").WithCause(inner)
	assert.Same(t, outer, fault.As(fmt.Errorf("open: %w", outer)))
	assert.Equal(t, "unavailable.coding_credential", domain.CodeOf(outer))
}
