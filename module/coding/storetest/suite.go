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
	"strings"
	"sync"
	"sync/atomic"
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
		"CreateRoundTrips":                  testCreate,
		"CreateIdempotent":                  testCreateIdempotent,
		"List":                              testList,
		"Materialize":                       testMaterialize,
		"SetHead":                           testSetHead,
		"SetLeftOut":                        testSetLeftOut,
		"Close":                             testClose,
		"Prune":                             testPrune,
		"Closed":                            testClosed,
		"Held":                              testHeld,
		"DeleteSession":                     testDeleteSession,
		"SessionSweep":                      testSessionSweep,
		"Delete":                            testDelete,
		"NotFound":                          testNotFound,
		"Cancelled":                         testCancelled,
		"Concurrent":                        testConcurrent,
		"Approvals":                         testApprovals,
		"ApprovalsGoWithRows":               testApprovalsDeleteSession,
		"EnvironmentFirstWriterWins":        testEnvironment,
		"EnvironmentRace":                   testEnvironmentRace,
		"EnvironmentCancelled":              testEnvironmentCancelled,
		"WaitAddRoundTrips":                 testWaitAdd,
		"WaitAddIdempotent":                 testWaitAddIdempotent,
		"WaitListOrder":                     testWaitListOrder,
		"WaitRemove":                        testWaitRemove,
		"WaitDue":                           testWaitDue,
		"WaitDeleteActor":                   testWaitDeleteActor,
		"WaitsGoWithRows":                   testWaitDeleteSession,
		"WaitConcurrent":                    testWaitConcurrent,
		"WaitEmptyIsNotError":               testWaitEmpty,
		"ApprovalsAndWaitsCancelled":        testApprovalsAndWaitsCancelled,
		"InstantsReadBackToTheMicrosecond":  testInstantsReadBackToTheMicrosecond,
		"BoundsAreCutLikeStoredTimes":       testBoundsAreCutLikeStoredTimes,
		"HostRoundTrips":                    testHostRoundTrips,
		"HostIsLocalWhenEmpty":              testHostIsLocalWhenEmpty,
		"HostSetHost":                       testHostSetHost,
		"HostSetHostRefusals":               testHostSetHostRefusals,
		"HostSetHostConcurrent":             testHostSetHostConcurrent,
		"HostOtherWritesKeepPlacement":      testHostOtherWritesKeepPlacement,
		"HostAttend":                        testHostAttend,
		"HostAttendRefusals":                testHostAttendRefusals,
		"HostAttendConcurrent":              testHostAttendConcurrent,
		"HostRelease":                       testHostRelease,
		"Hosts":                             testHosts,
		"HostsLimitAndOrder":                testHostsLimitAndOrder,
		"HostGoesWithRows":                  testHostGoesWithRows,
		"HostTimesReadBackToTheMicrosecond": testHostTimesReadBackToTheMicrosecond,
		"HostSameStateRace":                 testHostSameStateRace,
		"HostVersion":                       testHostVersion,
		"HostOnAClosedWorkspace":            testHostOnAClosedWorkspace,
		"HostsSkipLeasedRows":               testHostsSkipLeasedRows,
		"HostsDueByNextAt":                  testHostsDueByNextAt,
		"HostAttendCallerErrors":            testHostAttendCallerErrors,
		"HostReleaseThenOtherAttends":       testHostReleaseThenOtherAttends,
		"HostCancelled":                     testHostCancelled,
		"DeleteReturnsTheRow":               testDeleteReturnsTheRow,
		"CallRecordFirstWriterWins":         testCallRecord,
		"CallRecordConcurrent":              testCallRecordConcurrent,
		"OwedDestroys":                      testOwedDestroys,
		"OwedDestroysSurviveTheRow":         testOwedDestroysSurviveTheRow,
		"HostSaveFacts":                     testHostSaveFacts,
		"CallsAreForgotten":                 testCallsForgotten,
		"CallsGoWithRows":                   testCallsGoWithRows,
		"CallsCancelled":                    testCallsCancelled,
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
	_, _, err := s.Delete(ctx, "s1.a")
	require.NoError(t, err)
	_, err = s.Get(ctx, "s1.a")
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceNotFound), "%v", err)
	waits, err := s.ListWaits(ctx, "s1.a")
	require.NoError(t, err)
	assert.Empty(t, waits, "its waits go with it")
	get(t, s, "s1.b")
	waits, err = s.ListWaits(ctx, "s1.b")
	require.NoError(t, err)
	assert.Len(t, waits, 1)
	_, _, err = s.Delete(ctx, "s1.a")
	require.NoError(t, err, "a delete made again")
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
	_, _, err = s.SetHost(ctx, "nope", 0, coding.HostPlacement{State: coding.HostOpen})
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceNotFound), "%v", err)
	_, err = s.Attend(ctx, "nope", "node-1", T0, T0.Add(time.Minute))
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceNotFound), "%v", err)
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
	_, err = s.Hosts(ctx, []coding.HostState{coding.HostOpen}, "node-1", T0, 0)
	unavailable(t, "Hosts", err)
	_, _, err = s.SetHost(ctx, "s1.a", 0, coding.HostPlacement{State: coding.HostOpen})
	unavailable(t, "SetHost", err)
	_, err = s.Attend(ctx, "s1.a", "node-1", T0, T0.Add(time.Minute))
	unavailable(t, "Attend", err)
	unavailable(t, "Release", s.Release(ctx, "s1.a", "node-1"))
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
		env, err := s.Environment(ctx, "env-up", T0)
		require.NoError(t, err)
		down()
		_, err = s.Environment(ctx, "env-down", T0)
		unavailable(t, "Environment", err)
		_ = env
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
		_, _, err = s.Delete(ctx, "s1.a")
		unavailable(t, "Delete", err)
		_, err = s.DeleteSession(ctx, "s1")
		unavailable(t, "DeleteSession", err)
		_, err = s.SessionsAfter(ctx, coding.WorkspaceSessions, "", 10)
		unavailable(t, "SessionsAfter", err)
		_, err = s.SessionRows(ctx, "s1")
		unavailable(t, "SessionRows", err)
		_, _, err = s.SetHost(ctx, "s1.a", 0, coding.HostPlacement{State: coding.HostOpen})
		unavailable(t, "SetHost", err)
		_, err = s.Hosts(ctx, []coding.HostState{coding.HostOpen}, "node-1", T0, 0)
		unavailable(t, "Hosts", err)
		_, err = s.Attend(ctx, "s1.a", "node-1", T0, T0.Add(time.Minute))
		unavailable(t, "Attend", err)
		unavailable(t, "Release", s.Release(ctx, "s1.a", "node-1"))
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

