package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// An operator reads a session whole, live or archived (from its archive
// file, as the ledger read does); a participant's caller is refused.
func TestReadSnapshot(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	read := usecase.ReadSnapshot{Coord: e.coord, Archives: e.archives}
	q := domain.SnapshotQuery{Ledger: true, Steps: true, Outside: true}

	live, err := read.Do(ctx, domain.SessionCaller(employee, s), q)
	require.NoError(t, err)
	require.NotEmpty(t, live.Entries)
	assert.Equal(t, s.ID, live.Session.ID)

	_, err = e.archive.Do(ctx, operatorOn(t, e.coord, s.ID), s.ID)
	require.NoError(t, err)
	archived, err := e.coord.GetSession(ctx, s.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionArchived, archived.Status)
	got, err := read.Do(ctx, domain.SessionCaller(employee, archived), q)
	require.NoError(t, err)
	assert.Equal(t, len(live.Entries), len(got.Entries), "the archive's rows")
	assert.Equal(t, live.Head, got.Head)

	_, err = read.Do(ctx, domain.SessionCaller(customer, s), q)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}
