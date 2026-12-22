package memory

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
)

// A page of a long session costs its limit, not the session nor the store
// (docs/tasks.md K-81): the session's rows are read from its own index, each
// source's first limit past the head. The proxy is s.ledgerRead, the rows
// the read visited, on a store that holds other sessions beside the long one.
func TestALedgerPageNearTheStartVisitsItsLimitNotTheStore(t *testing.T) {
	s := NewCoordinationStore()
	coordtest.SeedConversations(t, s, "mine", 1, 300)
	coordtest.SeedConversations(t, s, "other", 5, 40)
	ctx := context.Background()
	all, err := s.LedgerSince(ctx, "mine-s0", 0, 0)
	require.NoError(t, err)
	require.Greater(t, len(all), 2500)
	const limit = 100
	before := s.ledgerRead
	page, err := s.LedgerSince(ctx, "mine-s0", all[20].Pos, limit)
	require.NoError(t, err)
	visited := s.ledgerRead - before
	t.Logf("store of %d messages, session of %d rows, a page of %d after row 20: %d rows visited", len(s.messages), len(all), limit, visited)
	require.Len(t, page, limit)
	assert.Equal(t, all[21].Pos, page[0].Pos)
	assert.LessOrEqual(t, visited, 5*limit, "a page visits a few limits, not the session")
}