// ---- the host's placement ------------------------------------------------------------------

// Remote is a remote row for actor in session: its host provisioning, the
// handle not yet known.
func Remote(actor, session string) coding.Workspace {
	return coding.Workspace{
		Actor: actor, Session: session, App: "fixer", Partition: "acme", Name: "repo",
		Alias: "app", Remote: "file:///srv/app.git", Branch: "arbor/s1/repo",
		State: coding.StateOpen, Policy: json.RawMessage(`{}`), OpenedAt: T0,
		Host: coding.HostPlacement{
			Backend: "docker", State: coding.HostProvisioning, Generation: 1,
			Deadline: T0.Add(10 * time.Minute), CreatedAt: T0,
		},
	}
}

// setHost is SetHost of the row's host as it reads now, changed by fn.
func setHost(t *testing.T, s coding.Store, actor string, fn func(h *coding.HostPlacement)) (coding.Workspace, bool) {
	t.Helper()
	h := get(t, s, actor).Host
	v := h.Version
	fn(&h)
	w, swapped, err := s.SetHost(context.Background(), actor, v, h)
	require.NoError(t, err)
	return w, swapped
}

func hostActors(t *testing.T, s coding.Store, states []coding.HostState, node string, now time.Time, limit int) []string {
	t.Helper()
	ws, err := s.Hosts(context.Background(), states, node, now, limit)
	require.NoError(t, err)
	ids := []string{}
	for _, w := range ws {
		ids = append(ids, w.Actor)
	}
	return ids
}

func testHostRoundTrips(t *testing.T, s coding.Store) {
	w := Remote("s1.r", "s1")
	w.Host = coding.HostPlacement{
		Backend: "docker", ID: "ctr-1", Endpoint: "http://10.0.0.7:9000/mcp", State: coding.HostOpen, Generation: 3, Version: 7,
		Reason: "restored", Deadline: T0.Add(time.Minute), NextAt: T0.Add(2 * time.Minute), ReadyShown: true,
		CreatedAt: T0.Add(-time.Hour), ActiveAt: T0.Add(time.Second), StateAt: T0.Add(2 * time.Second),
		TokenSHA256: "ab12cd34", AttendNode: "node-2", AttendUntil: T0.Add(30 * time.Second), SavedAt: T0.Add(5 * time.Minute),
		SaveFailures: 3, SaveCause: "the remote moved", EndsBy: T0.Add(8 * time.Hour),
	}
	assert.Equal(t, w, create(t, s, w))
	assert.Equal(t, w, get(t, s, "s1.r"), "every host field round-trips")
	assert.True(t, w.Host.Remote())
}

func testHostIsLocalWhenEmpty(t *testing.T, s coding.Store) {
	ctx := context.Background()
	local := create(t, s, Sample("s1.l", "s1"))
	assert.Equal(t, coding.HostPlacement{}, local.Host)
	assert.False(t, get(t, s, "s1.l").Host.Remote(), "a row made without a host is local")
	create(t, s, Remote("s1.r", "s1"))
	held, err := s.Held(ctx, "node-1")
	require.NoError(t, err)
	require.Len(t, held, 1)
	assert.Equal(t, "s1.l", held[0].Actor, "a remote row is no node's tree")
	assert.Equal(t, []string{"s1.r"}, hostActors(t, s, []coding.HostState{coding.HostProvisioning, coding.HostOpen, coding.HostLost}, "node-1", T0.Add(24*time.Hour), 0),
		"only the remote row is a host")
}

func testHostSetHost(t *testing.T, s coding.Store) {
	create(t, s, Remote("s1.r", "s1"))
	// the lease is another call's: it is kept across a change of the host
	held, err := s.Attend(context.Background(), "s1.r", "node-1", T0, T0.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, held)

	got, swapped := setHost(t, s, "s1.r", func(h *coding.HostPlacement) {
		h.ID, h.Endpoint, h.Deadline, h.NextAt = "ctr-1", "http://10.0.0.7:9000/mcp", T0.Add(9*time.Minute), T0.Add(time.Second)
		h.TokenSHA256, h.StateAt = "ab12", T0
	})
	assert.True(t, swapped)
	assert.Equal(t, 1, got.Host.Version, "a change adds one to the version")
	assert.Equal(t, coding.HostProvisioning, got.Host.State, "a change that keeps the state swaps")
	assert.Equal(t, "ctr-1", got.Host.ID)
	assert.Equal(t, "ab12", got.Host.TokenSHA256)
	assert.Equal(t, T0.Add(time.Second), got.Host.NextAt)
	assert.Equal(t, "node-1", got.Host.AttendNode, "the lease is kept")
	assert.Equal(t, T0.Add(time.Minute), got.Host.AttendUntil)
	assert.Equal(t, got, get(t, s, "s1.r"))

	got, swapped = setHost(t, s, "s1.r", func(h *coding.HostPlacement) {
		h.State, h.Deadline, h.ReadyShown = coding.HostOpen, time.Time{}, false
	})
	assert.True(t, swapped)
	assert.Equal(t, coding.HostOpen, got.Host.State)
	assert.Equal(t, 2, got.Host.Version)
	assert.True(t, got.Host.Deadline.IsZero(), "a zero deadline is none")
	assert.Equal(t, "node-1", got.Host.AttendNode)

	// the row's other columns are not the host's to change
	other := Remote("s1.r", "s1")
	assert.Equal(t, other.Branch, got.Branch)
	assert.Equal(t, other.OpenedAt, got.OpenedAt)

	// a rebuild after a loss is the next generation
	got, swapped = setHost(t, s, "s1.r", func(h *coding.HostPlacement) { h.State, h.Generation = coding.HostLost, 2 })
	assert.True(t, swapped)
	assert.Equal(t, 2, got.Host.Generation)
}

