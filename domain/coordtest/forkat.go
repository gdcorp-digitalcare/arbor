package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// forkAtScenarios are the scenarios of a fork at an earlier point (cure
// group g3): what was made after the point is not in the fork.
var forkAtScenarios = map[string]func(*testing.T, SessionsStore){
	"ForkAtCopiesNoInstancedRootOpenedAfterIt":     testForkAtCopiesNoInstancedRootOpenedAfterIt,
	"ForkAtCopiesAnInstancedRootOpenedExactlyAtIt": testForkAtCopiesAnInstancedRootOpenedExactlyAtIt,
	"ForkAtCopiesAnInstancedRootWithNoOpenEvent":   testForkAtCopiesAnInstancedRootWithNoOpenEvent,
	"ImportOfAnInstancedRootKeepsItsBirthStep":     testImportOfAnInstancedRootKeepsItsBirthStep,
	"ForkAtCopiesNoBindingMadeAfterIt":             testForkAtCopiesNoBindingMadeAfterIt,
	"ForkShowsTheProjectionAsOfThePoint":           testForkShowsTheProjectionAsOfThePoint,
	"ImportOfAPrefixShowsTheProjectionAsOfTheHead": testImportOfAPrefixShowsTheProjectionAsOfTheHead,
}

// testForkAtCopiesNoInstancedRootOpenedAfterIt: an instanced root opened
// after the fork point (its instance_opened event past it) is not copied,
// as a child spawned after it is not; one opened at or before it is.
func testForkAtCopiesNoInstancedRootOpenedAfterIt(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	early := instance(f, "assist", "p1")
	early.Agent.ID = id("early")
	early.Boot = boot(f, early.Agent)
	_, created, err := s.EnsureRootInstance(ctx, early, T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, created)
	at := endPos(t, s, s1ID)

	late := instance(f, "assist", "p2")
	late.Agent.ID = id("late")
	late.Boot = boot(f, late.Agent)
	_, created, err = s.EnsureRootInstance(ctx, late, T0().Add(2*time.Minute))
	require.NoError(t, err)
	require.True(t, created)

	fork, _ := forkAllAt(t, s, s1ID, at)
	agents, err := s.ListAgents(ctx, fork.ID)
	require.NoError(t, err)
	names := map[string]bool{}
	for _, a := range agents {
		names[a.Name] = true
	}
	assert.True(t, names["assist[p1]"], "the instance opened before the point is copied")
	assert.False(t, names["assist[p2]"], "the instance opened after the point is not")
	assert.Len(t, agents, 3, "two roots and the early instance")
	assert.Equal(t, domain.SessionRunning, mustSession(t, s, fork.ID).Status)
}

func mustSession(t *testing.T, s domain.Sessions, sid string) domain.Session {
	t.Helper()
	got, err := s.GetSession(context.Background(), sid)
	require.NoError(t, err)
	return got
}

// testForkAtCopiesNoBindingMadeAfterIt (F-11): a copied actor's
// subscription made after the fork point (Step.Subscribe, one that starts
// now and one that takes the history) is not in the fork, as a binding to
// an actor spawned after it is not; the binding the actor made before the
// point is.
func testForkAtCopiesNoBindingMadeAfterIt(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	child := spawnChild(t, s, f, one, T0())
	emit(t, s, child, T0().Add(time.Second), out("note", `{"n":1}`))

	subscribe := func(b domain.Binding, now time.Time) {
		t.Helper()
		c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Subscribe: []domain.Binding{b}}}, now))
		require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	}
	src := domain.BindingSource{Kind: domain.BindActor, Actor: child.ID}
	early := domain.Binding{ID: id("early"), Session: s1ID, Source: src, Types: []string{"note"}, Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior, StartNow: true}
	subscribe(early, T0().Add(2*time.Second))
	kept, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	at := endPos(t, s, s1ID)

	subscribe(domain.Binding{ID: id("now"), Session: s1ID, Source: src, Types: []string{"note"}, Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior, StartNow: true}, T0().Add(3*time.Second))
	subscribe(domain.Binding{ID: id("hist"), Session: s1ID, Source: src, Types: []string{"note"}, Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior}, T0().Add(4*time.Second))
	all, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	require.Len(t, all, len(kept)+2)

	fork, _ := forkAllAt(t, s, s1ID, at)
	got, err := s.ListBindings(ctx, fork.ID)
	require.NoError(t, err)
	assert.Len(t, got, len(kept), "the two subscriptions made after the point are not copied")
}

