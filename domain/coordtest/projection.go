package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a step commits beside its entries (docs/core-model.md "What a step
// commits"): the actor's projection, opaque JSON stored on the actor row
// with the step, and the step's notes, typed records stored with the step
// row and read back wherever the step row is.

// projectionScenarios are the projection's and notes' contract scenarios,
// run by Run.
var projectionScenarios = map[string]func(*testing.T, StepsStore){
	"ProjectionRoundTrips":             testProjectionRoundTrips,
	"ProjectionNoneKeepsThePrevious":   testProjectionNoneKeeps,
	"ProjectionStaleCommitKeepsTheOld": testProjectionStaleKeeps,
	"ProjectionOfASpawnedChild":        testProjectionSpawn,
	"ProjectionAndNotesFork":           testProjectionFork,
	"NotesRoundTripThroughTheLedgers":  testNotesRoundTrip,
}

func projectionStep(t *testing.T, s domain.Steps, c domain.Claim, step int, out domain.Step, at time.Time) {
	t.Helper()
	if out.Recorded == nil {
		out.Recorded = raw(`[]`)
	}
	require.NoError(t, s.CommitStep(context.Background(), domain.StepCommit{AgentID: c.Agent.ID, Epoch: c.Agent.Epoch, Step: step, Node: nodeA, Out: out}, at))
}

func listedAgent(t *testing.T, s domain.Actors, sessionID, agentID string) domain.Agent {
	t.Helper()
	as, err := s.ListAgents(context.Background(), sessionID)
	require.NoError(t, err)
	for _, a := range as {
		if a.ID == agentID {
			return a
		}
	}
	require.Failf(t, "agent not listed", "%s in %s", agentID, sessionID)
	return domain.Agent{}
}

// testProjectionRoundTrips: a new actor has none; a commit's projection is
// read back by GetAgent, ListAgents and the next claim.
func testProjectionRoundTrips(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	assert.Nil(t, agentRow(t, s, f.one.ID).Projection, "a new actor shows nothing")
	one := bootAgent(t, s, f.one, T0())
	assert.Nil(t, one.Projection, "a step that returns none leaves none")

	at := T0().Add(time.Minute)
	c, seq := claimed(t, s, f, one, "hi", at)
	projectionStep(t, s, c, 1, domain.Step{Consumed: []int64{seq}, Projection: raw(`{"mood":"calm","hp":7}`), Done: true}, at)
	assert.JSONEq(t, `{"mood":"calm","hp":7}`, string(agentRow(t, s, one.ID).Projection))
	assert.JSONEq(t, `{"mood":"calm","hp":7}`, string(listedAgent(t, s, s1ID, one.ID).Projection))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	later := at.Add(time.Minute)
	c2, _ := claimed(t, s, f, one, "again", later)
	assert.JSONEq(t, `{"mood":"calm","hp":7}`, string(c2.Agent.Projection), "the claim's row carries it")
	assert.Nil(t, agentRow(t, s, f.two.ID).Projection, "another actor's is its own")
}

// testProjectionNoneKeeps: a step that returns no projection leaves the
// previous one; a later one replaces it.
func testProjectionNoneKeeps(t *testing.T, s StepsStore) {
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	at := T0().Add(time.Minute)
	c, seq := claimed(t, s, f, one, "hi", at)
	projectionStep(t, s, c, 1, domain.Step{Consumed: []int64{seq}, Projection: raw(`{"v":1}`)}, at)
	projectionStep(t, s, c, 2, domain.Step{State: raw(`{"n":2}`)}, at)
	got := agentRow(t, s, one.ID)
	assert.JSONEq(t, `{"v":1}`, string(got.Projection), "none = unchanged")
	assert.JSONEq(t, `{"n":2}`, string(got.State))
	projectionStep(t, s, c, 3, domain.Step{Projection: raw(`{"v":3}`), Done: true}, at)
	assert.JSONEq(t, `{"v":3}`, string(agentRow(t, s, one.ID).Projection))
}

// testProjectionStaleKeeps: a commit fenced out by a newer epoch leaves the
// projection the last good commit stored.
func testProjectionStaleKeeps(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	at := T0().Add(time.Minute)
	c, seq := claimed(t, s, f, one, "hi", at)
	projectionStep(t, s, c, 1, domain.Step{Consumed: []int64{seq}, Projection: raw(`{"v":"good"}`)}, at)

	// the lease expires; another node steals it
	steal := at.Add(ttl + time.Second)
	c2, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, steal)
	require.NoError(t, err)
	require.True(t, ok)
	require.Greater(t, c2.Agent.Epoch, c.Agent.Epoch)

	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Projection: raw(`{"v":"stale"}`), Done: true}}, steal)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeStaleEpoch), "%v", err)
	assert.JSONEq(t, `{"v":"good"}`, string(agentRow(t, s, one.ID).Projection), "the stale commit changed nothing")
}

