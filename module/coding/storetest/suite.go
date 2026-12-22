// Package storetest is the coding module's Store contract (coding.Store:
// the workspaces' rows, the session's approvals, the agents' held waits):
// one suite, run against the in-memory store and the SQLite and Postgres
// ones. A behavior difference between them is a bug in the contract. Errors
// are read by their code through the envelope.
package storetest

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/host"
)

// T0 is the scenarios' clock.
var T0 = time.Date(2026, 11, 9, 9, 0, 0, 0, time.UTC)

// Run runs every scenario on a fresh store from open.
func Run(t *testing.T, open func(t *testing.T) coding.Store) {
	for name, fn := range map[string]func(*testing.T, coding.Store){
		"CreateRoundTrips":                 testCreate,
		"CreateIdempotent":                 testCreateIdempotent,
		"List":                             testList,
		"Materialize":                      testMaterialize,
		"SetHead":                          testSetHead,
		"SetLeftOut":                       testSetLeftOut,
		"Close":                            testClose,
		"Prune":                            testPrune,
		"Closed":                           testClosed,
		"Held":                             testHeld,
		"DeleteSession":                    testDeleteSession,
		"SessionSweep":                     testSessionSweep,
		"Delete":                           testDelete,
		"NotFound":                         testNotFound,
		"Cancelled":                        testCancelled,
		"Concurrent":                       testConcurrent,
		"Approvals":                        testApprovals,
		"ApprovalsGoWithRows":              testApprovalsDeleteSession,
		"WaitAddRoundTrips":                testWaitAdd,
		"WaitAddIdempotent":                testWaitAddIdempotent,
		"WaitListOrder":                    testWaitListOrder,
		"WaitRemove":                       testWaitRemove,
		"WaitDue":                          testWaitDue,
		"WaitDeleteActor":                  testWaitDeleteActor,
		"WaitsGoWithRows":                  testWaitDeleteSession,
		"WaitConcurrent":                   testWaitConcurrent,
		"WaitEmptyIsNotError":              testWaitEmpty,
		"ApprovalsAndWaitsCancelled":       testApprovalsAndWaitsCancelled,
		"InstantsReadBackToTheMicrosecond": testInstantsReadBackToTheMicrosecond,
		"BoundsAreCutLikeStoredTimes":      testBoundsAreCutLikeStoredTimes,
	} {
		t.Run(name, func(t *testing.T) { fn(t, open(t)) })
	}
}

// Sample is a full open row for actor in session.
func Sample(actor, session string) coding.Workspace {
	return coding.Workspace{
		Actor: actor, Session: session, App: "fixer", Partition: "acme", Name: "repo",
		Alias: "app", Remote: "file:///srv/app.git", Mirror: "/home/mirrors/abc.git", Clone: "/home/clones/" + actor,
		StateDir: "/home/state/" + actor, Node: "node-1",
		Branch: "arbor/s1/repo", Base: "1111111111111111111111111111111111111111", Head: "1111111111111111111111111111111111111111",
		State: coding.StateOpen, Policy: json.RawMessage(`{"repo":{"url":"file:///srv/app.git"}}`), OpenedAt: T0,
	}
}

func create(t *testing.T, s coding.Store, w coding.Workspace) coding.Workspace {
	t.Helper()
	got, created, err := s.Create(context.Background(), w)
	require.NoError(t, err)
	require.True(t, created)
	return got
}

func get(t *testing.T, s coding.Store, actor string) coding.Workspace {
	t.Helper()
	w, err := s.Get(context.Background(), actor)
	require.NoError(t, err)
	return w
}

func testCreate(t *testing.T, s coding.Store) {
	w := Sample("s1.a1", "s1")
	w.Local = "/Users/me/app"
	w.Origin = "s0.a9"
	got := create(t, s, w)
	assert.Equal(t, w, got)
	back := get(t, s, "s1.a1")
	assert.JSONEq(t, string(w.Policy), string(back.Policy), "the policy round-trips as JSON")
	back.Policy = w.Policy
	assert.Equal(t, w, back, "every field round-trips")

	bare := coding.Workspace{Actor: "s1.a2", Session: "s1", App: "fixer", State: coding.StateForked, OpenedAt: T0}
	create(t, s, bare)
	b := get(t, s, "s1.a2")
	assert.Equal(t, coding.StateForked, b.State)
	assert.True(t, b.ClosedAt.IsZero())
	assert.Empty(t, b.Clone)
	assert.Empty(t, b.StateDir)
	assert.Empty(t, b.Node)
}

