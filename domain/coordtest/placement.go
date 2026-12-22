package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Placement (docs/2026-11-07-design-placement.md §3): every row the kernel writes for
// a session carries the placement its id carries, so a store that routes
// by placement finds them in one handle.
var placementSessionScenarios = map[string]func(*testing.T, SessionsStore){
	"SessionCarriesItsPlacement":                   testSessionCarriesItsPlacement,
	"AForkKeepsAndAnImportTakesItsPlacement":       testForkAndImportPlacement,
	"LifecycleCallsArePlacedWithTheirSessions":     testLifecycleCallsPlaced,
	"ActorsAndBindingsCarryTheirSessionsPlacement": testActorsAndBindingsPlaced,
	"MisplacedActorsAndBindingsAreRefused":         testMisplacedRowsRefused,
}

var placementStepScenarios = map[string]func(*testing.T, StepsStore){
	"ACommitWritesOnlyItsSessionsPlacement": testCommitPlacement,
}

// The row reads its placement from its id, whatever a write says; an id
// with no placement is the default's ("").
func testSessionCarriesItsPlacement(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	f.session.Placement = "elsewhere"
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	got, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, "care", got.Placement, "the id's placement, not the write's")
	plain := createForest(t, s, rawID("plain"))
	got, err = s.GetSession(ctx, plain.session.ID)
	require.NoError(t, err)
	assert.Equal(t, "", got.Placement, "an id with no placement is the default's")

	found, err := s.FindSessions(ctx, domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	require.Len(t, found, 2)
	for _, x := range found {
		assert.Equal(t, domain.PlacementOf(x.ID), x.Placement, "a listed session reads it too: %s", x.ID)
	}
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}})
	require.NoError(t, err)
	assert.Equal(t, "care", snap.Session.Placement, "and a snapshot")
}

// A fork is placed with its origin (domain.PlacedWith: its copy is one
// transaction beside the origin's rows); an import is placed where its new
// id says, and its archive keeps the origin's for the record.
func testForkAndImportPlacement(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	at := lastPos(t, s, s1ID)
	fork, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: at, NewID: beside(s1ID, id("fork")),
		AgentIDs: map[string]string{f.one.ID: id("fone"), f.two.ID: id("ftwo")}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, "care", fork.Placement, "the fork's answer")
	got, err := s.GetSession(ctx, fork.ID)
	require.NoError(t, err)
	assert.Equal(t, "care", got.Placement, "the fork's row")
	agents, err := s.ListAgents(ctx, fork.ID)
	require.NoError(t, err)
	for _, a := range agents {
		assert.Equal(t, "care", domain.PlacementOf(a.SessionID), "a copied actor is the fork's: %s", a.ID)
	}

	a := archiveFrom(t, s, s1ID)
	assert.Equal(t, "care", a.Session.Placement, "the archive keeps the origin's placement")
	cmd := importCmd(a)
	imported, err := s.ImportSession(ctx, cmd, T0().Add(2*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, "imported", imported.Placement, "an import is placed by its new id")
	got, err = s.GetSession(ctx, cmd.NewID)
	require.NoError(t, err)
	assert.Equal(t, "imported", got.Placement)
	agents, err = s.ListAgents(ctx, cmd.NewID)
	require.NoError(t, err)
	require.NotEmpty(t, agents)
	for _, a := range agents {
		assert.Equal(t, cmd.NewID, a.SessionID, "an imported actor is the import's: %s", a.ID)
	}
}

// Every owed lifecycle call names the session it is about (§3.4), so its
// row is placed with it: a close's with the session, a fork's with the
// fork, an import's with the import.
func testLifecycleCallsPlaced(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := usingForest(t, s, s1ID)
	at := lastPos(t, s, s1ID)
	fork, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: at, NewID: beside(s1ID, id("fork")),
		AgentIDs: map[string]string{f.one.ID: id("fone"), f.two.ID: id("ftwo")}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	closeSession(t, s, s1ID, T0().Add(time.Minute))
	imported, err := s.ImportSession(ctx, importCmd(archiveFrom(t, s, s1ID)), T0().Add(2*time.Hour))
	require.NoError(t, err)

	all := owedCalls(t, s, "")
	require.NotEmpty(t, all)
	about := map[string]int{}
	for _, c := range all {
		require.NotEmpty(t, c.Session, "a row names its session: %+v", c)
		about[c.Session]++
		assert.Contains(t, []string{s1ID, fork.ID, imported.ID}, c.Session)
	}
	assert.Positive(t, about[s1ID], "the close's")
	assert.Positive(t, about[fork.ID], "the fork's")
	assert.Positive(t, about[imported.ID], "the import's")
	for id := range about {
		for _, c := range owedCalls(t, s, id) {
			assert.Equal(t, domain.PlacementOf(id), domain.PlacementOf(c.Session), "listed by its session, placed with it")
		}
	}
}

