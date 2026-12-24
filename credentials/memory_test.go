package credentials_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/credentials"
	"github.com/loaapp/arbor/credentials/credentialstest"
	"github.com/loaapp/arbor/domain"
)

func openMemory(t *testing.T, e credentialstest.Env) credentialstest.Harness {
	m := credentials.NewMemory(credentials.MemoryConfig{Clock: e.Clock, Random: e.Random, Logger: e.Logger, PerApp: e.PerApp})
	t.Cleanup(m.Close)
	return credentialstest.Harness{
		Source:   m,
		Fetches:  m.Fetches,
		Issue:    m.Issue,
		FailNext: m.FailNext,
		Down:     m.Unavailable,
		Hold:     m.Slow,
	}
}

func TestMemoryPassesTheContract(t *testing.T) {
	credentialstest.Run(t, openMemory)
}

// Revoke drops what the source has cached, so the next request fetches (the
// transport's 401 path).
func TestMemoryRevokeForcesAFetch(t *testing.T) {
	e := credentialstest.NewManualClock()
	m := credentials.NewMemory(credentials.MemoryConfig{Clock: e, Random: domain.SeededRandom(1)})
	defer m.Close()
	first, err := m.Credential(context.Background(), domain.SecretContext{})
	require.NoError(t, err)
	m.Revoke()
	second, err := m.Credential(context.Background(), domain.SecretContext{})
	require.NoError(t, err)
	assert.NotEqual(t, first.Value, second.Value)
	assert.Equal(t, 2, m.Fetches())
}

func TestMemoryDefaultLife(t *testing.T) {
	e := credentialstest.NewManualClock()
	m := credentials.NewMemory(credentials.MemoryConfig{Clock: e, Random: domain.SeededRandom(1)})
	defer m.Close()
	tok, err := m.Credential(context.Background(), domain.SecretContext{})
	require.NoError(t, err)
	assert.Equal(t, e.Now().Add(credentials.DefaultMemoryLife), tok.ExpiresAt)
	assert.Equal(t, 15*time.Minute, credentials.DefaultMemoryLife)
}