// projectionFixture is a session whose actors show a projection that
// changes after a point: one is created showing {"v":0}, its first step
// shows {"v":1} (before the point) and its next {"v":2} (after); two is
// created showing {"w":0} and shows {"w":9} only after the point.
type projectionFixture struct {
	f   forest
	one domain.Agent
	two domain.Agent
	at  int64
}

func buildProjectionFixture(t *testing.T, s SessionsStore) projectionFixture {
	t.Helper()
	ctx := context.Background()
	f := newForest(s1ID)
	f.one.Projection = raw(`{"v":0}`)
	f.two.Projection = raw(`{"w":0}`)
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	step := func(a domain.Agent, text string, at time.Time, projection string) {
		t.Helper()
		c, seq := claimed(t, s, f, a, text, at)
		projectionStep(t, s, c, 1, domain.Step{Consumed: []int64{seq}, Projection: raw(projection), Done: true}, at)
		require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
	}
	step(one, "first", T0().Add(time.Minute), `{"v":1}`)
	fx := projectionFixture{f: f, one: one, two: two, at: endPos(t, s, s1ID)}
	step(one, "second", T0().Add(2*time.Minute), `{"v":2}`)
	step(two, "later", T0().Add(3*time.Minute), `{"w":9}`)
	return fx
}

func projectionOf(t *testing.T, s domain.Actors, session, agent string) string {
	t.Helper()
	return string(listedAgent(t, s, session, agent).Projection)
}

// testForkShowsTheProjectionAsOfThePoint (F-8): an actor whose projection
// changes after the point shows, in the fork, the one it showed at it; one
// that set none by then shows the one it was created with.
func testForkShowsTheProjectionAsOfThePoint(t *testing.T, s SessionsStore) {
	fx := buildProjectionFixture(t, s)
	assert.JSONEq(t, `{"v":2}`, projectionOf(t, s, s1ID, fx.one.ID), "the origin shows its newest")
	fork, ids := forkAllAt(t, s, s1ID, fx.at)
	assert.JSONEq(t, `{"v":1}`, projectionOf(t, s, fork.ID, ids[fx.one.ID]), "as of the point")
	assert.JSONEq(t, `{"w":0}`, projectionOf(t, s, fork.ID, ids[fx.two.ID]), "none set by the point: the initial one")

	again, ids2 := forkAllAt(t, s, fork.ID, endPos(t, s, fork.ID))
	assert.JSONEq(t, `{"v":1}`, projectionOf(t, s, again.ID, ids2[ids[fx.one.ID]]), "a fork of a fork keeps it")
	assert.JSONEq(t, `{"w":0}`, projectionOf(t, s, again.ID, ids2[ids[fx.two.ID]]))
}