func testHostSetHostRefusals(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Remote("s1.r", "s1"))
	before := get(t, s, "s1.r")

	// a stale version and a future one lose, and read the row as it is
	for _, v := range []int{-1, 1, 5} {
		got, swapped, err := s.SetHost(ctx, "s1.r", v, coding.HostPlacement{State: coding.HostLost, Generation: 2, Reason: "nope"})
		require.NoError(t, err, "version %d", v)
		assert.False(t, swapped, "version %d", v)
		assert.Equal(t, before, got, "version %d: the row as it is, unchanged", v)
		assert.Equal(t, before, get(t, s, "s1.r"), "version %d", v)
	}

	// a state that is no host state, a generation that goes down: requests the caller fixes
	for _, bad := range []coding.HostState{"", "ready", "OPEN"} {
		_, _, err := s.SetHost(ctx, "s1.r", 0, coding.HostPlacement{State: bad, Generation: 1})
		assert.True(t, domain.HasCode(err, "req.invalid"), "to %q: %v", bad, err)
	}
	_, _, err := s.SetHost(ctx, "s1.r", 0, coding.HostPlacement{State: coding.HostLost, Generation: 0})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a generation below the row's: %v", err)
	assert.Equal(t, before, get(t, s, "s1.r"))

	// a local row has no host to change: its host is made with its row
	create(t, s, Sample("s1.l", "s1"))
	_, _, err = s.SetHost(ctx, "s1.l", 0, coding.HostPlacement{State: coding.HostOpen})
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceState), "%v", err)
	assert.False(t, get(t, s, "s1.l").Host.Remote())

	// a closed host is final
	_, swapped := setHost(t, s, "s1.r", func(h *coding.HostPlacement) { h.State = coding.HostClosed })
	require.True(t, swapped)
	closed := get(t, s, "s1.r")
	_, _, err = s.SetHost(ctx, "s1.r", closed.Host.Version, coding.HostPlacement{State: coding.HostOpen, Generation: 1})
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceState), "%v", err)
	assert.Equal(t, closed, get(t, s, "s1.r"))
}

// Eight nodes read the same host and each moves it to a host of its own,
// to the state it is in or to another: one swaps, on the version alone.
func testHostSetHostConcurrent(t *testing.T, s coding.Store) {
	for _, state := range []coding.HostState{coding.HostProvisioning, coding.HostOpen} {
		actor := "s1.r-" + string(state)
		create(t, s, Remote(actor, "s1"))
		race(t, s, actor, state)
	}
}

// testHostSameStateRace is the race that keeps the state: two nodes both
// read provisioning with no handle and each provisioned a host.
func testHostSameStateRace(t *testing.T, s coding.Store) {
	create(t, s, Remote("s1.r", "s1"))
	race(t, s, "s1.r", coding.HostProvisioning)
	got := get(t, s, "s1.r")
	assert.Equal(t, coding.HostProvisioning, got.Host.State)
	assert.Equal(t, 1, got.Host.Version, "one change was made")

	// and the flip of a flag in a state that stays
	_, swapped := setHost(t, s, "s1.r", func(h *coding.HostPlacement) { h.State = coding.HostOpen })
	require.True(t, swapped)
	race(t, s, "s1.r", coding.HostOpen)
}

func race(t *testing.T, s coding.Store, actor string, to coding.HostState) {
	t.Helper()
	ctx := context.Background()
	read := get(t, s, actor).Host
	var wg sync.WaitGroup
	swapped := make([]bool, 8)
	errs := make([]error, 8)
	for i := range swapped {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := read
			h.ID, h.State, h.ReadyShown = fmt.Sprintf("ctr-%d", i), to, i%2 == 0
			_, swapped[i], errs[i] = s.SetHost(ctx, actor, read.Version, h)
		}()
	}
	wg.Wait()
	won, winner := 0, -1
	for i := range swapped {
		require.NoError(t, errs[i])
		if swapped[i] {
			won++
			winner = i
		}
	}
	assert.Equal(t, 1, won, "of eight nodes making a change from one version one swaps (%s)", to)
	got := get(t, s, actor).Host
	assert.Equal(t, fmt.Sprintf("ctr-%d", winner), got.ID, "the winner's host stands")
	assert.Equal(t, read.Version+1, got.Version)
}

func testHostVersion(t *testing.T, s coding.Store) {
	create(t, s, Remote("s1.r", "s1"))
	for i := 1; i <= 3; i++ {
		got, swapped := setHost(t, s, "s1.r", func(h *coding.HostPlacement) { h.Reason = fmt.Sprint("r", i) })
		require.True(t, swapped)
		assert.Equal(t, i, got.Host.Version)
	}
	// the lease and the other writes do not count as changes of the host
	_, err := s.Attend(context.Background(), "s1.r", "node-1", T0, T0.Add(time.Minute))
	require.NoError(t, err)
	require.NoError(t, s.SetHead(context.Background(), "s1.r", "2222"))
	assert.Equal(t, 3, get(t, s, "s1.r").Host.Version)
}

// The row's other writes (the head, the left-out fact, the close, the
// prune) leave the placement as it is.
func testHostOtherWritesKeepPlacement(t *testing.T, s coding.Store) {
	ctx := context.Background()
	w := Remote("s1.r", "s1")
	w.Host = coding.HostPlacement{Backend: "docker", ID: "ctr-1", Endpoint: "http://h", State: coding.HostOpen, Generation: 2, Version: 4, SavedAt: T0, TokenSHA256: "ab"}
	create(t, s, w)
	held, err := s.Attend(ctx, "s1.r", "node-1", T0, T0.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, held)
	want := get(t, s, "s1.r").Host

	require.NoError(t, s.SetHead(ctx, "s1.r", "2222"))
	require.NoError(t, s.SetLeftOut(ctx, "s1.r", coding.LeftOut{Total: 1, Names: []string{"a"}}))
	assert.Equal(t, want, get(t, s, "s1.r").Host)
	require.NoError(t, s.Close(ctx, "s1.r", T0.Add(time.Hour)))
	assert.Equal(t, want, get(t, s, "s1.r").Host)
	require.NoError(t, s.Prune(ctx, "s1.r"))
	assert.Equal(t, want, get(t, s, "s1.r").Host)
	_, _, err = s.Create(ctx, Remote("s1.r", "s1"))
	require.NoError(t, err)
	assert.Equal(t, want, get(t, s, "s1.r").Host, "a repeated open keeps the stored placement")
}

