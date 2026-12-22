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

// The instanced roots' rules (EnsureRootInstance) that the mutation triage
// of store/memory/coordination.go (2026-11-15) found no case asserting: what
// an ensure finds is its own session's open root, whichever session and
// whichever kind of row shares the key; what it refuses while no root
// lives; which closed row a new one follows; what it refuses and what it
// writes beside the row.
var instanceRowScenarios = map[string]func(*testing.T, ActorsStore){
	"InstancesAreFoundInTheirOwnSessionAmongRoots":    testInstancesAreFoundInTheirOwnSessionAmongRoots,
	"InstancesRefusedUntilARootOfTheSessionLives":     testInstancesRefusedUntilARootOfTheSessionLives,
	"InstanceFollowsTheNewestClosedRowOfItsKey":       testInstanceFollowsTheNewestClosedRowOfItsKey,
	"InstanceRefusesATakenActorIDAndAnUnknownBinding": testInstanceRefusesATakenActorIDAndAnUnknownBinding,
	"InstanceIsARootWithItsBindingsInItsSession":      testInstanceIsARootWithItsBindingsInItsSession,
	"InstanceOpenedIsMatchedByTheSessionsBindings":    testInstanceOpenedIsMatchedByTheSessionsBindings,
}

// testInstancesAreFoundInTheirOwnSessionAmongRoots: the open row of a key is
// found among the roots of the one session; the same key and definition in
// another session, or on a child of this one, is another row; a closed row
// (killed, not only closing) is not found.
func testInstancesAreFoundInTheirOwnSessionAmongRoots(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	g := createForest(t, s, id("ses"))

	a, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", "k"), T0())
	require.NoError(t, err)
	require.True(t, created)
	b, created, err := s.EnsureRootInstance(ctx, instance(g, "assist", "k"), T0())
	require.NoError(t, err)
	assert.True(t, created, "the key of another session is another row")
	assert.NotEqual(t, a.ID, b.ID)
	assert.Equal(t, g.session.ID, b.SessionID)

	// a child of the session that carries the same key and definition
	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: id("child"), SessionID: f.session.ID, ParentID: one.ID, DefinitionURN: "care:assist:1", InstanceKey: "k2",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
		Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: child.ID, FromAgent: one.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0()))
	d, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", "k2"), T0())
	require.NoError(t, err)
	assert.True(t, created, "a child with the key is no instance of it")
	assert.NotEqual(t, child.ID, d.ID)
	assert.Empty(t, d.ParentID)

	// a closed row is not found: the key opens a new one
	_, err = s.KillSubtree(ctx, a.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, domain.AgentClosed, agentRow(t, s, a.ID).Status)
	e, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", "k"), T0().Add(2*time.Minute))
	require.NoError(t, err)
	assert.True(t, created, "a closed row is never reused")
	assert.NotEqual(t, a.ID, e.ID)
	found, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", "k"), T0().Add(3*time.Minute))
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, e.ID, found.ID)
}

// testInstancesRefusedUntilARootOfTheSessionLives: no instance opens while
// every root of its own session is closing or closed, whatever the other
// sessions' roots do, whatever a root's children do, and whichever of the two
// each root is.
func testInstancesRefusedUntilARootOfTheSessionLives(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	refused := func(f forest, what string) {
		t.Helper()
		inst := instance(f, "assist", "p")
		_, created, err := s.EnsureRootInstance(ctx, inst, T0().Add(time.Hour))
		require.Error(t, err, what)
		assert.True(t, domain.HasCode(err, domain.CodeSessionClosing), "%s: %v", what, err)
		assert.False(t, created, what)
		_, err = s.GetAgent(ctx, inst.Agent.ID)
		assert.True(t, domain.HasCode(err, "not_found.agent"), "%s: no row: %v", what, err)
	}

	// roots closing, beside another session whose roots live
	a := createForest(t, s, id("ses"))
	live := createForest(t, s, id("ses"))
	for _, r := range []domain.Agent{a.one, a.two} {
		_, err := s.TerminateSubtree(ctx, r.ID, T0())
		require.NoError(t, err)
	}
	refused(a, "closing roots, another session's roots live")
	_, created, err := s.EnsureRootInstance(ctx, instance(live, "assist", "p"), T0())
	require.NoError(t, err)
	assert.True(t, created, "the session whose roots live opens one")

	// one root closed (killed), the other closing
	b := createForest(t, s, id("ses"))
	_, err = s.KillSubtree(ctx, b.one.ID, T0())
	require.NoError(t, err)
	_, err = s.TerminateSubtree(ctx, b.two.ID, T0())
	require.NoError(t, err)
	require.Equal(t, domain.SessionRunning, sessionRow(t, s, b.session.ID).Status)
	refused(b, "one root closed and the other closing")

	// a root closing with a child that still lives, the other root closing:
	// a state only an import makes (a close ends its subtree)
	src := createForest(t, s, id("ses"))
	one := bootAgent(t, s, src.one, T0())
	kid := spawnChild(t, s, src, one, T0())
	imp := importForest(t, s, src, []string{one.ID}, nil, T0())
	c := imp.forest
	require.Equal(t, domain.AgentClosing, agentRow(t, s, imp.ids[one.ID]).Status)
	require.True(t, agentRow(t, s, imp.ids[kid.ID]).Status.Live(), "the child lives")
	_, err = s.TerminateSubtree(ctx, c.two.ID, T0())
	require.NoError(t, err)
	refused(c, "a closing root with a live child")
}

