package coordtest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A session's events of some kinds are one narrowed read (LedgerEvents),
// whatever else the session holds, and sessions never cross.

func testLedgerEventsByKind(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	f2 := createForest(t, s, s2ID)
	mark := func(agent string, through int) domain.LedgerEvent {
		return domain.LedgerEvent{AgentID: agent, Kind: "test.checkpoint", Payload: raw(fmt.Sprintf(`{"agent_id":%q,"through_pos":%d}`, agent, through))}
	}
	require.NoError(t, s.AppendEvents(ctx, s1ID, []domain.LedgerEvent{mark(f.one.ID, 1), mark(f.two.ID, 2)}, T0().Add(time.Minute)))
	require.NoError(t, s.AppendEvents(ctx, s1ID, []domain.LedgerEvent{
		mark(f.one.ID, 3),
		{AgentID: f.one.ID, Kind: "test.other", Payload: raw(`{"agent_id":"x"}`)},
	}, T0().Add(2*time.Minute)))
	require.NoError(t, s.AppendEvents(ctx, s2ID, []domain.LedgerEvent{mark(f2.one.ID, 9)}, T0().Add(3*time.Minute)))

	all, err := s.LedgerEvents(ctx, s1ID, []string{"test.checkpoint"}, 0, 100)
	require.NoError(t, err)
	require.Len(t, all, 3)
	last := all[2]
	assert.Equal(t, domain.EntryEvent, last.Entry)
	assert.Equal(t, "test.checkpoint", last.Kind)
	assert.Equal(t, f.one.ID, last.FromAgent)
	assert.JSONEq(t, fmt.Sprintf(`{"agent_id":%q,"through_pos":3}`, f.one.ID), string(last.Payload))
	assert.Equal(t, T0().Add(2*time.Minute), last.At.UTC())
	assert.Zero(t, last.OriginPos)

	after, err := s.LedgerEvents(ctx, s1ID, []string{"test.checkpoint"}, all[0].Pos, 100)
	require.NoError(t, err)
	assert.Len(t, after, 2, "after a position, exclusive")
	other, err := s.LedgerEvents(ctx, s2ID, []string{"test.checkpoint"}, 0, 100)
	require.NoError(t, err)
	require.Len(t, other, 1, "sessions never cross")
	none, err := s.LedgerEvents(ctx, "nope", []string{"test.checkpoint"}, 0, 100)
	require.NoError(t, err)
	assert.Empty(t, none, "an unknown session reads as none")
}
