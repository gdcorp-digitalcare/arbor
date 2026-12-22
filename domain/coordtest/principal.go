package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An actor's principal (docs/2026-11-10-design-connections.md §1): who it acts for, a
// fact of its row set when the row is made and never changed. Every store
// keeps it as given, on a root made with its session, an instance opened on
// demand and a child its parent spawns, and a fork and an import copy it.

var principalScenarios = map[string]func(*testing.T, SessionsStore){
	"PrincipalOnTheRow":           testPrincipalOnTheRow,
	"PrincipalOfAnInstance":       testPrincipalOfAnInstance,
	"PrincipalOfASpawnedChild":    testPrincipalOfASpawnedChild,
	"PrincipalForksAndImports":    testPrincipalForksAndImports,
	"PrincipalOutlivesItsCommits": testPrincipalOutlivesItsCommits,
}

// boundForest is a forest whose exposed root acts for p1 and whose other
// root for the app.
func boundForest(t *testing.T, s domain.Sessions, sessionID string) forest {
	t.Helper()
	f := newForest(sessionID)
	f.one.Principal = domain.ParticipantPrincipal("p1")
	f.two.Principal = domain.AppPrincipal()
	f.session.Participants = []domain.Participant{{ID: "p1", Role: "user", Subject: "cust-1", Audience: domain.AudienceCustomer, JoinedAt: T0()}}
	require.NoError(t, s.CreateSession(context.Background(), f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	return f
}

// testPrincipalOnTheRow: a root's principal is read back by every read of
// the row: GetAgent, ListAgents, the snapshot and a claim.
func testPrincipalOnTheRow(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := boundForest(t, s, s1ID)
	assert.Equal(t, domain.ParticipantPrincipal("p1"), agentRow(t, s, f.one.ID).Principal)
	assert.Equal(t, domain.AppPrincipal(), agentRow(t, s, f.two.ID).Principal)
	assert.Equal(t, domain.ParticipantPrincipal("p1"), listedAgent(t, s, s1ID, f.one.ID).Principal)
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}})
	require.NoError(t, err)
	for _, a := range snap.Agents {
		if a.ID == f.one.ID {
			assert.Equal(t, domain.ParticipantPrincipal("p1"), a.Principal, "the snapshot's row")
		}
	}
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, domain.ParticipantPrincipal("p1"), c.Agent.Principal, "the claim's row")
}

// testPrincipalOfAnInstance: an instance opened on demand keeps the
// principal it was built with.
func testPrincipalOfAnInstance(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := boundForest(t, s, s1ID)
	inst := instance(f, "assist", "p2")
	inst.Agent.Principal = domain.ParticipantPrincipal("p2")
	a, created, err := s.EnsureRootInstance(ctx, inst, T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, domain.ParticipantPrincipal("p2"), a.Principal)
	assert.Equal(t, domain.ParticipantPrincipal("p2"), agentRow(t, s, a.ID).Principal)
}

// testPrincipalOfASpawnedChild: a child's row keeps the principal its
// spawn gave it, whatever its parent's.
func testPrincipalOfASpawnedChild(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := boundForest(t, s, s1ID)
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	mk := func(name string, p domain.ActorPrincipal) domain.Agent {
		return domain.Agent{ID: id(name), SessionID: s1ID, ParentID: f.one.ID, DefinitionURN: "care:researcher:1", Name: name,
			Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0(), Principal: p}
	}
	inherits, other, app := mk("inherits", domain.ParticipantPrincipal("p1")), mk("other", domain.ParticipantPrincipal("p2")), mk("app", domain.AppPrincipal())
	var sends []domain.Send
	for _, ch := range []domain.Agent{inherits, other, app} {
		sends = append(sends, domain.SpawnSend(ch, domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: ch.ID, FromAgent: f.one.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}))
	}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: sends}}, T0()))
	assert.Equal(t, domain.ParticipantPrincipal("p1"), agentRow(t, s, inherits.ID).Principal)
	assert.Equal(t, domain.ParticipantPrincipal("p2"), agentRow(t, s, other.ID).Principal)
	assert.Equal(t, domain.AppPrincipal(), agentRow(t, s, app.ID).Principal)
	assert.Equal(t, domain.ParticipantPrincipal("p2"), listedAgent(t, s, s1ID, other.ID).Principal)
}

// testPrincipalOutlivesItsCommits: no commit changes it (a step writes
// state, status and projection, never who the actor acts for).
func testPrincipalOutlivesItsCommits(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := boundForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	at := T0().Add(time.Minute)
	c, seq := claimed(t, s, f, one, "hi", at)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}, State: raw(`{"n":1}`), Projection: raw(`{"p":1}`), Status: domain.AgentRunning, Done: true}}, at))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	assert.Equal(t, domain.ParticipantPrincipal("p1"), agentRow(t, s, one.ID).Principal)
}

// testPrincipalForksAndImports: a fork's copy and an import's keep each
// actor's principal.
func testPrincipalForksAndImports(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := boundForest(t, s, s1ID)
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())

	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	binds, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	cmd := domain.ForkCmd{From: s1ID, At: ledger[len(ledger)-1].Pos, NewID: beside(s1ID, id("fork")),
		AgentIDs: map[string]string{f.one.ID: id("fone"), f.two.ID: id("ftwo")}, BindingIDs: map[string]string{}, By: "op-1"}
	for _, b := range binds {
		cmd.BindingIDs[b.ID] = id("fbind")
	}
	_, err = s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, domain.ParticipantPrincipal("p1"), agentRow(t, s, cmd.AgentIDs[f.one.ID]).Principal, "the fork's copy")
	assert.Equal(t, domain.AppPrincipal(), agentRow(t, s, cmd.AgentIDs[f.two.ID]).Principal)

	closeSession(t, s, s1ID, T0().Add(time.Hour))
	arc := archiveFrom(t, s, s1ID)
	require.NoError(t, s.ArchiveSession(ctx, s1ID, domain.SessionArchive{Ref: "art", Size: 1, Head: arc.Head, At: T0().Add(2 * time.Hour)}))
	icmd := importCmd(arc)
	_, err = s.ImportSession(ctx, icmd, T0().Add(3*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, domain.ParticipantPrincipal("p1"), agentRow(t, s, icmd.AgentIDs[f.one.ID]).Principal, "the import's copy")
	assert.Equal(t, domain.AppPrincipal(), agentRow(t, s, icmd.AgentIDs[f.two.ID]).Principal)
}
