package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// bindingCreatedScenarios are the scenarios of Binding.Created (F-11): on
// every path that makes a binding, the position it records is exactly the
// last position its own write had given when the binding was made.
var bindingCreatedScenarios = map[string]func(*testing.T, SessionsStore){
	"BindingCreatedAtOpen":             testBindingCreatedAtOpen,
	"BindingCreatedAtInstanceOpen":     testBindingCreatedAtInstanceOpen,
	"BindingCreatedAtSpawn":            testBindingCreatedAtSpawn,
	"BindingCreatedAtSubscribe":        testBindingCreatedAtSubscribe,
	"BindingCreatedOfAForkAndAnImport": testBindingCreatedOfAForkAndAnImport,
}

// createdOf is the Created of each of a session's bindings, by id.
func createdOf(t *testing.T, s domain.Bindings, session string) map[string]int64 {
	t.Helper()
	bs, err := s.ListBindings(context.Background(), session)
	require.NoError(t, err)
	out := map[string]int64{}
	for _, b := range bs {
		out[b.ID] = b.Created
	}
	return out
}

// testBindingCreatedAtOpen: the bindings an open makes (an exposed root's
// stream and the one it was given) were made after the boots, the last
// position the open drew, which is the end of its write.
func testBindingCreatedAtOpen(t *testing.T, s SessionsStore) {
	f := newForest(s1ID)
	b := domain.Binding{ID: id("bind"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: f.one.ID},
		Types: []string{"reply"}, Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByDefinition}
	require.NoError(t, s.CreateSession(context.Background(), f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{b}))
	end := endPos(t, s, s1ID)
	got := createdOf(t, s, s1ID)
	require.Len(t, got, 2, "the root's stream and the given binding")
	for bid, created := range got {
		assert.Equal(t, end, created, "binding %s: the open's last position", bid)
	}
}

// testBindingCreatedAtInstanceOpen: an instanced root's bindings (its
// stream, the one it was given) were made after its boot message was
// written: that message's position, the last one drawn by then.
func testBindingCreatedAtInstanceOpen(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	before := endPos(t, s, s1ID)
	inst := instance(f, "assist", "p1")
	given := domain.Binding{ID: id("given"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: f.one.ID},
		Types: []string{"reply"}, Target: domain.BindingTarget{Actor: inst.Agent.ID}, Made: domain.MadeByDefinition}
	inst.Bindings = []domain.Binding{given}
	_, created, err := s.EnsureRootInstance(ctx, inst, T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, created)
	bootMsg := messageOf(t, s, s1ID, inst.Boot.ID)
	require.Greater(t, bootMsg.Seq, before)
	got := createdOf(t, s, s1ID)
	assert.Equal(t, bootMsg.Seq, got[given.ID], "the given binding: the boot message's position")
	assert.Equal(t, bootMsg.Seq, got[domain.StreamBindingID(inst.Agent.ID)], "the instance's stream: the boot message's position")
	assert.Less(t, bootMsg.Seq, endPos(t, s, s1ID), "the instance's own event comes after")
}

// testBindingCreatedAtSpawn: the binding a spawn makes (the child's outbox
// to its parent) and one the spawn was given were made in the spawning
// step's write, after everything else it wrote: its end.
func testBindingCreatedAtSpawn(t *testing.T, s SessionsStore) {
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	before := endPos(t, s, s1ID)
	given := domain.Binding{ID: id("given"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: f.two.ID},
		Types: []string{"note"}, Target: domain.BindingTarget{Actor: id("child")}, Made: domain.MadeByBehavior, StartNow: true}
	child := spawnChild(t, s, f, one, T0().Add(time.Second), given)
	end := endPos(t, s, s1ID)
	require.Greater(t, end, before)
	got := createdOf(t, s, s1ID)
	assert.Equal(t, end, got[domain.SpawnBindingID(child.ID)], "the spawn's own binding")
	assert.Equal(t, end, got[given.ID], "the binding the spawn was given")
}