// A closed or pruned workspace's host may still be changed and attended:
// the close stops it, the prune and the sweep destroy it.
func testHostOnAClosedWorkspace(t *testing.T, s coding.Store) {
	ctx := context.Background()
	w := Remote("s1.r", "s1")
	w.Host.State = coding.HostOpen
	create(t, s, w)
	require.NoError(t, s.Close(ctx, "s1.r", T0.Add(time.Hour)))
	got, swapped := setHost(t, s, "s1.r", func(h *coding.HostPlacement) { h.State = coding.HostStopped })
	assert.True(t, swapped)
	assert.Equal(t, coding.StateClosed, got.State)
	held, err := s.Attend(ctx, "s1.r", "node-1", T0, T0.Add(time.Minute))
	require.NoError(t, err)
	assert.True(t, held)
	require.NoError(t, s.Prune(ctx, "s1.r"))
	_, swapped = setHost(t, s, "s1.r", func(h *coding.HostPlacement) { h.State = coding.HostClosed })
	assert.True(t, swapped)
	held, err = s.Attend(ctx, "s1.r", "node-1", T0, T0.Add(time.Minute))
	require.NoError(t, err)
	assert.True(t, held)
}

func testHostAttend(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Remote("s1.r", "s1"))
	attend := func(node string, now time.Time, d time.Duration) bool {
		t.Helper()
		held, err := s.Attend(ctx, "s1.r", node, now, now.Add(d))
		require.NoError(t, err)
		return held
	}
	assert.True(t, attend("node-1", T0, 30*time.Second), "a free lease is taken")
	h := get(t, s, "s1.r").Host
	assert.Equal(t, "node-1", h.AttendNode)
	assert.Equal(t, T0.Add(30*time.Second), h.AttendUntil)

	assert.False(t, attend("node-2", T0.Add(10*time.Second), 30*time.Second), "another node's live lease is not taken")
	assert.Equal(t, "node-1", get(t, s, "s1.r").Host.AttendNode)
	assert.True(t, attend("node-1", T0.Add(10*time.Second), 30*time.Second), "the holder renews")
	assert.Equal(t, T0.Add(40*time.Second), get(t, s, "s1.r").Host.AttendUntil)

	assert.False(t, attend("node-2", T0.Add(40*time.Second-time.Microsecond), time.Minute), "a lease holds to its last instant")
	assert.True(t, attend("node-2", T0.Add(40*time.Second), time.Minute), "an expired lease is taken, by the caller's clock")
	h = get(t, s, "s1.r").Host
	assert.Equal(t, "node-2", h.AttendNode)
	assert.Equal(t, T0.Add(100*time.Second), h.AttendUntil)
	assert.False(t, attend("node-1", T0.Add(41*time.Second), time.Minute), "the old holder lost it")
	// the expiry is the clock the caller hands in, whatever time the store runs on
	assert.True(t, attend("node-1", T0.Add(1000*time.Hour), time.Minute), "a caller whose clock is past the lease takes it")
}

func testHostAttendRefusals(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Sample("s1.l", "s1"))
	_, err := s.Attend(ctx, "s1.l", "node-1", T0, T0.Add(time.Minute))
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceState), "a local row has no host to attend: %v", err)
	assert.Empty(t, get(t, s, "s1.l").Host.AttendNode)
}

func testHostAttendCallerErrors(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Remote("s1.r", "s1"))
	held, err := s.Attend(ctx, "s1.r", "", T0, T0.Add(time.Minute))
	assert.True(t, domain.HasCode(err, "req.invalid"), "an empty node: %v", err)
	assert.False(t, held)
	for _, until := range []time.Time{T0, T0.Add(-time.Second)} {
		held, err = s.Attend(ctx, "s1.r", "node-1", T0, until)
		assert.True(t, domain.HasCode(err, "req.invalid"), "a lease not after now (%v): %v", until, err)
		assert.False(t, held)
	}
	assert.Empty(t, get(t, s, "s1.r").Host.AttendNode, "nothing was kept")
}

func testHostAttendConcurrent(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Remote("s1.r", "s1"))
	var wg sync.WaitGroup
	held := make([]bool, 8)
	errs := make([]error, 8)
	for i := range held {
		wg.Add(1)
		go func() {
			defer wg.Done()
			held[i], errs[i] = s.Attend(ctx, "s1.r", fmt.Sprintf("node-%d", i), T0, T0.Add(time.Minute))
		}()
	}
	wg.Wait()
	won, winner := 0, -1
	for i := range held {
		require.NoError(t, errs[i])
		if held[i] {
			won++
			winner = i
		}
	}
	assert.Equal(t, 1, won, "of eight nodes one holds the lease")
	assert.Equal(t, fmt.Sprintf("node-%d", winner), get(t, s, "s1.r").Host.AttendNode)
}

func testHostRelease(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Remote("s1.r", "s1"))
	held, err := s.Attend(ctx, "s1.r", "node-1", T0, T0.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, held)

	require.NoError(t, s.Release(ctx, "s1.r", "node-2"))
	assert.Equal(t, "node-1", get(t, s, "s1.r").Host.AttendNode, "another node's release changes nothing")
	require.NoError(t, s.Release(ctx, "s1.r", "node-1"))
	h := get(t, s, "s1.r").Host
	assert.Empty(t, h.AttendNode)
	assert.True(t, h.AttendUntil.IsZero())

	require.NoError(t, s.Release(ctx, "s1.r", "node-1"), "releasing a lease not held is no error")
	require.NoError(t, s.Release(ctx, "s1.r", ""), "an empty node releases nothing")
	require.NoError(t, s.Release(ctx, "nope", "node-1"), "releasing a missing row is no error")
	create(t, s, Sample("s1.l", "s1"))
	require.NoError(t, s.Release(ctx, "s1.l", "node-1"), "releasing a local row is no error")
}

