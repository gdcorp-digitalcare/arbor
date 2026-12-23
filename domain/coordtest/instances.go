package coordtest

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Instanced roots (model.md §4 "Route modes"): EnsureRootInstance finds or
// creates the open row of (session, definition, key) atomically.

// instance is the RootInstance a use case would build for key, with fresh
// ids; subs are attached as given.
// instance is an exposed instance (it carries the http module, as the open
// stamps an exposed root's) of definition for key.
func instance(f forest, definition, key string, binds ...domain.Binding) domain.RootInstance {
	a := domain.Agent{
		ID: id("inst"), SessionID: f.session.ID, DefinitionURN: "care:" + definition + ":1",
		Name: domain.InstanceName(definition, key), InstanceKey: key,
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: raw(`{}`)}, Status: domain.AgentInitializing, State: raw(`{}`),
		MaxLifetimeAt: T0().Add(6 * time.Hour), CreatedAt: T0(),
	}
	return domain.RootInstance{Agent: a, Definition: definition, Boot: boot(f, a), Bindings: binds}
}

func instanceEvents(t *testing.T, s domain.Ledger, sessionID string) []domain.InstanceOpenedPayload {
	t.Helper()
	rows, err := s.LedgerEvents(context.Background(), sessionID, []string{domain.LedgerEventInstanceOpened}, 0, 100)
	require.NoError(t, err)
	out := make([]domain.InstanceOpenedPayload, 0, len(rows))
	for _, r := range rows {
		var p domain.InstanceOpenedPayload
		require.NoError(t, json.Unmarshal(r.Payload, &p))
		out = append(out, p)
	}
	return out
}

// testAnInstanceIsARootWhateverParentItNames: the row an ensure creates is a
// root (no parent, path "/<id>") on every store, whatever parent id and path
// the caller's row carries (731a: Postgres stored the parent it was passed).
func testAnInstanceIsARootWhateverParentItNames(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	inst := instance(f, "assist", "p2")
	inst.Agent.ParentID = f.one.ID
	inst.Agent.Path = "/" + f.one.ID + "/" + inst.Agent.ID
	a, created, err := s.EnsureRootInstance(ctx, inst, T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, "", a.ParentID, "the answer is a root")
	assert.Equal(t, "/"+a.ID, a.Path)
	got, err := s.GetAgent(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, "", got.ParentID, "the stored row is a root")
	assert.Equal(t, "/"+a.ID, got.Path)
	all, err := s.ListAgents(ctx, f.session.ID)
	require.NoError(t, err)
	for _, x := range all {
		if x.ID == a.ID {
			assert.Equal(t, "", x.ParentID, "and a listing reads a root")
		}
	}
}

func testInstancesFindOrCreate(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))

	inst := instance(f, "assist", "p2")
	a, created, err := s.EnsureRootInstance(ctx, inst, T0().Add(time.Minute))
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, inst.Agent.ID, a.ID)
	assert.Equal(t, "p2", a.InstanceKey)
	assert.Equal(t, "assist[p2]", a.Name)
	assert.Equal(t, "", a.ParentID, "an instance is a root")
	assert.Equal(t, "/"+a.ID, a.Path)
	assert.Equal(t, domain.AgentInitializing, a.Status)

	got, err := s.GetAgent(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, "p2", got.InstanceKey, "the key is on the row")

	due, err := s.PeekDue(ctx, a.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindBoot, due[0].Kind, "the new row boots")

	again, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", "p2"), T0().Add(2*time.Minute))
	require.NoError(t, err)
	assert.False(t, created, "a second ensure of the key finds the row")
	assert.Equal(t, a.ID, again.ID)

	other, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", "p3"), T0().Add(3*time.Minute))
	require.NoError(t, err)
	assert.True(t, created, "a different key opens a different row")
	assert.NotEqual(t, a.ID, other.ID)

	desk, created, err := s.EnsureRootInstance(ctx, instance(f, "desk", "p2"), T0().Add(3*time.Minute))
	require.NoError(t, err)
	assert.True(t, created, "the same key on another definition is another row")
	assert.NotEqual(t, a.ID, desk.ID)

	agents, err := s.ListAgents(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Len(t, agents, 5, "two singletons and three instances")

	events := instanceEvents(t, s, f.session.ID)
	require.Len(t, events, 3, "one instance_opened per row created; a found row writes nothing")
	assert.Equal(t, domain.InstanceOpenedPayload{AgentID: a.ID, Definition: "assist", Key: "p2"}, events[0])
	assert.Equal(t, "p3", events[1].Key)
}

