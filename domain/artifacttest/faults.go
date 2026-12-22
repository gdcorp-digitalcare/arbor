package artifacttest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// FaultFactory builds a fresh, empty store for one test and a switch that
// makes its writes fail (true) and recover (false): the memory store's
// Unavailable, a local directory that has gone away.
type FaultFactory func(t *testing.T) (domain.ArtifactStore, func(failing bool))

// RunFaults executes the failure-mode scenarios against stores built by f.
func RunFaults(t *testing.T, f FaultFactory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, domain.ArtifactStore, func(bool)){
		"FailedPutLeavesNothing":  testFailedPut,
		"FailedCopyLeavesNothing": testFailedCopy,
	} {
		t.Run(name, func(t *testing.T) {
			s, failing := f(t)
			fn(t, s, failing)
		})
	}
}

// A Put that fails is an error the caller sees, unavailable and retryable
// in every store (an I/O failure passes: the request was fine, so never a
// validation error, and nothing is wrong with the data, so never
// internal), and leaves nothing behind: no artifact under its ref, nothing
// in the session's listing. What was stored before the failure is intact
// after it, and the same Put succeeds once the store is back.
func testFailedPut(t *testing.T, s domain.ArtifactStore, failing func(bool)) {
	kept, err := s.Put(ctx, "s1", "text/plain", []byte("before"), "agent-1", t0)
	require.NoError(t, err)

	failing(true)
	lost := []byte(`{"exchange":1}`)
	_, err = s.Put(ctx, "s1", domain.ExchangeMIME, lost, "arbor.llm", t0.Add(time.Second))
	require.Error(t, err, "the write fails")
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "a store failure is unavailable: %v", err)
	assert.True(t, domain.As(err).Retryable, "and retryable")
	_, err = s.Put(ctx, "s2", "text/plain", []byte("new session"), "agent-2", t0.Add(time.Second))
	require.Error(t, err, "a new session's first write fails too")
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	failing(false)

	_, err = s.Stat(ctx, "s1", domain.ArtifactRef(lost))
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "the failed Put left no artifact: %v", err)
	list, err := s.List(ctx, "s1")
	require.NoError(t, err)
	require.Len(t, list, 1, "nor a listing entry")
	assert.Equal(t, kept.Ref, list[0].Ref)
	_, data, err := s.Get(ctx, "s1", kept.Ref)
	require.NoError(t, err)
	assert.Equal(t, "before", string(data), "what was there before is intact")
	list, err = s.List(ctx, "s2")
	require.NoError(t, err)
	assert.Empty(t, list)

	again, err := s.Put(ctx, "s1", domain.ExchangeMIME, lost, "arbor.llm", t0.Add(2*time.Second))
	require.NoError(t, err, "the same write succeeds once the store is back")
	assert.Equal(t, domain.ArtifactRef(lost), again.Ref)
}

// A Copy that fails is unavailable and retryable in every store, and leaves
// nothing at the destination (no artifact under the ref, nothing listed),
// the source intact; the same Copy succeeds once the store is back. A fork
// whose copy fails is refused whole, so the store's failure is all it may
// report.
func testFailedCopy(t *testing.T, s domain.ArtifactStore, failing func(bool)) {
	kept, err := s.Put(ctx, "o", "text/plain", []byte("document"), "arbor.state", t0)
	require.NoError(t, err)

	failing(true)
	err = s.Copy(ctx, "o", "f", kept.Ref)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "a store failure is unavailable: %v", err)
	assert.True(t, domain.As(err).Retryable, "and retryable")
	failing(false)

	_, err = s.Stat(ctx, "f", kept.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "the failed Copy left no artifact: %v", err)
	list, err := s.List(ctx, "f")
	require.NoError(t, err)
	assert.Empty(t, list)
	_, data, err := s.Get(ctx, "o", kept.Ref)
	require.NoError(t, err)
	assert.Equal(t, "document", string(data), "the source is intact")

	require.NoError(t, s.Copy(ctx, "o", "f", kept.Ref), "the same Copy succeeds once the store is back")
	got, err := s.Stat(ctx, "f", kept.Ref)
	require.NoError(t, err)
	assert.Equal(t, kept.Ref, got.Ref)
}