func testHostReleaseThenOtherAttends(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Remote("s1.r", "s1"))
	held, err := s.Attend(ctx, "s1.r", "node-1", T0, T0.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, held)
	held, err = s.Attend(ctx, "s1.r", "node-2", T0, T0.Add(time.Minute))
	require.NoError(t, err)
	assert.False(t, held)
	require.NoError(t, s.Release(ctx, "s1.r", "node-1"))
	held, err = s.Attend(ctx, "s1.r", "node-2", T0, T0.Add(time.Minute))
	require.NoError(t, err)
	assert.True(t, held, "a released lease is free at the same instant")
	assert.Equal(t, "node-2", get(t, s, "s1.r").Host.AttendNode)
}

func testHosts(t *testing.T, s coding.Store) {
	create(t, s, Sample("s1.local", "s1"))
	at := func(actor string, state coding.HostState, next time.Time) {
		w := Remote(actor, "s1")
		w.Host.State, w.Host.NextAt = state, next
		create(t, s, w)
	}
	at("s1.prov-soon", coding.HostProvisioning, T0.Add(time.Minute))
	at("s1.prov-late", coding.HostProvisioning, T0.Add(time.Hour))
	at("s1.open-none", coding.HostOpen, time.Time{})
	at("s1.lost", coding.HostLost, T0)
	at("s1.stopped", coding.HostStopped, time.Time{})

	prov := []coding.HostState{coding.HostProvisioning}
	assert.Equal(t, []string{"s1.prov-soon"}, hostActors(t, s, prov, "n", T0.Add(time.Minute), 0), "a row due at the bound is due")
	assert.Empty(t, hostActors(t, s, prov, "n", T0.Add(time.Minute-time.Microsecond), 0))
	assert.Equal(t, []string{"s1.prov-soon", "s1.prov-late"}, hostActors(t, s, prov, "n", T0.Add(2*time.Hour), 0))
	assert.Equal(t, []string{"s1.open-none"}, hostActors(t, s, []coding.HostState{coding.HostOpen}, "n", T0, 0), "a row with no time is due")
	assert.Equal(t, []string{"s1.open-none", "s1.lost", "s1.prov-soon"},
		hostActors(t, s, []coding.HostState{coding.HostProvisioning, coding.HostOpen, coding.HostLost}, "n", T0.Add(time.Minute), 0),
		"several states, the rows with no time first")
	assert.Empty(t, hostActors(t, s, nil, "n", T0.Add(24*time.Hour), 0), "no state asks for nothing")
	assert.Empty(t, hostActors(t, s, []coding.HostState{coding.HostClosed}, "n", T0.Add(24*time.Hour), 0))
	assert.Empty(t, hostActors(t, s, []coding.HostState{""}, "n", T0.Add(24*time.Hour), 0), "the local state is no host's")
}

// The sweep sees a provisioning host before its deadline: a row is due by
// when it next needs a look, not by the bound that fails it.
func testHostsDueByNextAt(t *testing.T, s coding.Store) {
	w := Remote("s1.r", "s1")
	w.Host.Deadline, w.Host.NextAt = T0.Add(time.Hour), T0.Add(5*time.Second)
	create(t, s, w)
	prov := []coding.HostState{coding.HostProvisioning}
	assert.Empty(t, hostActors(t, s, prov, "n", T0.Add(4*time.Second), 0))
	assert.Equal(t, []string{"s1.r"}, hostActors(t, s, prov, "n", T0.Add(5*time.Second), 0), "due long before its deadline")
}

func testHostsLimitAndOrder(t *testing.T, s coding.Store) {
	for _, c := range []struct {
		actor string
		next  time.Duration
	}{{"s1.c", 0}, {"s1.b", 0}, {"s1.a", time.Minute}, {"s1.d", 0}} {
		w := Remote(c.actor, "s1")
		w.Host.NextAt = T0.Add(c.next)
		create(t, s, w)
	}
	prov := []coding.HostState{coding.HostProvisioning}
	later := T0.Add(time.Hour)
	assert.Equal(t, []string{"s1.b", "s1.c", "s1.d", "s1.a"}, hostActors(t, s, prov, "n", later, 0), "by time then actor")
	assert.Equal(t, []string{"s1.b", "s1.c"}, hostActors(t, s, prov, "n", later, 2))
	assert.Equal(t, []string{"s1.b", "s1.c", "s1.d", "s1.a"}, hostActors(t, s, prov, "n", later, 10))
}

// A row under another node's live lease is not the asking node's to take,
// so a limit is filled by the rows it can: its own, free ones and expired.
func testHostsSkipLeasedRows(t *testing.T, s coding.Store) {
	ctx := context.Background()
	for _, a := range []string{"s1.a", "s1.b", "s1.c", "s1.d", "s1.e"} {
		create(t, s, Remote(a, "s1"))
	}
	lease := func(actor, node string, d time.Duration) {
		held, err := s.Attend(ctx, actor, node, T0, T0.Add(d))
		require.NoError(t, err)
		require.True(t, held)
	}
	lease("s1.a", "node-2", time.Minute) // live, another node's
	lease("s1.b", "node-2", time.Minute)
	lease("s1.c", "node-1", time.Minute) // live, the asker's own
	lease("s1.d", "node-2", time.Second) // expired by the asking time
	prov := []coding.HostState{coding.HostProvisioning}
	now := T0.Add(10 * time.Second)
	assert.Equal(t, []string{"s1.c", "s1.d"}, hostActors(t, s, prov, "node-1", now, 2),
		"the limit is filled by rows node-1 can take, not by node-2's")
	assert.Equal(t, []string{"s1.c", "s1.d", "s1.e"}, hostActors(t, s, prov, "node-1", now, 0))
	assert.Equal(t, []string{"s1.a", "s1.b", "s1.d", "s1.e"}, hostActors(t, s, prov, "node-2", now, 0))
	assert.Equal(t, []string{"s1.a", "s1.b", "s1.c", "s1.d", "s1.e"}, hostActors(t, s, prov, "node-1", T0.Add(2*time.Minute), 0), "every lease has expired")
}

