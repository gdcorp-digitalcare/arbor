package domain_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestError_CarriesCodeReasonAndDetails(t *testing.T) {
	err := domain.Invalid("session id is malformed",
		domain.FieldDetail("session_id", "format.uuid", "must be a UUID"),
	)

	var de *domain.Error
	require.True(t, errors.As(err, &de))
	assert.Equal(t, domain.CodeInvalidParams, de.Code)
	assert.Equal(t, "session id is malformed", de.Reason)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "session_id", de.Details[0].Field)
	assert.Equal(t, "format.uuid", de.Details[0].Code)
	assert.False(t, de.Retryable)
}

func TestError_HasCodeMatchesByPrefix(t *testing.T) {
	err := domain.NotFound("session", "abc")
	assert.Equal(t, "not_found.session", domain.CodeOf(err))
	assert.True(t, domain.HasCode(err, "not_found"))
	assert.True(t, domain.HasCode(err, "not_found.session"))
	assert.False(t, domain.HasCode(err, "not_found.agent"))
	assert.False(t, domain.HasCode(err, "not_"), "prefix match is segment-aware, not substring")
}

func TestError_WrappingPreservesCodeThroughFmtErrorf(t *testing.T) {
	inner := domain.Conflict(domain.CodeStaleEpoch, "epoch 4 is stale; current is 5")
	wrapped := fmt.Errorf("commit turn: %w", inner)

	assert.Equal(t, domain.CodeStaleEpoch, domain.CodeOf(wrapped))
	assert.True(t, domain.IsRetryable(wrapped), "stale epoch is retryable by default")
	assert.Contains(t, wrapped.Error(), "conflict.stale_epoch")
}

func TestError_NonDomainErrorIsInternal(t *testing.T) {
	err := errors.New("boom")
	assert.Equal(t, domain.CodeInternal, domain.CodeOf(err))
	assert.False(t, domain.IsRetryable(err))
	assert.Equal(t, "", domain.CodeOf(nil))
}

func TestError_CauseIsUnwrappable(t *testing.T) {
	cause := errors.New("connection reset")
	err := domain.Internal("store unavailable", cause).WithRetryable(true)
	assert.ErrorIs(t, err, cause)
	assert.True(t, domain.IsRetryable(err))
}

func TestError_CategoryIsFirstSegment(t *testing.T) {
	assert.Equal(t, "req", domain.Category(domain.Invalid("x")))
	assert.Equal(t, "auth", domain.Category(domain.Unauthenticated("no creds")))
	assert.Equal(t, "auth", domain.Category(domain.Forbidden("wrong audience")))
	assert.Equal(t, "internal", domain.Category(errors.New("raw")))
}

// foreignError is another package's error that carries the wire's
// envelope: it names nothing of domain's, only the four methods.
type foreignError struct {
	code, reason string
	retryable    bool
	details      [][4]string
	cause        error
}

func (e *foreignError) Error() string                { return "foreign " + e.code + ": " + e.reason }
func (e *foreignError) Unwrap() error                { return e.cause }
func (e *foreignError) EnvelopeCode() string         { return e.code }
func (e *foreignError) EnvelopeReason() string       { return e.reason }
func (e *foreignError) EnvelopeRetryable() bool      { return e.retryable }
func (e *foreignError) EnvelopeDetails() [][4]string { return e.details }

// An error of another package's that carries the envelope (a library the
// node embeds, with an error type of its own) is read as a domain error
// wherever code asks through domain.As: its code, reason, retryable hint
// and details intact, its cause still reachable.
func TestError_AForeignErrorCarryingTheEnvelopeIsRead(t *testing.T) {
	root := errors.New("disk full")
	foreign := &foreignError{code: "conflict.quota", reason: "the clone is at its quota", retryable: true, cause: root,
		details: [][4]string{{"path", "quota", "2 GiB", "src/big.bin"}, {"", "", "narrow it", ""}}}
	err := fmt.Errorf("write: %w", foreign)

	de := domain.As(err)
	require.NotNil(t, de)
	assert.Equal(t, "conflict.quota", de.Code)
	assert.Equal(t, "the clone is at its quota", de.Reason)
	assert.True(t, de.Retryable)
	assert.Equal(t, []domain.Detail{
		{Field: "path", Code: "quota", Message: "2 GiB", Value: "src/big.bin"},
		{Message: "narrow it"},
	}, de.Details)
	assert.ErrorIs(t, de, root, "the cause stays wrapped")

	assert.Equal(t, "conflict.quota", domain.CodeOf(err))
	assert.True(t, domain.HasCode(err, "conflict"))
	assert.True(t, domain.HasCode(err, "conflict.quota"))
	assert.False(t, domain.HasCode(err, "conflict.quo"))
	assert.Equal(t, "conflict", domain.Category(err))
	assert.True(t, domain.IsRetryable(err))

	plain := &foreignError{code: "not_found.file", reason: "no such file"}
	de = domain.As(plain)
	require.NotNil(t, de)
	assert.Empty(t, de.Details)
	assert.False(t, de.Retryable)
	assert.NoError(t, de.Cause)
}