func testCreateIdempotent(t *testing.T, s coding.Store) {
	ctx := context.Background()
	w := create(t, s, Sample("s1.a1", "s1"))
	other := Sample("s1.a1", "s1")
	other.Clone, other.Branch, other.Node = "/elsewhere", "other", "node-2"
	again, created, err := s.Create(ctx, other)
	require.NoError(t, err)
	assert.False(t, created, "the actor has a row")
	assert.Equal(t, w.Clone, again.Clone, "the stored row is returned unchanged")
	assert.Equal(t, w.Node, again.Node)
	assert.Equal(t, w.Branch, get(t, s, "s1.a1").Branch)
}

func testList(t *testing.T, s coding.Store) {
	ctx := context.Background()
	b := Sample("s1.b", "s1")
	b.OpenedAt = T0.Add(time.Minute)
	create(t, s, b)
	a := Sample("s1.a", "s1")
	a.OpenedAt = T0.Add(time.Minute)
	create(t, s, a)
	create(t, s, Sample("s1.z", "s1"))
	create(t, s, Sample("s2.a", "s2"))

	ws, err := s.List(ctx, "s1")
	require.NoError(t, err)
	var ids []string
	for _, w := range ws {
		ids = append(ids, w.Actor)
	}
	assert.Equal(t, []string{"s1.z", "s1.a", "s1.b"}, ids, "by opened, then actor")

	none, err := s.List(ctx, "nope")
	require.NoError(t, err)
	assert.Empty(t, none)
	assert.NotNil(t, none, "an empty list, not nil")
}

func testMaterialize(t *testing.T, s coding.Store) {
	ctx := context.Background()
	f := coding.Workspace{Actor: "s2.a1", Session: "s2", App: "fixer", Name: "repo", Alias: "app", Mirror: "/m.git",
		State: coding.StateForked, Origin: "s1.a1", OpenedAt: T0}
	create(t, s, f)
	p := coding.Placed{Node: "node-2", Clone: "/clones/s2.a1", StateDir: "/state/s2.a1", Branch: "arbor/s2/repo", Base: "2222", Head: "2222"}
	w, err := s.Materialize(ctx, "s2.a1", p)
	require.NoError(t, err)
	assert.Equal(t, coding.StateOpen, w.State)
	assert.Equal(t, "/clones/s2.a1", w.Clone)
	assert.Equal(t, "/state/s2.a1", w.StateDir)
	assert.Equal(t, "node-2", w.Node, "the node that made its tree holds it")
	assert.Equal(t, "arbor/s2/repo", w.Branch)
	assert.Equal(t, "2222", w.Base)
	assert.Equal(t, "2222", w.Head)
	assert.Equal(t, "s1.a1", w.Origin, "the origin stays")
	assert.Equal(t, "/m.git", w.Mirror, "the mirror stays")
	assert.Equal(t, w, get(t, s, "s2.a1"))

	again, err := s.Materialize(ctx, "s2.a1", p)
	require.NoError(t, err, "the same clone again is a no-op")
	assert.Equal(t, w, again)

	_, err = s.Materialize(ctx, "s2.a1", coding.Placed{Clone: "/other", Branch: "x", Base: "3", Head: "3"})
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceState), "another clone of an open row: %v", err)

	create(t, s, Sample("s1.a1", "s1"))
	require.NoError(t, s.Close(ctx, "s1.a1", T0))
	_, err = s.Materialize(ctx, "s1.a1", coding.Placed{Clone: "/x", Branch: "x", Base: "3", Head: "3"})
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceState), "a closed row: %v", err)
}