func testHostGoesWithRows(t *testing.T, s coding.Store) {
	ctx := context.Background()
	a := Remote("s1.a", "s1")
	a.Host.ID = "ctr-a"
	create(t, s, a)
	b := Remote("s1.b", "s1")
	b.Host.ID = "ctr-b"
	create(t, s, b)
	create(t, s, Remote("s2.a", "s2"))

	gone, err := s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	require.Len(t, gone, 2)
	assert.Equal(t, "ctr-a", gone[0].Host.ID, "a deleted session returns each host's handle, so the host can be destroyed")
	assert.Equal(t, "ctr-b", gone[1].Host.ID)
	assert.Equal(t, []string{"s2.a"}, hostActors(t, s, []coding.HostState{coding.HostProvisioning}, "n", T0.Add(time.Hour), 0))

	_, found, err := s.Delete(ctx, "s2.a")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Empty(t, hostActors(t, s, []coding.HostState{coding.HostProvisioning}, "n", T0.Add(time.Hour), 0))
	held, err := s.Attend(ctx, "s2.a", "node-1", T0, T0.Add(time.Minute))
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceNotFound), "%v", err)
	assert.False(t, held)
}

func testDeleteReturnsTheRow(t *testing.T, s coding.Store) {
	ctx := context.Background()
	w := Remote("s1.a", "s1")
	w.Host.ID, w.Host.Backend = "ctr-a", "docker"
	want := create(t, s, w)
	got, found, err := s.Delete(ctx, "s1.a")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, want, got, "the row as it was, with its host's handle")
	got, found, err = s.Delete(ctx, "s1.a")
	require.NoError(t, err, "a delete made again")
	assert.False(t, found)
	assert.Equal(t, coding.Workspace{}, got)
}

func testHostTimesReadBackToTheMicrosecond(t *testing.T, s coding.Store) {
	fine := T0.Add(1234*time.Microsecond + 400*time.Nanosecond)
	cut := T0.Add(1234 * time.Microsecond)
	w := Remote("s1.r", "s1")
	w.Host.Deadline, w.Host.SavedAt, w.Host.AttendUntil, w.Host.AttendNode = fine, fine, fine, "node-1"
	w.Host.NextAt, w.Host.CreatedAt, w.Host.ActiveAt, w.Host.StateAt = fine, fine, fine, fine
	create(t, s, w)
	h := get(t, s, "s1.r").Host
	for name, got := range map[string]time.Time{"deadline": h.Deadline, "saved_at": h.SavedAt, "attend_until": h.AttendUntil,
		"next_at": h.NextAt, "created_at": h.CreatedAt, "active_at": h.ActiveAt, "state_at": h.StateAt} {
		assert.Equal(t, cut, got, name)
	}

	// a bound is cut the way a stored time is: a row due at X is due at X
	got, err := s.Hosts(context.Background(), []coding.HostState{coding.HostProvisioning}, "n", fine, 0)
	require.NoError(t, err)
	assert.Len(t, got, 1)
	held, err := s.Attend(context.Background(), "s1.r", "node-2", fine, fine.Add(time.Minute))
	require.NoError(t, err)
	assert.True(t, held, "a lease to X is expired at X uncut")
}

// A done context is unavailable on each call the host's placement added,
// and changes nothing.
func testHostCancelled(t *testing.T, s coding.Store) {
	create(t, s, Remote("s1.r", "s1"))
	before := get(t, s, "s1.r")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := s.SetHost(ctx, "s1.r", 0, coding.HostPlacement{State: coding.HostOpen, Generation: 1})
	unavailable(t, "SetHost", err)
	_, err = s.Hosts(ctx, []coding.HostState{coding.HostProvisioning}, "n", T0.Add(time.Hour), 0)
	unavailable(t, "Hosts", err)
	_, err = s.Attend(ctx, "s1.r", "node-1", T0, T0.Add(time.Minute))
	unavailable(t, "Attend", err)
	unavailable(t, "Release", s.Release(ctx, "s1.r", "node-1"))
	_, _, err = s.Delete(ctx, "s1.r")
	unavailable(t, "Delete", err)
	assert.Equal(t, before, get(t, s, "s1.r"))
}

// The store's environment is made once: the first proposal stands, and every call answers it.
func testEnvironment(t *testing.T, s coding.Store) {
	ctx := context.Background()
	id, err := s.Environment(ctx, "env-1", T0)
	require.NoError(t, err)
	assert.Equal(t, "env-1", id)
	again, err := s.Environment(ctx, "env-2", T0.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, "env-1", again, "a later proposal is ignored")
	// it is no approval, and no workspace
	_, ok, err := s.Approval(ctx, "environment", "id")
	require.NoError(t, err)
	assert.False(t, ok)
	ws, err := s.List(ctx, "environment")
	require.NoError(t, err)
	assert.Empty(t, ws)
}

// Nodes that start together read the same id: one proposal wins, under real goroutines.
func testEnvironmentRace(t *testing.T, s coding.Store) {
	ctx := context.Background()
	const n = 16
	got := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			got[i], errs[i] = s.Environment(ctx, fmt.Sprintf("env-%d", i), T0)
		}()
	}
	close(start)
	wg.Wait()
	for i := range got {
		require.NoError(t, errs[i])
		assert.Equal(t, got[0], got[i], "every node reads the winner's id")
	}
	assert.Contains(t, got[0], "env-")
}

// A done context is unavailable and makes nothing: the first call after it is the one that stands.
func testEnvironmentCancelled(t *testing.T, s coding.Store) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.Environment(ctx, "env-cancelled", T0)
	unavailable(t, "Environment", err)
	id, err := s.Environment(context.Background(), "env-after", T0)
	require.NoError(t, err)
	assert.Equal(t, "env-after", id, "a cancelled call kept nothing")
}