// testInstanceFollowsTheNewestClosedRowOfItsKey: the event of a new row names
// the newest closing or closed row of the key: by creation time, and among
// rows created at one instant by the greater id.
func testInstanceFollowsTheNewestClosedRowOfItsKey(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	opened := func(newID string, created time.Time, wantPrevious string, kill bool) {
		t.Helper()
		inst := instance(f, "assist", "k")
		inst.Agent.ID, inst.Agent.CreatedAt = newID, created
		inst.Boot.ToAgent = newID
		a, made, err := s.EnsureRootInstance(ctx, inst, created)
		require.NoError(t, err)
		require.True(t, made, newID)
		events := instanceEvents(t, s, f.session.ID)
		assert.Equal(t, wantPrevious, events[len(events)-1].Previous, "the row %s follows", newID)
		if kill {
			_, err = s.KillSubtree(ctx, a.ID, created)
		} else {
			_, err = s.TerminateSubtree(ctx, a.ID, created)
		}
		require.NoError(t, err)
	}
	// created later, with ids that fall: the newest by time, not by id
	previous := ""
	for i := 0; i < 5; i++ {
		newID := beside(f.session.ID, fmt.Sprintf("gen-a%d", 9-i))
		opened(newID, T0().Add(time.Duration(i+1)*time.Minute), previous, i%2 == 0)
		previous = newID
	}
	// created at one instant, with ids that rise: the greatest id
	for i := 0; i < 5; i++ {
		newID := beside(f.session.ID, fmt.Sprintf("gen-b%d", i))
		opened(newID, T0().Add(time.Hour), previous, i%2 == 1)
		previous = newID
	}
}

// testInstanceRefusesATakenActorIDAndAnUnknownBinding: a new row whose id any
// actor holds is conflict.duplicate, a binding that names an actor the
// session does not hold is not_found.agent, and nothing of either stands.
func testInstanceRefusesATakenActorIDAndAnUnknownBinding(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))

	taken := instance(f, "assist", "k")
	taken.Agent.ID = f.two.ID
	taken.Boot.ToAgent = f.two.ID
	_, created, err := s.EnsureRootInstance(ctx, taken, T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "%v", err)
	assert.False(t, created)
	assert.Empty(t, instanceEvents(t, s, f.session.ID))

	inst := instance(f, "assist", "k", domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindActor, Actor: id("ghost")},
		Types: []string{"reply"}, Target: domain.BindingTarget{Actor: "placeholder"}, Made: domain.MadeByDefinition})
	inst.Bindings[0].Target.Actor = inst.Agent.ID
	_, created, err = s.EnsureRootInstance(ctx, inst, T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "not_found.agent"), "%v", err)
	assert.False(t, created)
	_, err = s.GetAgent(ctx, inst.Agent.ID)
	assert.True(t, domain.HasCode(err, "not_found.agent"), "no row: %v", err)
	assert.Empty(t, instanceEvents(t, s, f.session.ID))
}

// testInstanceIsARootWithItsBindingsInItsSession: an instance's path is its
// own, and its bindings are the session's whatever session they name.
func testInstanceIsARootWithItsBindingsInItsSession(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	bid := id("bind")
	inst := instance(f, "assist", "k", domain.Binding{ID: bid, Source: domain.BindingSource{Kind: domain.BindActor, Actor: f.one.ID},
		Types: []string{"reply"}, Made: domain.MadeByDefinition})
	inst.Bindings[0].Target.Actor = inst.Agent.ID
	a, created, err := s.EnsureRootInstance(ctx, inst, T0())
	require.NoError(t, err)
	require.True(t, created)
	got := agentRow(t, s, a.ID)
	assert.Equal(t, "/"+a.ID, got.Path)
	b := bindingByID(t, s, f.session.ID, bid)
	assert.Equal(t, f.session.ID, b.Session, "a binding with no session is the instance's")
}

// testInstanceOpenedIsMatchedByTheSessionsBindings: the instance_opened event
// is an entry like any other: a binding of the session that matches it
// delivers it, in the write that opens the row.
func testInstanceOpenedIsMatchedByTheSessionsBindings(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	tap := domain.Binding{ID: id("tap"), Session: f.session.ID, Source: domain.BindingSource{Kind: domain.BindForest, Actor: f.two.ID},
		Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByDefinition}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{tap}))
	assert.Empty(t, delivered(t, s, f.two.ID, T0()))
	a, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", "k"), T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, created)
	got := delivered(t, s, f.two.ID, T0().Add(time.Minute))
	require.Len(t, got, 1, "the event reaches the tap in the write that wrote it")
	assert.Equal(t, domain.LedgerEventInstanceOpened, string(got[0].Kind))
	assert.Equal(t, a.ID, got[0].FromAgent)
}