// The outermost envelope in a chain is the one read, whichever package
// made it: a domain error that wraps a foreign one is itself, and a foreign
// one that wraps a domain error is the foreign one.
func TestError_TheOutermostEnvelopeIsRead(t *testing.T) {
	inner := &foreignError{code: "not_found.file", reason: "no such file"}
	outer := domain.Unavailable("the workspace", inner)
	assert.Same(t, outer, domain.As(fmt.Errorf("op: %w", outer)))
	assert.Equal(t, "unavailable", domain.CodeOf(outer))

	wraps := &foreignError{code: "conflict.git", reason: "the push was refused", cause: domain.NotFound("ref", "main")}
	assert.Equal(t, "conflict.git", domain.CodeOf(wraps))
}

// A domain error carries the envelope itself, by the same four methods, so
// a library with an error type of its own reads one without importing
// domain.
func TestError_CarriesTheEnvelopeForAnotherPackage(t *testing.T) {
	var carrier interface {
		EnvelopeCode() string
		EnvelopeReason() string
		EnvelopeRetryable() bool
		EnvelopeDetails() [][4]string
	} = domain.Conflict("conflict.stale_epoch", "epoch 4 is stale").WithDetails(
		domain.Detail{Field: "header", Code: "refused", Message: "not this one", Value: "x-arbor-revision"})
	assert.Equal(t, "conflict.stale_epoch", carrier.EnvelopeCode())
	assert.Equal(t, "epoch 4 is stale", carrier.EnvelopeReason())
	assert.True(t, carrier.EnvelopeRetryable())
	assert.Equal(t, [][4]string{{"header", "refused", "not this one", "x-arbor-revision"}}, carrier.EnvelopeDetails())
}

// A foreign error that carries the envelope with no code is its package's
// defect: it is read as internal, its reason and cause kept, so the edge
// answers it as a failure of ours and never as a code it has no status
// for.
func TestError_AForeignErrorWithNoCodeIsInternal(t *testing.T) {
	root := errors.New("nil map")
	err := fmt.Errorf("op: %w", &foreignError{reason: "built without a code", retryable: true, cause: root})
	de := domain.As(err)
	require.NotNil(t, de)
	assert.Equal(t, domain.CodeInternal, de.Code)
	assert.Equal(t, "built without a code", de.Reason)
	assert.ErrorIs(t, de, root)
	assert.Equal(t, domain.CodeInternal, domain.CodeOf(err))
	assert.True(t, domain.HasCode(err, "internal"))
	assert.Equal(t, "internal", domain.Category(err))
}

// ProceduresOutdated is the refusal of a database whose routines or views
// are older than the binary's: its tables are right, a migrate fixes it. It
// is a sibling of conflict.schema_outdated (which says delete the database),
// never a sub-code of it.
func TestProceduresOutdated(t *testing.T) {
	err := domain.ProceduresOutdated("arbor", []domain.Detail{domain.ProcedureDiff("routine commit_step", "its body differs from the one this Arbor creates")})
	assert.Equal(t, "conflict.procedures_outdated", err.Code)
	assert.Equal(t, domain.CodeProceduresOutdated, err.Code)
	assert.False(t, domain.HasCode(err, domain.CodeSchemaOutdated), "not a sub-code of schema_outdated")
	assert.False(t, strings.HasPrefix(err.Code, domain.CodeSchemaOutdated))
	assert.Equal(t, "conflict", domain.Category(err))
	assert.False(t, err.Retryable)
	assert.Contains(t, err.Reason, "arbor admin migrate")
	assert.Contains(t, err.Reason, "arbor")
	require.Len(t, err.Details, 1)
	assert.Equal(t, "routine commit_step", err.Details[0].Field)
	assert.Equal(t, "body", err.Details[0].Code)
}