// A closed (or closing) instance is never reused: the key opens a new row,
// and its event names the one it follows.
func testInstancesClosedNotReused(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	first, _, err := s.EnsureRootInstance(ctx, instance(f, "assist", "p2"), T0())
	require.NoError(t, err)
	_, err = s.TerminateSubtree(ctx, first.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	closed, err := s.GetAgent(ctx, first.ID)
	require.NoError(t, err)
	require.Contains(t, []domain.AgentStatus{domain.AgentClosing, domain.AgentClosed}, closed.Status)

	next, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", "p2"), T0().Add(2*time.Minute))
	require.NoError(t, err)
	assert.True(t, created)
	assert.NotEqual(t, first.ID, next.ID)
	assert.Equal(t, "assist[p2]", next.Name)

	events := instanceEvents(t, s, f.session.ID)
	require.Len(t, events, 2)
	assert.Equal(t, "", events[0].Previous)
	assert.Equal(t, first.ID, events[1].Previous, "the new instance names the closed one it follows")

	found, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", "p2"), T0().Add(3*time.Minute))
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, next.ID, found.ID, "the open one is found, not the closed one")
}

// testInstancesRefusedWhileEveryRootCloses (defect pass P7): an end's
// targets are decided in its commit, so a root opened after it, while the
// others are still closing, is a root nothing terminates. EnsureRootInstance
// refuses one when every root of the session is closing or closed (a
// session with no root row yet opens one: testForkOfNoActorRowIsBornRunning),
// read in its own write: conflict.session_closing, no row, no event. The session's
// status does not change.
func testInstancesRefusedWhileEveryRootCloses(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	for _, a := range []domain.Agent{f.one, f.two} {
		_, err := s.TerminateSubtree(ctx, a.ID, T0())
		require.NoError(t, err)
	}
	ses, err := s.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionRunning, ses.Status, "the roots are closing, not closed")

	inst := instance(f, "assist", "p2")
	_, created, err := s.EnsureRootInstance(ctx, inst, T0().Add(time.Minute))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeSessionClosing), "%v", err)
	assert.False(t, domain.As(err).Retryable)
	assert.False(t, created)
	_, err = s.GetAgent(ctx, inst.Agent.ID)
	assert.True(t, domain.HasCode(err, "not_found.agent"), "no row: %v", err)
	assert.Empty(t, instanceEvents(t, s, f.session.ID), "no instance_opened")
	ses, err = s.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionRunning, ses.Status, "the session's status is the close's to change")
}

func testInstancesConcurrent(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	const n = 8
	insts := make([]domain.RootInstance, n)
	for i := range insts {
		insts[i] = instance(f, "assist", "p2")
	}
	var wg sync.WaitGroup
	got := make([]domain.Agent, n)
	made := make([]bool, n)
	errs := make([]error, n)
	for i := range insts {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for attempt := 0; attempt < 5; attempt++ {
				got[i], made[i], errs[i] = s.EnsureRootInstance(ctx, insts[i], T0())
				if errs[i] == nil || !domain.HasCode(errs[i], domain.CodeStoreRetry) {
					return
				}
			}
		}(i)
	}
	wg.Wait()
	creates := 0
	for i := range insts {
		require.NoError(t, errs[i])
		assert.Equal(t, got[0].ID, got[i].ID, "every ensure sees the one row")
		if made[i] {
			creates++
		}
	}
	assert.Equal(t, 1, creates, "concurrent ensures of one key create one row")
	assert.Len(t, instanceEvents(t, s, f.session.ID), 1)
}

func testInstancesRefusals(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	ghost := f
	ghost.session.ID = beside(f.session.ID, "nope")
	_, _, err := s.EnsureRootInstance(ctx, instance(ghost, "assist", "p2"), T0())
	assert.True(t, domain.HasCode(err, "not_found.session"), "got %v", err)

	_, err = s.TerminateSession(ctx, f.session.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	_, _, err = s.EnsureRootInstance(ctx, instance(f, "assist", "p2"), T0().Add(2*time.Minute))
	assert.True(t, domain.HasCode(err, domain.CodeSessionClosing), "got %v", err)

	cctx, cancel := context.WithCancel(ctx)
	cancel()
	g := createForest(t, s, id("ses"))
	_, _, err = s.EnsureRootInstance(cctx, instance(g, "assist", "p2"), T0())
	assert.Error(t, err, "a done context changes nothing")
}