func testSetHead(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Sample("s1.a1", "s1"))
	require.NoError(t, s.SetHead(ctx, "s1.a1", "abcd"))
	assert.Equal(t, "abcd", get(t, s, "s1.a1").Head)
	assert.Equal(t, "1111111111111111111111111111111111111111", get(t, s, "s1.a1").Base, "the base stays")

	require.NoError(t, s.Close(ctx, "s1.a1", T0))
	err := s.SetHead(ctx, "s1.a1", "ef01")
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceState), "a closed row: %v", err)
	assert.Equal(t, "abcd", get(t, s, "s1.a1").Head)
}

func testSetLeftOut(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Sample("s1.a1", "s1"))
	assert.False(t, get(t, s, "s1.a1").LeftOut.Any(), "a fresh row left nothing out")
	l := coding.LeftOut{Names: []string{".github/workflows/x.yml (added)", ".npmrc (changed)"}, Total: 3, Hidden: 1, Only: true}
	require.NoError(t, s.SetLeftOut(ctx, "s1.a1", l))
	assert.Equal(t, l, get(t, s, "s1.a1").LeftOut)
	assert.Equal(t, "1111111111111111111111111111111111111111", get(t, s, "s1.a1").Head, "the head stays")
	require.NoError(t, s.SetLeftOut(ctx, "s1.a1", coding.LeftOut{}), "the last checkpoint's fact replaces the earlier")
	assert.False(t, get(t, s, "s1.a1").LeftOut.Any())

	require.NoError(t, s.SetLeftOut(ctx, "s1.a1", l))
	require.NoError(t, s.Close(ctx, "s1.a1", T0))
	assert.Equal(t, l, get(t, s, "s1.a1").LeftOut, "a close keeps it")
	assert.True(t, domain.HasCode(s.SetLeftOut(ctx, "s1.a1", coding.LeftOut{}), coding.CodeWorkspaceState), "a closed row")
	assert.True(t, domain.HasCode(s.SetLeftOut(ctx, "nope", l), coding.CodeWorkspaceNotFound))
}

func testClose(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Sample("s1.a1", "s1"))
	require.NoError(t, s.Close(ctx, "s1.a1", T0.Add(time.Hour)))
	w := get(t, s, "s1.a1")
	assert.Equal(t, coding.StateClosed, w.State)
	assert.Equal(t, T0.Add(time.Hour), w.ClosedAt)
	assert.Equal(t, "/home/state/s1.a1", w.StateDir, "the state is kept with the tree")

	require.NoError(t, s.Close(ctx, "s1.a1", T0.Add(2*time.Hour)), "a close made again")
	assert.Equal(t, T0.Add(time.Hour), get(t, s, "s1.a1").ClosedAt, "the first close stands")

	f := coding.Workspace{Actor: "s1.f", Session: "s1", App: "fixer", State: coding.StateForked, OpenedAt: T0}
	create(t, s, f)
	require.NoError(t, s.Close(ctx, "s1.f", T0))
	assert.Equal(t, coding.StateClosed, get(t, s, "s1.f").State, "a fork's row that never cloned closes too")
}

func testPrune(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Sample("s1.a1", "s1"))
	err := s.Prune(ctx, "s1.a1")
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceState), "an open row is not pruned: %v", err)
	require.NoError(t, s.Close(ctx, "s1.a1", T0))
	require.NoError(t, s.Prune(ctx, "s1.a1"))
	w := get(t, s, "s1.a1")
	assert.Equal(t, coding.StatePruned, w.State)
	assert.Equal(t, T0, w.ClosedAt)
	require.NoError(t, s.Prune(ctx, "s1.a1"), "a prune made again")
	require.NoError(t, s.Close(ctx, "s1.a1", T0.Add(time.Hour)), "a close after the prune changes nothing")
	assert.Equal(t, coding.StatePruned, get(t, s, "s1.a1").State)
}