// ---- the calls sent to a host generation ----------------------------------------------------

func rec(actor, callID string, gen int, holder string, at time.Time) coding.CallRecord {
	return coding.CallRecord{Actor: actor, Session: "s1", CallID: callID, Generation: gen, Holder: holder, At: at, Until: at.Add(3 * time.Minute)}
}

func testCallRecord(t *testing.T, s coding.Store) {
	ctx := context.Background()
	kept, mine, err := s.RecordCall(ctx, rec("s1.a", "c1", 2, "n1", T0))
	require.NoError(t, err)
	assert.True(t, mine)
	assert.Equal(t, 2, kept.Generation, "the first writer's generation")

	kept, mine, err = s.RecordCall(ctx, rec("s1.a", "c1", 5, "n1", T0.Add(time.Second)))
	require.NoError(t, err)
	assert.False(t, mine, "another generation is never sent")
	assert.Equal(t, 2, kept.Generation, "a repeat reads what was kept, whatever generation it names")

	kept, mine, err = s.RecordCall(ctx, rec("s1.a", "c1", 2, "n2", T0.Add(time.Second)))
	require.NoError(t, err)
	assert.False(t, mine, "the same call, the same generation, held by another node within its lease")
	assert.Equal(t, "n1", kept.Holder)

	kept, mine, err = s.RecordCall(ctx, rec("s1.a", "c1", 2, "n1", T0.Add(2*time.Second)))
	require.NoError(t, err)
	assert.True(t, mine, "the holder's own repeat (a step retried on the same node)")

	kept, mine, err = s.RecordCall(ctx, rec("s1.a", "c1", 2, "n2", T0.Add(10*time.Minute)))
	require.NoError(t, err)
	assert.True(t, mine, "the lease is out: the holder died, and another takes over")
	assert.Equal(t, "n2", kept.Holder)

	require.NoError(t, s.EndCall(ctx, "s1.a", "c1", "n1", ""), "a hold that is not the caller's is left")
	_, mine, _ = s.RecordCall(ctx, rec("s1.a", "c1", 2, "n1", T0.Add(10*time.Minute+time.Second)))
	assert.False(t, mine, "n2 still holds it")
	require.NoError(t, s.EndCall(ctx, "s1.a", "c1", "n2", coding.CallAnswered))
	kept, mine, _ = s.RecordCall(ctx, rec("s1.a", "c1", 2, "n1", T0.Add(10*time.Minute+2*time.Second)))
	assert.True(t, mine, "let go: the next repeat is the next holder's")
	assert.Equal(t, coding.CallAnswered, kept.Outcome, "what the last send came to is kept")
	assert.Equal(t, 4, kept.Attempts, "the sends are counted: a repeat is told from the first")
	assert.Equal(t, 1, func() int {
		k, _, _ := s.RecordCall(ctx, rec("s1.a", "fresh", 2, "n1", T0))
		return k.Attempts
	}(), "the first send is the first")

	_, mine, _ = s.RecordCall(ctx, rec("s1.a", "c2", 5, "n1", T0))
	assert.True(t, mine, "another call of the actor")

	// a send the host refused did nothing: its repeat is a fresh start, at any generation
	_, _, _ = s.RecordCall(ctx, rec("s1.a", "c-refused", 1, "n1", T0))
	require.NoError(t, s.EndCall(ctx, "s1.a", "c-refused", "n1", coding.CallRefused))
	kept, mine, err = s.RecordCall(ctx, rec("s1.a", "c-refused", 3, "n2", T0.Add(time.Second)))
	require.NoError(t, err)
	assert.True(t, mine)
	assert.Equal(t, 3, kept.Generation, "the refused call is sent to the host there is now")
	_, mine, _ = s.RecordCall(ctx, rec("s1.a", "c-refused", 1, "n3", T0.Add(2*time.Second)))
	assert.False(t, mine, "and the first generation is no longer its own")
	_, mine, _ = s.RecordCall(ctx, rec("s1.b", "c1", 7, "n1", T0))
	assert.True(t, mine, "the same call id of another actor is another call")
}

func testCallRecordConcurrent(t *testing.T, s coding.Store) {
	ctx := context.Background()
	var wg sync.WaitGroup
	var winners atomic.Int32
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, mine, err := s.RecordCall(ctx, rec("s1.a", "race", 1, fmt.Sprintf("n%d", i), T0))
			if err == nil && mine {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()
	assert.EqualValues(t, 1, winners.Load(), "of nodes handed the same call at once, one sends")
}

func testCallsForgotten(t *testing.T, s coding.Store) {
	ctx := context.Background()
	for i, at := range []time.Duration{0, time.Hour, 2 * time.Hour} {
		_, _, err := s.RecordCall(ctx, rec("s1.a", fmt.Sprintf("c%d", i), 1, "n1", T0.Add(at)))
		require.NoError(t, err)
	}
	n, err := s.ForgetCalls(ctx, T0.Add(90*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 2, n, "the two made before the bound")
	kept, _, err := s.RecordCall(ctx, rec("s1.a", "c0", 9, "n1", T0.Add(3*time.Hour)))
	require.NoError(t, err)
	assert.Equal(t, 9, kept.Generation, "a forgotten call is a new one")
	kept, _, err = s.RecordCall(ctx, rec("s1.a", "c2", 9, "n1", T0.Add(3*time.Hour)))
	require.NoError(t, err)
	assert.Equal(t, 1, kept.Generation, "one made after the bound is kept")
}

func testCallsGoWithRows(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Sample("s1.a", "s1"))
	create(t, s, Sample("s2.a", "s2"))
	for _, c := range [][2]string{{"s1.a", "s1"}, {"s2.a", "s2"}} {
		r := rec(c[0], "c1", 1, "n1", T0)
		r.Session = c[1]
		_, _, err := s.RecordCall(ctx, r)
		require.NoError(t, err)
	}
	_, _, err := s.Delete(ctx, "s1.a")
	require.NoError(t, err)
	kept, _, _ := s.RecordCall(ctx, rec("s1.a", "c1", 4, "n1", T0))
	assert.Equal(t, 4, kept.Generation, "gone with the workspace's row")
	kept, _, _ = s.RecordCall(ctx, rec("s2.a", "c1", 4, "n1", T0))
	assert.Equal(t, 1, kept.Generation, "another workspace's stays")
	_, err = s.DeleteSession(ctx, "s2")
	require.NoError(t, err)
	r := rec("s2.a", "c1", 4, "n1", T0)
	r.Session = "s2"
	kept, _, _ = s.RecordCall(ctx, r)
	assert.Equal(t, 4, kept.Generation, "gone with the session")
}

func testCallsCancelled(t *testing.T, s coding.Store) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := s.RecordCall(ctx, rec("s1.a", "c1", 1, "n1", T0))
	unavailable(t, "RecordCall", err)
	unavailable(t, "EndCall", s.EndCall(ctx, "s1.a", "c1", "n1", ""))
	_, err = s.ForgetCalls(ctx, T0)
	unavailable(t, "ForgetCalls", err)
	unavailable(t, "OweDestroy", s.OweDestroy(ctx, coding.OwedDestroy{Backend: "b", Handle: "h"}))
	_, err = s.DueDestroys(ctx, T0, 0)
	unavailable(t, "DueDestroys", err)
	unavailable(t, "DestroyAttempted", s.DestroyAttempted(ctx, "b", "h", T0, ""))
	unavailable(t, "DestroyDone", s.DestroyDone(ctx, "b", "h"))
	_, err = s.OwedDestroys(ctx)
	unavailable(t, "OwedDestroys", err)
	kept, mine, err := s.RecordCall(context.Background(), rec("s1.a", "c1", 3, "n1", T0))
	require.NoError(t, err)
	assert.True(t, mine)
	assert.Equal(t, 3, kept.Generation, "nothing a done context was handed was kept")
}

