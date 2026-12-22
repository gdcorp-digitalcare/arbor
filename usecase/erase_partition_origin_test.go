package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// seedImport puts an import in no partition of app whose rows came from the
// origin partition (Session.OriginApp, OriginPartition), with the status
// given, one root and a blob.
func (e *eraseEnv) seedImport(t *testing.T, id, app, originApp, originPartition string, status domain.SessionStatus) {
	t.Helper()
	ctx := context.Background()
	now := e.clock.Now()
	s := domain.Session{ID: id, Definition: domain.Definition{App: app, Release: "1.0.0"}, Status: status, CreatedAt: now, Kind: domain.SessionReplay,
		OriginApp: originApp, OriginPartition: originPartition}
	agentStatus := domain.AgentRunning
	if status == domain.SessionClosed {
		s.ClosedAt = &now
		agentStatus = domain.AgentClosed
	}
	root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: app + ":root:1", Status: agentStatus, CreatedAt: now}
	require.NoError(t, e.coord.CreateSession(ctx, s, []domain.Agent{root}, nil, nil))
	_, err := e.blobs.Put(ctx, id, "text/plain", []byte("the blob of "+id), "someone", now)
	require.NoError(t, err)
}

// The imports of a partition's archives are in no partition, so the erase
// finds them by their origin: purged with the partition's own sessions,
// named apart in the answer (ImportedSessions), with their blobs; an import
// of another partition, or of another app's partition of the same name, stays.
func TestErasePartitionPurgesTheImportsOfItsArchives(t *testing.T) {
	e := newEraseEnv(t)
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	e.seedImport(t, "i1", "care", "care", "acme", domain.SessionClosed)
	e.seedImport(t, "i2", "quality", "care", "acme", domain.SessionClosed) // imported into another app
	e.seedImport(t, "i3", "care", "care", "globex", domain.SessionClosed)
	e.seedImport(t, "i4", "care", "other", "acme", domain.SessionClosed)

	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.Equal(t, []string{"s1"}, res.Sessions)
	assert.ElementsMatch(t, []string{"i1", "i2"}, res.ImportedSessions)
	assert.Equal(t, 3, res.Blobs, "the imports' blobs went with them")
	for _, id := range []string{"s1", "i1", "i2"} {
		assert.False(t, e.exists(t, id), id)
	}
	for _, id := range []string{"i3", "i4"} {
		assert.True(t, e.exists(t, id), "%s: another partition's import stays", id)
	}
}

// An import of the partition that has not ended refuses the erase as one of
// the partition's own does, naming it, with nothing removed.
func TestErasePartitionIsRefusedWhileAnImportOfItRuns(t *testing.T) {
	e := newEraseEnv(t)
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	e.seedImport(t, "i1", "care", "care", "acme", domain.SessionRunning)
	_, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, usecase.CodePartitionRunning), "%v", err)
	de := domain.As(err)
	require.NotNil(t, de)
	require.NotEmpty(t, de.Details)
	assert.Equal(t, "i1", de.Details[0].Value)
	assert.True(t, e.exists(t, "s1"), "nothing removed")
	assert.True(t, e.exists(t, "i1"))
}
