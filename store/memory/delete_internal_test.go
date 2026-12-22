package memory

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
)

// Deleting a session and its fork leaves nothing behind in any of the
// store's tables, including those no read reaches once the session is gone
// (an actor's own ledger, a fork's origin positions, the delivery marks,
// the write ends).
func TestDeleteSessionLeavesNoRow(t *testing.T) {
	ctx := context.Background()
	s := NewCoordinationStore()
	sessions := coordtest.ClosedRichSession(t, s)
	require.NotEmpty(t, s.originPos)
	require.NotEmpty(t, s.deliveries)
	require.NotEmpty(t, s.writeEnds)
	for _, id := range sessions {
		deleted, err := s.DeleteSession(ctx, id)
		require.NoError(t, err)
		require.True(t, deleted)
	}
	assert.Empty(t, s.sessions)
	assert.Empty(t, s.agents)
	assert.Empty(t, s.messages)
	assert.Empty(t, s.steps)
	assert.Empty(t, s.outbox)
	assert.Empty(t, s.events)
	assert.Empty(t, s.bindings)
	assert.Empty(t, s.deliveries)
	assert.Empty(t, s.index)
	assert.Empty(t, s.originPos)
	assert.Empty(t, s.writeEnds)
}

// FailNext("DeleteSession") fails one delete and applies nothing.
func TestFailNextDeleteSession(t *testing.T) {
	ctx := context.Background()
	s := NewCoordinationStore()
	origin := coordtest.ClosedRichSession(t, s)[0]
	s.FailNext("DeleteSession", nil)
	_, err := s.DeleteSession(ctx, origin)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	_, err = s.GetSession(ctx, origin)
	require.NoError(t, err, "nothing removed")
	deleted, err := s.DeleteSession(ctx, origin)
	require.NoError(t, err)
	assert.True(t, deleted, "one shot")
}

// The sweeper's and the pump's reads leave an uncarried outbox row out, and
// the heal's read of the delivered rows still reads it.
func TestTheSweepersAndThePumpsReadsLeaveAnUncarriedRowOut(t *testing.T) {
	s := NewCoordinationStore()
	session, before := coordtest.UncarriedFixture(t, s)
	marked := before[len(before)-1].Pos
	found := false
	for _, e := range s.outbox {
		if e.Pos == marked {
			e.Uncarried, found = true, true
		}
	}
	require.True(t, found)
	coordtest.CheckUncarriedSkipped(t, s, session, before, marked)
}