// testProjectionSpawn: a spawned child's row carries the projection its
// spawn's agent had; a child spawned without one has none.
func testProjectionSpawn(t *testing.T, s StepsStore) {
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	at := T0().Add(time.Minute)
	c, seq := claimed(t, s, f, one, "hi", at)
	with := childSpawn(one, at)
	with.Spawn.Agent.Projection = raw(`{"role":"scout"}`)
	without := childSpawn(one, at)
	projectionStep(t, s, c, 1, domain.Step{Consumed: []int64{seq}, Send: []domain.Send{with, without}, Done: true}, at)
	assert.JSONEq(t, `{"role":"scout"}`, string(agentRow(t, s, string(with.To)).Projection))
	assert.JSONEq(t, `{"role":"scout"}`, string(listedAgent(t, s, s1ID, string(with.To)).Projection))
	assert.Nil(t, agentRow(t, s, string(without.To)).Projection)
	assert.Nil(t, agentRow(t, s, one.ID).Projection, "the parent's is unchanged")
}

// testProjectionFork: a fork's actors carry the projection their origin
// rows had, and the fork's copied step rows carry their notes.
func testProjectionFork(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	at := T0().Add(time.Minute)
	c, seq := claimed(t, s, f, one, "hi", at)
	projectionStep(t, s, c, 1, domain.Step{Consumed: []int64{seq}, Projection: raw(`{"scene":"tavern"}`),
		Notes: []domain.Note{{Type: "loop.context_compacted", Body: raw(`{"dropped":3}`)}, {Type: "loop.mark"}}, Done: true}, at)
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	binds, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	cmd := domain.ForkCmd{From: s1ID, At: ledger[len(ledger)-1].Pos, NewID: beside(s1ID, id("fork")),
		AgentIDs: map[string]string{one.ID: id("fone"), f.two.ID: id("ftwo")}, BindingIDs: map[string]string{}, By: "op-1"}
	for _, b := range binds {
		cmd.BindingIDs[b.ID] = id("fbind")
	}
	_, err = s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)

	fOne := cmd.AgentIDs[one.ID]
	assert.JSONEq(t, `{"scene":"tavern"}`, string(agentRow(t, s, fOne).Projection))
	assert.JSONEq(t, `{"scene":"tavern"}`, string(listedAgent(t, s, cmd.NewID, fOne).Projection))
	assert.Nil(t, agentRow(t, s, cmd.AgentIDs[f.two.ID]).Projection)

	fl, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	var noted, plain int
	for _, e := range fl {
		if e.Entry != domain.EntryStep || e.Step.AgentID != fOne {
			continue
		}
		if e.Step.Epoch == c.Agent.Epoch && e.Step.Step == 1 {
			noted++
			assertNotes(t, e.Step.Notes)
		} else {
			plain++
			assert.Nil(t, e.Step.Notes, "a step with no notes")
		}
	}
	assert.Equal(t, 1, noted, "the noted step is copied")
	assert.Equal(t, 1, plain, "the boot step is copied")
	es := actorLedger(t, s, cmd.NewID, fOne)
	var rec []domain.ActorEntry
	for _, e := range es {
		if e.Kind == domain.ActorRecorded {
			rec = append(rec, e)
		}
	}
	require.Len(t, rec, 2)
	assert.Nil(t, rec[0].Recorded.Notes)
	assertNotes(t, rec[1].Recorded.Notes)
}

func assertNotes(t *testing.T, ns []domain.Note) {
	t.Helper()
	require.Len(t, ns, 2)
	assert.Equal(t, "loop.context_compacted", ns[0].Type)
	assert.JSONEq(t, `{"dropped":3}`, string(ns[0].Body))
	assert.Equal(t, "loop.mark", ns[1].Type)
	assert.Empty(t, ns[1].Body, "a note with no body reads back with none")
}

// testNotesRoundTrip: a step's notes come back with their types, in order,
// through the session ledger's step entry, the actor ledger's recorded
// entry and the turn's step rows; a step with none reads nil.
func testNotesRoundTrip(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	at := T0().Add(time.Minute)
	c, seq := claimed(t, s, f, one, "hi", at)
	projectionStep(t, s, c, 1, domain.Step{Consumed: []int64{seq},
		Notes: []domain.Note{{Type: "loop.context_compacted", Body: raw(`{"dropped":3}`)}, {Type: "loop.mark"}}}, at)
	projectionStep(t, s, c, 2, domain.Step{}, at)

	steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 2)
	assertNotes(t, steps[0].Notes)
	assert.Nil(t, steps[1].Notes, "a step with no notes reads nil")

	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var got []*domain.TurnStep
	for _, e := range ledger {
		if e.Entry == domain.EntryStep && e.Step.AgentID == one.ID {
			got = append(got, e.Step)
		}
	}
	require.Len(t, got, 3, "boot, then the turn's two steps")
	assert.Nil(t, got[0].Notes)
	assertNotes(t, got[1].Notes)
	assert.Nil(t, got[2].Notes)

	var rec []domain.ActorEntry
	for _, e := range actorLedger(t, s, s1ID, one.ID) {
		if e.Kind == domain.ActorRecorded {
			rec = append(rec, e)
		}
	}
	require.Len(t, rec, 3)
	assert.Nil(t, rec[0].Recorded.Notes)
	assertNotes(t, rec[1].Recorded.Notes)
	assert.Nil(t, rec[2].Recorded.Notes)
}