func testClosed(t *testing.T, s coding.Store) {
	ctx := context.Background()
	for i, id := range []string{"s1.c", "s1.a", "s1.b"} {
		create(t, s, Sample(id, "s1"))
		require.NoError(t, s.Close(ctx, id, T0.Add(time.Duration(3-i)*time.Hour)))
	}
	create(t, s, Sample("s1.open", "s1"))
	create(t, s, Sample("s1.pruned", "s1"))
	require.NoError(t, s.Close(ctx, "s1.pruned", T0))
	require.NoError(t, s.Prune(ctx, "s1.pruned"))

	ws, err := s.Closed(ctx, T0.Add(2*time.Hour), 0)
	require.NoError(t, err)
	var ids []string
	for _, w := range ws {
		ids = append(ids, w.Actor)
	}
	assert.Equal(t, []string{"s1.b", "s1.a"}, ids, "closed at or before, oldest first; never open or pruned")

	ws, err = s.Closed(ctx, T0.Add(10*time.Hour), 1)
	require.NoError(t, err)
	require.Len(t, ws, 1)
	assert.Equal(t, "s1.b", ws[0].Actor)

	none, err := s.Closed(ctx, T0, 0)
	require.NoError(t, err)
	assert.Empty(t, none)
	assert.NotNil(t, none)
}

func testHeld(t *testing.T, s coding.Store) {
	ctx := context.Background()
	late := Sample("s1.late", "s1")
	late.OpenedAt = T0.Add(time.Minute)
	create(t, s, late)
	create(t, s, Sample("s1.b", "s1"))
	create(t, s, Sample("s2.a", "s2"))
	other := Sample("s1.other", "s1")
	other.Node = "node-2"
	create(t, s, other)
	create(t, s, Sample("s1.closed", "s1"))
	require.NoError(t, s.Close(ctx, "s1.closed", T0))
	create(t, s, coding.Workspace{Actor: "s1.forked", Session: "s1", App: "fixer", State: coding.StateForked, OpenedAt: T0})

	ws, err := s.Held(ctx, "node-1")
	require.NoError(t, err)
	var ids []string
	for _, w := range ws {
		ids = append(ids, w.Actor)
	}
	assert.Equal(t, []string{"s1.b", "s2.a", "s1.late"}, ids, "the node's open rows, by opened then actor: never another node's, a closed or a forked one")

	none, err := s.Held(ctx, "node-9")
	require.NoError(t, err)
	assert.Empty(t, none)
	assert.NotNil(t, none)
}

func testDeleteSession(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Sample("s1.b", "s1"))
	create(t, s, Sample("s1.a", "s1"))
	create(t, s, Sample("s2.a", "s2"))
	gone, err := s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	require.Len(t, gone, 2)
	assert.Equal(t, "s1.a", gone[0].Actor, "by actor")
	assert.Equal(t, "/home/state/s1.a", gone[0].StateDir, "with what to remove")
	_, err = s.Get(ctx, "s1.a")
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceNotFound))
	get(t, s, "s2.a")

	again, err := s.DeleteSession(ctx, "s1")
	require.NoError(t, err, "a delete made again")
	assert.Empty(t, again)
	assert.NotNil(t, again)
}

func testDelete(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Sample("s1.a", "s1"))
	create(t, s, Sample("s1.b", "s1"))
	addWait(t, s, SampleWait("w1", "s1.a", "s1"))
	addWait(t, s, SampleWait("w2", "s1.b", "s1"))
	require.NoError(t, s.Delete(ctx, "s1.a"))
	_, err := s.Get(ctx, "s1.a")
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceNotFound), "%v", err)
	waits, err := s.ListWaits(ctx, "s1.a")
	require.NoError(t, err)
	assert.Empty(t, waits, "its waits go with it")
	get(t, s, "s1.b")
	waits, err = s.ListWaits(ctx, "s1.b")
	require.NoError(t, err)
	assert.Len(t, waits, 1)
	require.NoError(t, s.Delete(ctx, "s1.a"), "a delete made again")
}

func testNotFound(t *testing.T, s coding.Store) {
	ctx := context.Background()
	_, err := s.Get(ctx, "nope")
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceNotFound), "%v", err)
	_, err = s.Materialize(ctx, "nope", coding.Placed{Clone: "/c", Branch: "b", Base: "1", Head: "1"})
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceNotFound), "%v", err)
	assert.True(t, domain.HasCode(s.SetHead(ctx, "nope", "1"), coding.CodeWorkspaceNotFound))
	assert.True(t, domain.HasCode(s.Close(ctx, "nope", T0), coding.CodeWorkspaceNotFound))
	assert.True(t, domain.HasCode(s.Prune(ctx, "nope"), coding.CodeWorkspaceNotFound))
}