// What a commit writes (a child, its boot, a message, an outbox entry, a
// binding) is of the committing actor's session (§3.3: the commit names
// the actor, the store finds the session, and every row it writes names
// that session, so the placement derives from it).
func testCommitPlacement(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	other := inApp(newForest(s2ID), "rpg")
	require.NoError(t, s.CreateSession(ctx, other.session, []domain.Agent{other.one, other.two}, []domain.Message{boot(other, other.one), boot(other, other.two)}, nil))
	work := watchWork(t, s)
	one := bootAgent(t, s, f.one, T0())
	bind := domain.Binding{ID: id("bind"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: one.ID},
		Types: []string{"reply"}, Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByBehavior}
	child := spawnChild(t, s, f, one, T0().Add(time.Minute), bind)
	notices := awaitWork(t, work, child.ID)
	assert.Equal(t, "care", domain.PlacementOf(notices[0].SessionID), "a notice names the session")

	agents, err := s.ListAgents(ctx, s1ID)
	require.NoError(t, err)
	require.Len(t, agents, 3)
	for _, a := range agents {
		assert.Equal(t, "care", domain.PlacementOf(a.SessionID), "%s", a.ID)
	}
	due, err := s.PeekDue(ctx, child.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	require.NotEmpty(t, due)
	for _, m := range due {
		assert.Equal(t, s1ID, m.SessionID, "a sent message is the sender's session's")
	}
	binds, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	for _, b := range binds {
		assert.Equal(t, s1ID, b.Session, "a binding is its session's: %s", b.ID)
	}
	others, err := s.ListAgents(ctx, other.session.ID)
	require.NoError(t, err)
	for _, a := range others {
		assert.Equal(t, "rpg", domain.PlacementOf(a.SessionID), "the other session's rows stay its own")
	}
}

// Every actor and binding row of a session carries the session's
// placement in its id (domain.PlacedID): the roots, the bindings a create
// makes (an exposed root's stream binding among them), a child and its
// spawn binding, a subscription, an instance, a fork's and an import's new
// ids.
func testActorsAndBindingsPlaced(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	sub := domain.Binding{ID: id("sub"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: one.ID},
		Types: []string{"reply"}, Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByBehavior}
	spawnChild(t, s, f, one, T0().Add(time.Minute), sub)
	_, _, err := s.EnsureRootInstance(ctx, instance(f, "assist", "k"), T0().Add(time.Minute))
	require.NoError(t, err)
	rowsPlaced := func(sessionID, want string) {
		t.Helper()
		agents, err := s.ListAgents(ctx, sessionID)
		require.NoError(t, err)
		require.NotEmpty(t, agents)
		for _, a := range agents {
			assert.Equal(t, want, domain.PlacementOf(a.ID), "actor %s of %s", a.ID, sessionID)
		}
		binds, err := s.ListBindings(ctx, sessionID)
		require.NoError(t, err)
		require.NotEmpty(t, binds)
		for _, b := range binds {
			assert.Equal(t, want, domain.PlacementOf(b.ID), "binding %s of %s", b.ID, sessionID)
		}
	}
	rowsPlaced(s1ID, "care")

	at := lastPos(t, s, s1ID)
	agents, err := s.ListAgents(ctx, s1ID)
	require.NoError(t, err)
	binds, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	cmd := domain.ForkCmd{From: s1ID, At: at, NewID: beside(s1ID, id("fork")), AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "op-1"}
	for _, a := range agents {
		cmd.AgentIDs[a.ID] = beside(cmd.NewID, rawID("f"))
	}
	for _, b := range binds {
		cmd.BindingIDs[b.ID] = beside(cmd.NewID, rawID("fb"))
	}
	fork, err := s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	rowsPlaced(fork.ID, "care")

	imp := importCmd(archiveFrom(t, s, s1ID))
	got, err := s.ImportSession(ctx, imp, T0().Add(2*time.Hour))
	require.NoError(t, err)
	rowsPlaced(got.ID, "imported")
}

// An actor or a binding whose id is placed apart from its session is
// refused (domain.PlacedIn), and nothing of the write stands: a create's
// root or binding, an instance, a commit's child, its binding or a
// subscription, a fork's or an import's new id.
func testMisplacedRowsRefused(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	refused := func(err error, what string) {
		t.Helper()
		assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "%s: %v", what, err)
	}
	f := newForest(s2ID)
	f.two.ID = "rpg." + unplaced(f.two.ID)
	refused(s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil), "a root")
	_, err := s.GetSession(ctx, s2ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "nothing written: %v", err)
	f = newForest(s2ID)
	bad := domain.Binding{ID: "rpg.b", Source: domain.BindingSource{Kind: domain.BindSession}, Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByDefinition}
	refused(s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{bad}), "a binding")

	f = createForest(t, s, s1ID)
	inst := instance(f, "assist", "k")
	inst.Agent.ID = "rpg." + unplaced(inst.Agent.ID)
	inst.Boot.ToAgent = inst.Agent.ID
	_, _, err = s.EnsureRootInstance(ctx, inst, T0())
	refused(err, "an instance")

	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: "rpg.child", SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	spawn := domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: child.ID, FromAgent: one.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})
	refused(s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{spawn}}}, T0().Add(time.Minute)), "a child")
	sub := domain.Binding{ID: "rpg.sub", Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: one.ID},
		Types: []string{"reply"}, Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByBehavior}
	refused(s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Subscribe: []domain.Binding{sub}}}, T0().Add(time.Minute)), "a subscription")
	steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	assert.Empty(t, steps, "a refused commit commits nothing")

	at := lastPos(t, s, s1ID)
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: at, NewID: beside(s1ID, id("fork")),
		AgentIDs: map[string]string{f.one.ID: "rpg.f1", f.two.ID: id("f2")}, By: "op-1"}, T0().Add(time.Hour))
	refused(err, "a fork's new actor")
	imp := importCmd(archiveFrom(t, s, s1ID))
	for k := range imp.AgentIDs {
		imp.AgentIDs[k] = "care." + rawID("x")
		break
	}
	_, err = s.ImportSession(ctx, imp, T0().Add(time.Hour))
	refused(err, "an import's new actor")
}
