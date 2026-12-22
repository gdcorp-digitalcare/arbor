package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What an import reads from an outside archive's rows (F-13, F-14): the
// store executes domain.PlanImport, so every store holds the same answers.

var importFactsScenarios = map[string]func(*testing.T, SessionsStore){
	"ImportOfAnActorWithNoTimesLivesTheDefaultLifetime": testImportOfAnActorWithNoTimes,
	"ImportReadsAnOutboxRowsOwnAudience":                testImportReadsAnOutboxRowsAudience,
	"ForkOfAZeroTimeImportLivesTheDefaultLifetime":      testForkOfAZeroTimeImport,
}

// An actor row with no creation time and no max lifetime (an archive made
// outside) is imported with the lifetime the kernel gives a new agent, and
// a sweep at the import's moment leaves it alive.
func testImportOfAnActorWithNoTimes(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(sid("care", id("if13")))
	require.NoError(t, createIn(ctx, s, f))
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	arc := archiveFrom(t, s, f.session.ID)
	for i := range arc.Actors {
		arc.Actors[i].CreatedAt, arc.Actors[i].MaxLifetimeAt = time.Time{}, time.Time{}
	}
	cmd := importCmd(arc)
	now := T0().Add(2 * time.Hour)
	_, err := s.ImportSession(ctx, cmd, now)
	require.NoError(t, err)
	for _, ag := range arc.Actors {
		got := agentRow(t, s, cmd.AgentIDs[ag.ID])
		assert.True(t, got.MaxLifetimeAt.Equal(now.Add(domain.DefaultLifetime().Max.D())), "actor %s lives the default lifetime from the import: %v", ag.ID, got.MaxLifetimeAt)
	}
	res, err := s.Sweep(ctx, now)
	require.NoError(t, err)
	assert.Zero(t, res.Terminated, "the sweep at the import's moment ends none of them")
	for _, ag := range arc.Actors {
		assert.NotEqual(t, domain.AgentClosed, agentRow(t, s, cmd.AgentIDs[ag.ID]).Status)
	}
}

// An outbox row that names its audience (LedgerEntry.For) and has no
// outside row is imported with that audience, not as a published fact.
func testImportReadsAnOutboxRowsAudience(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(sid("care", id("if14")))
	require.NoError(t, createIn(ctx, s, f))
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	arc := archiveFrom(t, s, f.session.ID)
	who := domain.EntryFor("participant:p1")
	arc.Head++
	arc.Entries = append(arc.Entries, domain.LedgerEntry{Pos: arc.Head, Entry: "outbox", FromAgent: f.one.ID, Epoch: 1, Kind: "reply",
		Payload: raw(`{"text":"hello"}`), At: T0().Add(time.Minute), For: who, ForkPoint: true})
	arc.Outside = nil
	cmd := importCmd(arc)
	_, err := s.ImportSession(ctx, cmd, T0().Add(2*time.Hour))
	require.NoError(t, err)
	led, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	var found []domain.EntryFor
	for _, e := range led {
		if e.Entry == "outbox" {
			found = append(found, e.For)
		}
	}
	assert.Equal(t, []domain.EntryFor{who}, found, "the imported outbox row's audience")
}

// A fork of a session imported with no times gives its actors the default
// lifetime from the fork's moment, on every store: the imported row holds
// real times, so the span a fork copies is the lifetime.
func testForkOfAZeroTimeImport(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(sid("care", id("if13f")))
	require.NoError(t, createIn(ctx, s, f))
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	arc := archiveFrom(t, s, f.session.ID)
	for i := range arc.Actors {
		arc.Actors[i].CreatedAt, arc.Actors[i].MaxLifetimeAt = time.Time{}, time.Time{}
	}
	cmd := importCmd(arc)
	_, err := s.ImportSession(ctx, cmd, T0().Add(2*time.Hour))
	require.NoError(t, err)
	forkID := beside(cmd.NewID, rawID("if13f2"))
	ids := map[string]string{}
	for _, newID := range cmd.AgentIDs {
		ids[newID] = beside(forkID, rawID("fag"))
	}
	binds, err := s.ListBindings(ctx, cmd.NewID)
	require.NoError(t, err)
	bids := map[string]string{}
	for _, b := range binds {
		bids[b.ID] = beside(forkID, rawID("fb-"+b.ID))
	}
	at := T0().Add(3 * time.Hour)
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: cmd.NewID, At: lastPos(t, s, cmd.NewID), NewID: forkID, AgentIDs: ids, BindingIDs: bids, By: "op-1"}, at)
	require.NoError(t, err)
	for _, forked := range ids {
		got := agentRow(t, s, forked)
		assert.True(t, got.MaxLifetimeAt.Equal(at.Add(domain.DefaultLifetime().Max.D())), "forked actor lives the default lifetime from the fork: %v", got.MaxLifetimeAt)
	}
}