func unavailable(t *testing.T, op string, err error) {
	t.Helper()
	assert.True(t, domain.HasCode(err, "unavailable"), "%s: %v", op, err)
	assert.True(t, domain.IsRetryable(err), "%s is retryable: %v", op, err)
}

func testCancelled(t *testing.T, s coding.Store) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := s.Create(ctx, Sample("s1.a", "s1"))
	unavailable(t, "Create", err)
	_, err = s.Get(ctx, "s1.a")
	unavailable(t, "Get", err)
	_, err = s.List(ctx, "s1")
	unavailable(t, "List", err)
	_, err = s.Closed(ctx, T0, 0)
	unavailable(t, "Closed", err)
	_, err = s.Held(ctx, "node-1")
	unavailable(t, "Held", err)
	_, err = s.Get(context.Background(), "s1.a")
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceNotFound), "nothing a done context was handed was kept: %v", err)
}

func testConcurrent(t *testing.T, s coding.Store) {
	ctx := context.Background()
	var wg sync.WaitGroup
	created := make([]bool, 8)
	errs := make([]error, 8)
	for i := range created {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, created[i], errs[i] = s.Create(ctx, Sample("s1.a", "s1"))
		}()
	}
	wg.Wait()
	n := 0
	for i := range created {
		require.NoError(t, errs[i])
		if created[i] {
			n++
		}
	}
	assert.Equal(t, 1, n, "one of eight concurrent opens creates the row")
}

// ---- the approvals ------------------------------------------------------------------------

func testApprovals(t *testing.T, a coding.Store) {
	ctx := context.Background()
	_, ok, err := a.Approval(ctx, "s1", "shell:git push")
	require.NoError(t, err)
	assert.False(t, ok)
	require.NoError(t, a.RememberApproval(ctx, "s1", "shell:git push", "ops", T0))
	require.NoError(t, a.RememberApproval(ctx, "s1", "shell:git push", "later", T0.Add(time.Hour)), "a repeat keeps the first")
	by, ok, err := a.Approval(ctx, "s1", "shell:git push")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "ops", by)
	_, ok, _ = a.Approval(ctx, "s2", "shell:git push")
	assert.False(t, ok, "another session's")
	_, ok, _ = a.Approval(ctx, "s1", "shell:git push --force")
	assert.False(t, ok, "another invocation")
}

func testApprovalsDeleteSession(t *testing.T, a coding.Store) {
	ctx := context.Background()
	require.NoError(t, a.RememberApproval(ctx, "s1", "shell:git push", "ops", T0))
	require.NoError(t, a.RememberApproval(ctx, "s2", "shell:git push", "ops", T0))
	_, err := a.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	_, ok, _ := a.Approval(ctx, "s1", "shell:git push")
	assert.False(t, ok, "gone with the session")
	_, ok, _ = a.Approval(ctx, "s2", "shell:git push")
	assert.True(t, ok, "another session's stays")
	_, err = a.DeleteSession(ctx, "s1")
	require.NoError(t, err, "a delete made again")
}

// ---- the held waits -----------------------------------------------------------------------

// SampleWait is a wait of actor in session on process p1, due an hour after
// T0.
func SampleWait(id, actor, session string) host.Wait {
	return host.Wait{ID: id, Actor: actor, Session: session, Process: "p1", Until: "output", Pattern: `ready in \d+`,
		Agent: session + ".agent", Call: "call-" + id, Deadline: T0.Add(time.Hour)}
}

func addWait(t *testing.T, s coding.Store, w host.Wait) {
	t.Helper()
	require.NoError(t, s.AddWait(context.Background(), w))
}

func waitIDs(ws []host.Wait) []string {
	out := []string{}
	for _, w := range ws {
		out = append(out, w.ID)
	}
	return out
}

// sameWait asserts two waits are one: every field equal, the deadline
// compared as an instant and handed back in UTC.
func sameWait(t *testing.T, want, got host.Wait) {
	t.Helper()
	assert.True(t, want.Deadline.Equal(got.Deadline), "deadline %v, want %v", got.Deadline, want.Deadline)
	assert.Equal(t, time.UTC, got.Deadline.Location(), "the deadline in UTC")
	want.Deadline, got.Deadline = time.Time{}, time.Time{}
	assert.Equal(t, want, got)
}

