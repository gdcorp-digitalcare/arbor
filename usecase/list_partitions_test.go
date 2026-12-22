package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type partitionNotes []usecase.PartitionNoteCount

func (p partitionNotes) PartitionNotes(context.Context, string) ([]usecase.PartitionNoteCount, error) {
	return p, nil
}

// An app's partitions: every value a session names, with the memory
// module's note counts merged in; a partition with notes and no session
// yet (a campaign created, no evening opened) is listed too.
func TestListPartitionsMergesTheNoteCounts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	at := T0.Add(time.Hour)
	require.NoError(t, e.coord.CreateSession(ctx, domain.Session{ID: "s1", Definition: domain.Definition{App: "rpg", Partition: "ashfall", Release: "1.0.0", Params: json.RawMessage(`{}`)}, Status: domain.SessionRunning, CreatedAt: T0}, nil, nil, nil))
	u := usecase.ListPartitions{Coord: e.coord, Notes: partitionNotes{
		{Partition: "ashfall", Notes: 3, LastAt: at},
		{Partition: "redmoor", Notes: 1, LastAt: T0},
	}}
	parts, err := u.Do(as(employee), "rpg")
	require.NoError(t, err)
	require.Len(t, parts, 2)
	assert.Equal(t, "ashfall", parts[0].Partition)
	assert.Equal(t, 1, parts[0].Sessions)
	assert.Equal(t, 3, parts[0].Notes)
	assert.Equal(t, at, parts[0].LastActivity, "a later note is the last activity")
	assert.Equal(t, domain.PartitionSummary{Partition: "redmoor", Notes: 1, LastActivity: T0}, parts[1], "notes and no session")

	parts, err = usecase.ListPartitions{Coord: e.coord}.Do(as(employee), "rpg")
	require.NoError(t, err)
	assert.Len(t, parts, 1, "without the module: the sessions' partitions")
}