// ---- the destroys that are owed ------------------------------------------------------------------------

func owed(handle string, first time.Duration) coding.OwedDestroy {
	return coding.OwedDestroy{Backend: "agentcore", Handle: handle, Actor: "s1.a", Session: "s1", Generation: 2,
		FirstFailure: T0.Add(first), NextAttempt: T0.Add(first), EndsBy: T0.Add(8 * time.Hour), Cause: "the backend would not"}
}

func testOwedDestroys(t *testing.T, s coding.Store) {
	ctx := context.Background()
	require.NoError(t, s.OweDestroy(ctx, owed("h2", time.Minute)))
	require.NoError(t, s.OweDestroy(ctx, owed("h1", 0)))
	again := owed("h1", time.Hour)
	again.Cause = "later"
	require.NoError(t, s.OweDestroy(ctx, again), "a repeat keeps the first")

	all, err := s.OwedDestroys(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, "h1", all[0].Handle)
	assert.Equal(t, "the backend would not", all[0].Cause)
	assert.Equal(t, T0, all[0].FirstFailure)
	assert.Equal(t, T0.Add(8*time.Hour), all[0].EndsBy)
	assert.Equal(t, 2, all[0].Generation)

	due, err := s.DueDestroys(ctx, T0, 0)
	require.NoError(t, err)
	require.Len(t, due, 1, "only the one due")
	assert.Equal(t, "h1", due[0].Handle)
	due, err = s.DueDestroys(ctx, T0.Add(time.Hour), 1)
	require.NoError(t, err)
	require.Len(t, due, 1, "limited, oldest first")
	assert.Equal(t, "h1", due[0].Handle)

	long := strings.Repeat("x", 3*coding.MaxSaveCause)
	require.NoError(t, s.DestroyAttempted(ctx, "agentcore", "h1", T0.Add(10*time.Minute), long))
	all, _ = s.OwedDestroys(ctx)
	assert.Equal(t, 1, all[0].Attempts)
	assert.Equal(t, T0.Add(10*time.Minute), all[0].NextAttempt)
	assert.Len(t, all[0].Cause, coding.MaxSaveCause, "the cause is bounded")
	due, _ = s.DueDestroys(ctx, T0.Add(time.Minute), 0)
	assert.Len(t, due, 1, "h1 is not due until its next attempt; h2 is")
	assert.Equal(t, "h2", due[0].Handle)

	require.NoError(t, s.DestroyDone(ctx, "agentcore", "h1"))
	require.NoError(t, s.DestroyDone(ctx, "agentcore", "h1"), "a repeat is no error")
	all, _ = s.OwedDestroys(ctx)
	require.Len(t, all, 1)
	assert.Equal(t, "h2", all[0].Handle)
}

func testOwedDestroysSurviveTheRow(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Sample("s1.a", "s1"))
	require.NoError(t, s.OweDestroy(ctx, owed("h1", 0)))
	_, _, err := s.Delete(ctx, "s1.a")
	require.NoError(t, err)
	_, err = s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	all, _ := s.OwedDestroys(ctx)
	assert.Len(t, all, 1, "the host is still there to destroy whatever became of the workspace")
}

func testHostSaveFacts(t *testing.T, s coding.Store) {
	w := Remote("s1.r", "s1")
	w.Host.State = coding.HostOpen
	w = create(t, s, w)
	to := w.Host
	to.SaveFailures, to.SaveCause, to.EndsBy = 2, "the remote moved", T0.Add(8*time.Hour)
	got, swapped, err := s.SetHost(context.Background(), "s1.r", w.Host.Version, to)
	require.NoError(t, err)
	require.True(t, swapped)
	assert.Equal(t, 2, got.Host.SaveFailures)
	assert.Equal(t, "the remote moved", got.Host.SaveCause)
	assert.Equal(t, T0.Add(8*time.Hour), got.Host.EndsBy)
	assert.Equal(t, got, get(t, s, "s1.r"))
	to = got.Host
	to.SaveFailures, to.SaveCause, to.EndsBy = 0, "", time.Time{}
	got, _, err = s.SetHost(context.Background(), "s1.r", got.Host.Version, to)
	require.NoError(t, err)
	assert.Zero(t, got.Host.SaveFailures)
	assert.True(t, got.Host.EndsBy.IsZero())
}
