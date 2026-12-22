package memory_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/artifacttest"
	"github.com/loaapp/arbor/store/memory"
)

func TestArtifactStore_Contract(t *testing.T) {
	artifacttest.Run(t, func(t *testing.T) domain.ArtifactStore {
		return memory.NewArtifactStore()
	})
}

// The failure modes, over the store's Unavailable switch.
func TestArtifactStore_Faults(t *testing.T) {
	artifacttest.RunFaults(t, func(t *testing.T) (domain.ArtifactStore, func(bool)) {
		s := memory.NewArtifactStore()
		return s, s.Unavailable
	})
}

// One Copy failing (FailNext) is unavailable and changes nothing; the next
// succeeds.
func TestArtifactStore_FailNextCopy(t *testing.T) {
	s := memory.NewArtifactStore()
	a, err := s.Put(context.Background(), "o", "text/plain", []byte("x"), "x", artifacttest.T0())
	require.NoError(t, err)
	s.FailNext("Copy", nil)
	err = s.Copy(context.Background(), "o", "f", a.Ref)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable))
	assert.True(t, domain.As(err).Retryable)
	_, err = s.Stat(context.Background(), "f", a.Ref)
	assert.True(t, domain.HasCode(err, "not_found"))
	assert.NoError(t, s.Copy(context.Background(), "o", "f", a.Ref), "one shot")
}
