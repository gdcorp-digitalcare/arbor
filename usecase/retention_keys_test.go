package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A retention purge that leaves a session's per-actor keys behind
// (PurgeSessionResult.KeysError, an archived session of a node with no
// codec to name its actors) says so in the sweep's answer, as an erase
// of a partition does (ErasePartitionResult.KeysKept): the session is purged,
// and its id is listed by app, so the sweep can log what stays.
func TestApplyRetentionNamesThePurgedSessionsWhoseKeysStay(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	old, _ := e.closedCare(t)
	settings, err := e.getSettings.Do(as(service), "care")
	require.NoError(t, err)
	settings.Retention = &domain.RetentionSettings{ArchiveAfter: domain.Retain(time.Hour), PurgeAfter: domain.Retain(24 * time.Hour)}
	_, err = e.putSettings.Do(as(service), envDoc(settings))
	require.NoError(t, err)
	retention := usecase.ApplyRetention{Catalog: e.cat, Coord: e.coord, Archive: e.archive, Purge: e.purge, Clock: e.clock}

	e.clock.Advance(2 * time.Hour)
	res, err := retention.Do(ctx)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"care": 1}, res.Archived)

	e.purge.Codec = nil // a node that cannot read the archive names none of the actors
	retention.Purge = e.purge
	e.clock.Advance(25 * time.Hour)
	res, err = retention.Do(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"care": 1}, res.Purged, "the session is purged")
	assert.Equal(t, map[string][]string{"care": {old.ID}}, res.KeysKept, "and named: its keys stay")
}
