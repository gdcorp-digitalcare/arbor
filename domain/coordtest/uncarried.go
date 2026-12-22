package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The sweeper's read never reads an uncarried outbox row
// (domain.OutboxEvent.Uncarried: no stream binding of its session can carry
// it). Nothing in a commit marks one yet, so a store's own test marks a row
// by the store's own means (a column's update; a field of the memory
// store's row) between UncarriedFixture and CheckUncarriedSkipped.

// UncarriedFixture builds the fork fixture's session and returns it with the
// rows a stream has yet to be given (a session's pump read), at least one.
func UncarriedFixture(t *testing.T, s SessionsStore) (string, []domain.StreamEntry) {
	t.Helper()
	buildForkFixture(t, s, s1ID)
	before, err := s.StreamBacklog(context.Background(), domain.StreamQuery{Session: s1ID})
	require.NoError(t, err)
	require.NotEmpty(t, before, "the fixture's reply is a row a stream has yet to be given")
	return s1ID, before
}

// CheckUncarriedSkipped holds that, with the row at marked marked uncarried,
// the pump's read of the session and the sweeper's read of every session
// both leave it out and keep every other row they read before, and that a
// read of the delivered rows too (a heal's) still reads it.
func CheckUncarriedSkipped(t *testing.T, s SessionsStore, sessionID string, before []domain.StreamEntry, marked int64) {
	t.Helper()
	ctx := context.Background()
	positions := func(es []domain.StreamEntry) []int64 {
		var out []int64
		for _, e := range es {
			out = append(out, e.Pos)
		}
		return out
	}
	var want []int64
	for _, e := range before {
		if e.Pos != marked {
			want = append(want, e.Pos)
		}
	}
	require.Len(t, want, len(before)-1, "the marked row is one of the rows read before")

	pump, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: sessionID})
	require.NoError(t, err)
	assert.Equal(t, want, positions(pump), "the pump's read leaves the uncarried row out")

	sweep, err := s.StreamBacklog(ctx, domain.StreamQuery{OlderThan: T0().Add(24 * time.Hour), Limit: 500})
	require.NoError(t, err)
	assert.NotContains(t, positions(sweep), marked, "the sweeper's read leaves the uncarried row out")
	for _, p := range want {
		assert.Contains(t, positions(sweep), p, "the sweeper's read keeps row %d", p)
	}

	heal, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: sessionID, Delivered: true})
	require.NoError(t, err)
	assert.Contains(t, positions(heal), marked, "a read of the delivered rows too is not the sweeper's: it reads the row")
}