func testWaitAdd(t *testing.T, s coding.Store) {
	ctx := context.Background()
	w := SampleWait("w1", "s1.ws", "s1")
	w.Deadline = w.Deadline.In(time.FixedZone("east", 3600))
	addWait(t, s, w)
	got, err := s.ListWaits(ctx, "s1.ws")
	require.NoError(t, err)
	require.Len(t, got, 1)
	sameWait(t, w, got[0])
	other, err := s.ListWaits(ctx, "s1.other")
	require.NoError(t, err)
	assert.Empty(t, other, "another actor's are not listed")
	assert.NotNil(t, other, "an empty list, not nil")
}

func testWaitAddIdempotent(t *testing.T, s coding.Store) {
	ctx := context.Background()
	w := SampleWait("w1", "s1.ws", "s1")
	addWait(t, s, w)
	again := w
	again.Call, again.Deadline = "another", T0
	addWait(t, s, again)
	got, err := s.ListWaits(ctx, "s1.ws")
	require.NoError(t, err)
	require.Len(t, got, 1, "a wait of an id kept already is unchanged")
	sameWait(t, w, got[0])
}

func testWaitListOrder(t *testing.T, s coding.Store) {
	ctx := context.Background()
	// ids and deadlines out of order: the order is the adding's
	for i, id := range []string{"w9", "w2", "w5", "w1"} {
		w := SampleWait(id, "s1.ws", "s1")
		w.Deadline = T0.Add(time.Duration(4-i) * time.Minute)
		addWait(t, s, w)
	}
	addWait(t, s, SampleWait("x1", "s1.other", "s1"))
	got, err := s.ListWaits(ctx, "s1.ws")
	require.NoError(t, err)
	assert.Equal(t, []string{"w9", "w2", "w5", "w1"}, waitIDs(got), "oldest first")
}

func testWaitRemove(t *testing.T, s coding.Store) {
	ctx := context.Background()
	for _, id := range []string{"w1", "w2", "w3"} {
		addWait(t, s, SampleWait(id, "s1.ws", "s1"))
	}
	addWait(t, s, SampleWait("w4", "s1.other", "s1"))
	require.NoError(t, s.RemoveWaits(ctx, "s1.ws", []string{"w1", "w3", "unknown", "w4"}))
	got, err := s.ListWaits(ctx, "s1.ws")
	require.NoError(t, err)
	assert.Equal(t, []string{"w2"}, waitIDs(got))
	got, err = s.ListWaits(ctx, "s1.other")
	require.NoError(t, err)
	assert.Equal(t, []string{"w4"}, waitIDs(got), "another actor's wait of that id stays")
	require.NoError(t, s.RemoveWaits(ctx, "s1.ws", nil), "removing nothing is no error")
	require.NoError(t, s.RemoveWaits(ctx, "s1.ws", []string{"w1"}), "removing again is no error")
}

func testWaitDue(t *testing.T, s coding.Store) {
	ctx := context.Background()
	at := func(id, actor string, d time.Duration) {
		w := SampleWait(id, actor, "s1")
		w.Deadline = T0.Add(d)
		addWait(t, s, w)
	}
	at("late", "s1.a", time.Hour)
	at("now", "s1.b", 0)
	at("past", "s1.a", -time.Minute)
	at("soon", "s1.c", time.Second)
	got, err := s.DueWaits(ctx, T0)
	require.NoError(t, err)
	assert.Equal(t, []string{"now", "past"}, waitIDs(got), "a deadline not after now is due, of any actor, oldest first")
	got, err = s.DueWaits(ctx, T0.Add(time.Second).In(time.FixedZone("west", -7200)))
	require.NoError(t, err)
	assert.Equal(t, []string{"now", "past", "soon"}, waitIDs(got), "now compared as an instant")
	got, err = s.DueWaits(ctx, T0.Add(-time.Hour))
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NotNil(t, got)
}