// testBindingCreatedAtSubscribe: a binding a step subscribes (one that
// starts now, one that takes the history) was made in the step's write: its
// end, with a write before and after it that it is not.
func testBindingCreatedAtSubscribe(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	child := spawnChild(t, s, f, one, T0())
	emit(t, s, child, T0().Add(time.Second), out("note", `{"n":1}`))
	src := domain.BindingSource{Kind: domain.BindActor, Actor: child.ID}
	subscribe := func(b domain.Binding, step int, now time.Time) {
		t.Helper()
		c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: step, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Subscribe: []domain.Binding{b}}}, now))
		require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	}
	now := domain.Binding{ID: id("now"), Session: s1ID, Source: src, Types: []string{"note"}, Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior, StartNow: true}
	subscribe(now, 1, T0().Add(2*time.Second))
	endNow := endPos(t, s, s1ID)
	emit(t, s, child, T0().Add(3*time.Second), out("note", `{"n":2}`))
	require.Greater(t, endPos(t, s, s1ID), endNow)
	got := createdOf(t, s, s1ID)
	assert.Equal(t, endNow, got[now.ID], "a StartNow subscription: its step's end")

	hist := domain.Binding{ID: id("hist"), Session: s1ID, Source: src, Types: []string{"note"}, Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior}
	subscribe(hist, 1, T0().Add(4*time.Second))
	created := createdOf(t, s, s1ID)
	assert.Equal(t, endNow, created[now.ID], "the first stays what it was")
	assert.Greater(t, created[hist.ID], endNow, "after the write before it")
	assert.LessOrEqual(t, created[hist.ID], endPos(t, s, s1ID), "at or before its own write's end")
}

// testBindingCreatedOfAForkAndAnImport: a fork and an import map a
// binding's Created as they map every position: to the position of the copy
// of the last row at or before it.
func testBindingCreatedOfAForkAndAnImport(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	child := spawnChild(t, s, f, one, T0())
	emit(t, s, child, T0().Add(time.Second), out("note", `{"n":1}`))
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(2*time.Second))
	require.NoError(t, err)
	require.True(t, ok)
	early := domain.Binding{ID: id("early"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: child.ID},
		Types: []string{"note"}, Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior, StartNow: true}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Subscribe: []domain.Binding{early}}}, T0().Add(2*time.Second)))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	at := endPos(t, s, s1ID)
	originCreated := createdOf(t, s, s1ID)[early.ID]
	require.Equal(t, at, originCreated, "made in the write that ends at the point")
	emit(t, s, child, T0().Add(3*time.Second), out("note", `{"n":2}`))

	fork, _ := forkAllAt(t, s, s1ID, at)
	fl, err := s.LedgerSince(ctx, fork.ID, 0, 0)
	require.NoError(t, err)
	forked, err := s.ListBindings(ctx, fork.ID)
	require.NoError(t, err)
	var forkedEarly domain.Binding
	for _, b := range forked {
		if b.Made == domain.MadeByBehavior {
			forkedEarly = b
		}
	}
	require.NotEmpty(t, forkedEarly.ID, "the subscription made before the point is copied")
	var want int64
	for _, e := range fl {
		if e.OriginPos == originCreated {
			want = e.Pos
		}
	}
	require.NotZero(t, want, "the fork's copy of the row at the origin's Created")
	assert.Equal(t, want, forkedEarly.Created, "a fork's binding: the copy's position")

	arc := archiveFrom(t, s, s1ID)
	prefix, err := arc.Prefix(at)
	require.NoError(t, err)
	cmd := importCmd(prefix)
	_, err = s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	il, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	var rows []domain.LedgerEntry
	for _, e := range arc.Entries {
		if e.Pos <= at {
			rows = append(rows, e)
		}
	}
	require.Len(t, il, len(rows)+1, "the imported event, then the prefix's rows")
	want = 0
	for i, e := range rows {
		if e.Pos == originCreated {
			want = il[i+1].Pos
		}
	}
	require.NotZero(t, want)
	imported := createdOf(t, s, cmd.NewID)
	require.Len(t, imported, 3, "the root's stream, the spawn's binding and the subscription")
	assert.Equal(t, want, imported[cmd.BindingIDs[early.ID]], "an import's binding: the copy's position")
}