// testImportOfAPrefixShowsTheProjectionAsOfTheHead (F-8): an archive's
// prefix at a point imports with each actor's projection as of it.
func testImportOfAPrefixShowsTheProjectionAsOfTheHead(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildProjectionFixture(t, s)
	arc := archiveFrom(t, s, s1ID)
	prefix, err := arc.Prefix(fx.at)
	require.NoError(t, err)
	cmd := importCmd(prefix)
	_, err = s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.JSONEq(t, `{"v":1}`, projectionOf(t, s, cmd.NewID, cmd.AgentIDs[fx.one.ID]))
	assert.JSONEq(t, `{"w":0}`, projectionOf(t, s, cmd.NewID, cmd.AgentIDs[fx.two.ID]))

	whole := importCmd(arc)
	_, err = s.ImportSession(ctx, whole, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.JSONEq(t, `{"v":2}`, projectionOf(t, s, whole.NewID, whole.AgentIDs[fx.one.ID]), "a whole archive keeps the newest")
	assert.JSONEq(t, `{"w":9}`, projectionOf(t, s, whole.NewID, whole.AgentIDs[fx.two.ID]))
}

// testForkAtCopiesAnInstancedRootOpenedExactlyAtIt (F-7): the point is the
// end of the write that opened the instance and its instance_opened event
// is that write's last row, so it is at the point exactly: copied (p <= at).
func testForkAtCopiesAnInstancedRootOpenedExactlyAtIt(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	inst := instance(f, "assist", "p1")
	_, created, err := s.EnsureRootInstance(ctx, inst, T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, created)
	at := endPos(t, s, s1ID)
	evs, err := s.LedgerEvents(ctx, s1ID, []string{domain.LedgerEventInstanceOpened}, 0, 10)
	require.NoError(t, err)
	require.Len(t, evs, 1)
	require.Equal(t, at, evs[0].Pos, "the event is the write's last row: the point is its position")

	fork, ids := forkAllAt(t, s, s1ID, at)
	agents, err := s.ListAgents(ctx, fork.ID)
	require.NoError(t, err)
	var names []string
	for _, a := range agents {
		names = append(names, a.Name)
	}
	assert.Contains(t, names, "assist[p1]", "opened at the point: copied")
	assert.Contains(t, ids, inst.Agent.ID)
	assert.Len(t, agents, 3)
}

// testForkAtCopiesAnInstancedRootWithNoOpenEvent (F-7): an instanced root
// no instance_opened event names (the open wrote none) is copied as a root
// is, whatever the point.
func testForkAtCopiesAnInstancedRootWithNoOpenEvent(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	f.two.InstanceKey = "k1"
	f.two.Name = domain.InstanceName("two", "k1")
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	evs, err := s.LedgerEvents(ctx, s1ID, []string{domain.LedgerEventInstanceOpened}, 0, 10)
	require.NoError(t, err)
	require.Empty(t, evs, "no instance_opened event")
	at := endPos(t, s, s1ID)

	fork, _ := forkAllAt(t, s, s1ID, at)
	agents, err := s.ListAgents(ctx, fork.ID)
	require.NoError(t, err)
	assert.Len(t, agents, 2, "both roots, the instanced one too")
}

// testImportOfAnInstancedRootKeepsItsBirthStep: an instanced root has no
// parent, so no step spawned it: its SpawnedSessionStep is 0 in the origin,
// in an import of the archive, and in an import of a transcript that
// carries no step numbers (which derives them from the spawn events; the
// instance_opened event of a root names no step).
func testImportOfAnInstancedRootKeepsItsBirthStep(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	inst := instance(f, "assist", "p1")
	_, created, err := s.EnsureRootInstance(ctx, inst, T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, created)
	bootAgent(t, s, inst.Agent, T0().Add(2*time.Minute))
	origin := listedAgent(t, s, s1ID, inst.Agent.ID)
	require.Zero(t, origin.SpawnedSessionStep, "an instanced root is spawned by no step")
	require.NotZero(t, origin.LastSessionStep)

	arc := archiveFrom(t, s, s1ID)
	whole := importCmd(arc)
	_, err = s.ImportSession(ctx, whole, T0().Add(time.Hour))
	require.NoError(t, err)
	got := listedAgent(t, s, whole.NewID, whole.AgentIDs[inst.Agent.ID])
	assert.Zero(t, got.SpawnedSessionStep, "the import of the archive")
	assert.Equal(t, origin.LastSessionStep, got.LastSessionStep)

	out := cloneArchive(arc)
	for i, e := range out.Entries {
		if e.Step != nil {
			out.Entries[i].Step.SessionStep = 0
			out.Entries[i].Step.Meter = out.Entries[i].Step.Meter.Clone()
			delete(out.Entries[i].Step.Meter, domain.CounterSteps)
		}
	}
	out.Session.Meter, out.Index = nil, nil
	for i := range out.Actors {
		out.Actors[i].SpawnedSessionStep, out.Actors[i].LastSessionStep = 0, 0
	}
	cmd := importCmd(out)
	_, err = s.ImportSession(ctx, cmd, T0().Add(2*time.Hour))
	require.NoError(t, err)
	got = listedAgent(t, s, cmd.NewID, cmd.AgentIDs[inst.Agent.ID])
	assert.Zero(t, got.SpawnedSessionStep, "the import of a transcript: derived as the origin's")
	assert.Equal(t, origin.LastSessionStep, got.LastSessionStep)
}