func testWaitDeleteActor(t *testing.T, s coding.Store) {
	ctx := context.Background()
	addWait(t, s, SampleWait("w1", "s1.ws", "s1"))
	addWait(t, s, SampleWait("w2", "s1.ws", "s1"))
	addWait(t, s, SampleWait("w3", "s1.other", "s1"))
	n, err := s.DeleteActor(ctx, "s1.ws")
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	got, err := s.ListWaits(ctx, "s1.ws")
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = s.ListWaits(ctx, "s1.other")
	require.NoError(t, err)
	assert.Len(t, got, 1)
	n, err = s.DeleteActor(ctx, "s1.ws")
	require.NoError(t, err)
	assert.Zero(t, n, "a removal made again finds nothing")
}

func testWaitDeleteSession(t *testing.T, s coding.Store) {
	ctx := context.Background()
	addWait(t, s, SampleWait("w1", "s1.ws", "s1"))
	addWait(t, s, SampleWait("w2", "s1.ws2", "s1"))
	addWait(t, s, SampleWait("w3", "s2.ws", "s2"))
	_, err := s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	for _, a := range []string{"s1.ws", "s1.ws2"} {
		got, err := s.ListWaits(ctx, a)
		require.NoError(t, err)
		assert.Empty(t, got, "gone with the session")
	}
	got, err := s.ListWaits(ctx, "s2.ws")
	require.NoError(t, err)
	assert.Len(t, got, 1, "another session's stay")
}

func testWaitEmpty(t *testing.T, s coding.Store) {
	ctx := context.Background()
	got, err := s.ListWaits(ctx, "nobody")
	require.NoError(t, err)
	assert.Empty(t, got)
	n, err := s.DeleteActor(ctx, "nobody")
	require.NoError(t, err)
	assert.Zero(t, n)
}

func testWaitConcurrent(t *testing.T, s coding.Store) {
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make([]error, 16)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.AddWait(ctx, SampleWait(fmt.Sprintf("w%02d", i%8), "s1.ws", "s1"))
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	got, err := s.ListWaits(ctx, "s1.ws")
	require.NoError(t, err)
	assert.Len(t, got, 8, "each id kept once")
}

