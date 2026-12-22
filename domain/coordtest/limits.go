package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// limitScenarios pin what a limit of 0 means on the ledger's reads: every
// row, however many there are. A fork copies every child spawned at or
// before its point by reading the spawn facts with limit 0
// (usecase.ForkSession), so a store that capped 0 at a page would fork a
// session of many spawns without its later children.
var limitScenarios = map[string]func(*testing.T, LedgerStore){
	"LimitZeroReadsEveryRow": testLimitZeroReadsEveryRow,
}

// manyRows is more rows than any store's page, so a read that stops at a
// page shows here.
const manyRows = 1500

func testLimitZeroReadsEveryRow(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	events := make([]domain.LedgerEvent, manyRows)
	for i := range events {
		events[i] = domain.LedgerEvent{AgentID: one.ID, Kind: domain.LedgerEventToolsChanged, Payload: raw(`{}`)}
	}
	require.NoError(t, s.AppendEvents(ctx, s1ID, events, T0().Add(time.Second)))
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(2*time.Second))
	require.NoError(t, err)
	const steps = 1001
	for i := 1; i <= steps; i++ {
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: i, Out: domain.Step{Recorded: raw(`[]`)}}, T0().Add(3*time.Second)))
	}

	got, err := s.LedgerEvents(ctx, s1ID, nil, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, manyRows, len(got), "LedgerEvents with limit 0 reads every event")
	kinds, err := s.LedgerEvents(ctx, s1ID, []string{domain.LedgerEventToolsChanged}, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, manyRows, len(kinds), "and so does a kinds filter")

	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var nEvents, nSteps int
	for i, e := range all {
		if i > 0 {
			require.Less(t, all[i-1].Pos, e.Pos, "position order")
		}
		switch e.Entry {
		case domain.EntryEvent:
			nEvents++
		case domain.EntryStep:
			nSteps++
		}
	}
	assert.Equal(t, manyRows, nEvents, "LedgerSince with limit 0 reads every event row")
	assert.GreaterOrEqual(t, nSteps, steps, "and every step row")
	whole, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Steps: true})
	require.NoError(t, err)
	st := whole.Steps
	assert.GreaterOrEqual(t, len(st), steps, "the snapshot's read of every step, with StepLimit 0, reads every step")

	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Ledger: true, Steps: true, EventKinds: []string{domain.LedgerEventToolsChanged}})
	require.NoError(t, err)
	require.NotEmpty(t, all)
	assert.Equal(t, snap.Head, all[len(all)-1].Pos, "LedgerSince read to the session's head")
	assert.Equal(t, len(all), len(snap.Entries), "the snapshot's ledger is the whole ledger")
	assert.Equal(t, len(st), len(snap.Steps), "its steps every step")
	assert.Equal(t, manyRows, len(snap.Events), "its events every event")

	page, err := s.LedgerSince(ctx, s1ID, 0, 10)
	require.NoError(t, err)
	assert.Len(t, page, 10, "a limit still bounds the read")
	assert.Equal(t, all[:10], page)
}