func testApprovalsAndWaitsCancelled(t *testing.T, s coding.Store) {
	addWait(t, s, SampleWait("w1", "s1.ws", "s1"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	unavailable(t, "RememberApproval", s.RememberApproval(ctx, "s1", "k", "x", T0))
	_, _, err := s.Approval(ctx, "s1", "k")
	unavailable(t, "Approval", err)
	unavailable(t, "AddWait", s.AddWait(ctx, SampleWait("w2", "s1.ws", "s1")))
	_, err = s.ListWaits(ctx, "s1.ws")
	unavailable(t, "ListWaits", err)
	unavailable(t, "RemoveWaits", s.RemoveWaits(ctx, "s1.ws", []string{"w1"}))
	_, err = s.DueWaits(ctx, T0.Add(24*time.Hour))
	unavailable(t, "DueWaits", err)
	_, err = s.DeleteActor(ctx, "s1.ws")
	unavailable(t, "DeleteActor", err)
	_, err = s.DeleteSession(ctx, "s1")
	unavailable(t, "DeleteSession", err)
	_, ok, err := s.Approval(context.Background(), "s1", "k")
	require.NoError(t, err)
	assert.False(t, ok, "nothing a done context was handed was kept")
	got, err := s.ListWaits(context.Background(), "s1.ws")
	require.NoError(t, err)
	assert.Len(t, got, 1, "a cancelled call changed nothing")
}

// RunDown runs the scenario of a store that cannot be reached, on every
// store: open gives a fresh store and what takes it down (the memory
// store's Unavailable, a closed database, a closed pool). A store that is
// down answers every call unavailable and retryable, never internal: the
// caller may try again, and the edge answers 503, not 500.
func RunDown(t *testing.T, open func(t *testing.T) (s coding.Store, down func())) {
	t.Run("DownIsUnavailable", func(t *testing.T) {
		s, down := open(t)
		ctx := context.Background()
		_, _, err := s.Create(ctx, Sample("s1.a", "s1"))
		require.NoError(t, err)
		require.NoError(t, s.RememberApproval(ctx, "s1", "k", "x", T0))
		require.NoError(t, s.AddWait(ctx, SampleWait("w1", "s1.a", "s1")))
		down()
		_, _, err = s.Create(ctx, Sample("s1.b", "s1"))
		unavailable(t, "Create", err)
		_, err = s.Get(ctx, "s1.a")
		unavailable(t, "Get", err)
		_, err = s.List(ctx, "s1")
		unavailable(t, "List", err)
		_, err = s.Materialize(ctx, "s1.a", coding.Placed{Clone: "clone", Branch: "branch", Base: "base", Head: "head"})
		unavailable(t, "Materialize", err)
		unavailable(t, "SetHead", s.SetHead(ctx, "s1.a", "head"))
		unavailable(t, "SetLeftOut", s.SetLeftOut(ctx, "s1.a", coding.LeftOut{Total: 1}))
		unavailable(t, "Close", s.Close(ctx, "s1.a", T0))
		unavailable(t, "Prune", s.Prune(ctx, "s1.a"))
		_, err = s.Closed(ctx, T0, 0)
		unavailable(t, "Closed", err)
		_, err = s.Held(ctx, "node-1")
		unavailable(t, "Held", err)
		unavailable(t, "Delete", s.Delete(ctx, "s1.a"))
		_, err = s.DeleteSession(ctx, "s1")
		unavailable(t, "DeleteSession", err)
		_, err = s.SessionsAfter(ctx, coding.WorkspaceSessions, "", 10)
		unavailable(t, "SessionsAfter", err)
		_, err = s.SessionRows(ctx, "s1")
		unavailable(t, "SessionRows", err)
		unavailable(t, "RememberApproval", s.RememberApproval(ctx, "s1", "k", "x", T0))
		_, _, err = s.Approval(ctx, "s1", "k")
		unavailable(t, "Approval", err)
		unavailable(t, "AddWait", s.AddWait(ctx, SampleWait("w2", "s1.a", "s1")))
		_, err = s.ListWaits(ctx, "s1.a")
		unavailable(t, "ListWaits", err)
		unavailable(t, "RemoveWaits", s.RemoveWaits(ctx, "s1.a", []string{"w1"}))
		_, err = s.DueWaits(ctx, T0)
		unavailable(t, "DueWaits", err)
		_, err = s.DeleteActor(ctx, "s1.a")
		unavailable(t, "DeleteActor", err)
	})
}

// An instant with a sub-microsecond part is read back to the microsecond,
// the finest time Postgres keeps, by every store. The part is below half a
// microsecond, so cutting and rounding agree.
func testInstantsReadBackToTheMicrosecond(t *testing.T, s coding.Store) {
	ctx := context.Background()
	fine := T0.Add(1234*time.Microsecond + 400*time.Nanosecond)
	cut := T0.Add(1234 * time.Microsecond)
	w := Sample("s1.a1", "s1")
	w.OpenedAt = fine
	create(t, s, w)
	assert.Equal(t, cut, get(t, s, "s1.a1").OpenedAt, "opened_at")

	wait := SampleWait("w1", "s1.a1", "s1")
	wait.Deadline = fine.Add(time.Hour)
	addWait(t, s, wait)
	got, err := s.ListWaits(ctx, "s1.a1")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, cut.Add(time.Hour), got[0].Deadline, "deadline")
}

// A time a read is bounded by is cut the way a stored time is: a value
// written at an instant X with a sub-microsecond part is found by a bound
// equal to X uncut, as the contract's inclusive or exclusive answer says.
func testBoundsAreCutLikeStoredTimes(t *testing.T, s coding.Store) {
	ctx := context.Background()
	x := T0.Add(time.Hour + 400*time.Nanosecond)
	create(t, s, Sample("s1.a1", "s1"))
	require.NoError(t, s.Close(ctx, "s1.a1", x))
	got, err := s.Closed(ctx, x, 10)
	require.NoError(t, err)
	assert.Len(t, got, 1, "a workspace closed at X is closed before X")

	w := SampleWait("w1", "s1.a1", "s1")
	w.Deadline = x
	addWait(t, s, w)
	due, err := s.DueWaits(ctx, x)
	require.NoError(t, err)
	assert.Equal(t, []string{"w1"}, waitIDs(due), "a deadline at X is due at X")
}
