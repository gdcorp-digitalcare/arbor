package coding_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
)

// A changing call is never run twice on account of a host that was replaced (remote_calls.go); a read is
// sent again to whichever host there is.

func (h *hostWorld) shellRuns() int { return count(h.toolsCalled(), "shell") }

// A shell command whose reply was cut (the host died, the answer is not known) is retried by the step
// with the same call id. The host is then recycled, and the retry reaches a host that has no record of
// the call: it is not sent, the agent is told it may or may not have run, and the command ran once.
func TestAShellCommandCutByARecycleIsNotRunAgainOnTheNewHost(t *testing.T) {
	h, m := recycleWorld(t)
	h.d.CutNext("shell")
	r, err := h.callAs(m, "p.w1", "sh1", "shell", map[string]any{"command": "echo ran >> runs.txt"})
	if err == nil {
		require.NotNil(t, r.Error, "the cut reply is a failure the step retries")
	}
	require.Equal(t, 1, h.shellRuns(), "the command was sent once")
	_, rerr := h.callAs(m, "p.w1", "rd1", "read", map[string]any{"path": "work.txt"})
	require.NoError(t, rerr)

	h.toLifetime(m, 14*time.Minute) // the host is saved and recycled
	require.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	h.d.RestartLosingTree()
	w := h.rebuild(m)
	reads := count(h.toolsCalled(), "read")

	r, err = h.callAs(m, "p.w1", "sh1", "shell", map[string]any{"command": "echo ran >> runs.txt"}) // the retry, the same call id
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeCallMayHaveRun, r.Error.Code)
	assert.Contains(t, r.Error.Reason, "may or may not have run")
	assert.Contains(t, r.Error.Reason, "generation 1")
	assert.Contains(t, r.Error.Reason, "this is generation 2")
	assert.Contains(t, r.Error.Reason, "tree is at", "the state of the tree as rebuilt")
	assert.Equal(t, 1, h.shellRuns(), "the command was not sent to the new host")
	runs, rerr2 := os.ReadFile(filepath.Join(h.d.Root(), "runs.txt"))
	require.NoError(t, rerr2, "the first run's file was in the saved branch")
	assert.Equal(t, "ran\n", string(runs), "and it did not run again on the new host")

	// a read is retried transparently, the same call id or not
	r, err = h.callAs(m, "p.w1", "rd1", "read", map[string]any{"path": "work.txt"})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "%+v", r.Error)
	assert.Equal(t, reads+1, count(h.toolsCalled(), "read"), "the read was sent again")

	// a new call is a new call
	r, err = h.callAs(m, "p.w1", "sh2", "shell", map[string]any{"command": "echo ran >> runs.txt"})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "%+v", r.Error)
	assert.Equal(t, 2, h.shellRuns())
	assert.Equal(t, 2, w.Host.Generation)
}

// The same when the host was lost, on a backend that keeps its disk.
func TestAShellCommandCutByALostHostIsNotRunAgainOnTheNewHost(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.d.CutNext("shell")
	r, err := h.callAs(m, "p.w1", "sh1", "shell", map[string]any{"command": "echo ran >> runs.txt"})
	if err == nil {
		require.NotNil(t, r.Error)
	}
	h.lostHost(m)
	h.rebuild(m)
	r, err = h.callAs(m, "p.w1", "sh1", "shell", map[string]any{"command": "echo ran >> runs.txt"})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeCallMayHaveRun, r.Error.Code)
	assert.Equal(t, 1, h.shellRuns(), "the command ran at most once")
}

// On the same host a repeat of a call is the daemon's to answer as the call it answered: no refusal.
func TestARepeatOfAChangingCallOnTheSameHostIsNotRefused(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	for range 2 {
		r, err := h.callAs(m, "p.w1", "w-same", "write", map[string]any{"path": "a.txt", "content": "x\n"})
		require.NoError(t, err)
		assert.Nil(t, r.Error, "%+v", r.Error)
	}
}

// A changing call that has never been sent is recorded for the host it is sent to, and the record is
// the node's, shared: a second node that is handed the same call after the host was replaced refuses it too.
func TestAnotherNodeRefusesTheCallAReplacedHostMayHaveRun(t *testing.T) {
	h, a := recycleWorld(t)
	b := h.nodeTuned("node-b", func(d *coding.Deps) { d.IdleStop = -1 })
	_, err := h.callAs(a, "p.w1", "w-other", "write", map[string]any{"path": "a.txt", "content": "x\n"})
	require.NoError(t, err)
	h.toLifetime(a, 14*time.Minute)
	h.d.RestartLosingTree()
	h.rebuild(a)
	r, err := h.callAs(b, "p.w1", "w-other", "write", map[string]any{"path": "a.txt", "content": "x\n"})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeCallMayHaveRun, r.Error.Code)
}

// A store that cannot keep the record sends nothing: the call fails retryably and is retried.
func TestACallWhoseRecordCannotBeKeptIsNotSent(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	writes := count(h.toolsCalled(), "write")
	h.store.FailNext("record_call", 1)
	r, err := h.callAs(m, "p.w1", "w9", "write", map[string]any{"path": "a.txt", "content": "x\n"})
	if err == nil {
		require.NotNil(t, r.Error)
	}
	assert.Equal(t, writes, count(h.toolsCalled(), "write"), "nothing was sent")
	r, err = h.callAs(m, "p.w1", "w9", "write", map[string]any{"path": "a.txt", "content": "x\n"})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "%+v", r.Error)
}

// ---- a host whose save never succeeds ---------------------------------------------------------------------

// A recycle whose saves keep failing says so on the row (a count and the last cause), in a log line once, in
// the status and in the close's reply: unsaved work sits on a host that ends by a stated time.
func TestAHostWhoseSaveNeverSucceedsSaysSoOnTheRowInTheLogAndInTheStatus(t *testing.T) {
	h, m := recycleWorld(t)
	for range 20 {
		h.d.FailNextSave(daemontest.Refusal{Code: "conflict.git", Reason: "the remote moved", Now: "kept", Next: "merge", Retry: "no"})
	}
	h.toLifetime(m, 15*time.Minute) // the first attempt fails
	row := h.row("p.w1").Host
	assert.Equal(t, 1, row.SaveFailures)
	assert.Contains(t, row.SaveCause, "the remote moved")
	assert.False(t, row.EndsBy.IsZero(), "when the host ends is on the row")
	assert.Empty(t, row.Reason, "the structured facts are fields, not a sentence in the reason")
	assert.Equal(t, 1, strings.Count(h.logs.String(), "holds work that could not be saved"), "logged when it begins")

	h.toLifetime(m, 9*time.Minute) // after the retry: a second failure, the same cause
	assert.Equal(t, 2, h.row("p.w1").Host.SaveFailures)
	assert.Equal(t, 1, strings.Count(h.logs.String(), "holds work that could not be saved"), "not at every try")

	r, err := h.callAs(m, "p.w1", "st1", "status", map[string]any{})
	require.NoError(t, err)
	assert.Contains(t, r.text(t), "Unsaved work sits on this host")
	assert.Contains(t, r.text(t), "ends at ")
}

// The close's reply on a backend that keeps no disk says plainly that unsaved work sits on a host that ends by a
// stated time, and a later status says it too.
func TestTheCloseOfAnUnkeptHostWithUnsavedWorkStatesWhenTheHostEnds(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	h.d.FailNextSave(daemontest.Refusal{Code: "conflict.git", Reason: "the remote moved", Now: "kept", Next: "merge", Retry: "no"})
	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error)
	assert.Regexp(t, `unsaved work sits on its host.*ends at \d{4}-\d\d-\d\dT.*at the latest`, r.text(t))
	assert.Equal(t, 1, h.row("p.w1").Host.SaveFailures, "on the row too")
}

// ---- a destroy that keeps failing ------------------------------------------------------------------------

// flakyDestroy fails every Destroy while it is set.
type flakyDestroy struct {
	provision.Provisioner
	fail  atomic.Bool
	tries atomic.Int32
}

func (f *flakyDestroy) Destroy(ctx context.Context, ref provision.HostRef) error {
	f.tries.Add(1)
	if f.fail.Load() {
		return provision.Unavailable("the backend would not remove the host", nil)
	}
	return f.Provisioner.Destroy(ctx, ref)
}

// A destroy that keeps failing refuses the operation that needs the rebuild readably and retryably, backs off on
// the row, and past its bound the rebuild goes ahead on a new host, the old one left to the orphan sweep and its
// handle never used again.
func TestADestroyThatKeepsFailingIsRefusedReadablyThenLeftToTheOrphanSweep(t *testing.T) {
	ctx := context.Background()
	h := newHostsOf(t, daemontest.Config{})
	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh"}
	h.prov.SetCapabilities(unkeptCaps())
	flaky := &flakyDestroy{Provisioner: h.prov}
	m := h.nodeTuned("node-a", func(d *coding.Deps) {
		d.Provisioners = map[string]provision.Provisioner{provision.MemoryBackend: flaky}
	})
	h.up(m, "p.w1")
	oldRef := h.refOf(h.row("p.w1"))
	flaky.fail.Store(true)
	h.idle(m)
	require.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	require.Equal(t, oldRef.ID, h.row("p.w1").Host.ID, "the destroy is owed")
	require.False(t, h.row("p.w1").Host.Deadline.IsZero(), "its bound begun on the row")
	assert.Contains(t, h.logs.String(), "could not be destroyed")

	code, reason := h.refusal(m, "c1")
	assert.Equal(t, provision.CodeUnavailable, code)
	assert.Contains(t, reason, "previous host could not be removed yet")
	assert.Contains(t, reason, "at the latest")

	// inside the backoff the backend is not asked again
	destroys := flaky.tries.Load()
	code, _ = h.refusal(m, "c2")
	assert.Equal(t, provision.CodeUnavailable, code)
	assert.Equal(t, destroys, flaky.tries.Load(), "no call reached the backend inside the backoff")

	// past the bound the build goes ahead
	h.clock.Advance(31 * time.Minute)
	h.d.RestartLosingTree()
	code, _ = h.refusal(m, "c3")
	assert.Equal(t, coding.CodeHostStarting, code)
	assert.Empty(t, h.row("p.w1").Host.ID, "the old handle is forgotten")
	w := h.rebuild(m)
	newRef := h.refOf(w)
	assert.NotEqual(t, oldRef, newRef)
	assert.Equal(t, provision.StateRunning, h.stateOf(oldRef), "the old host is still there")
	assert.Equal(t, 2, w.Host.Generation)

	// the orphan sweep ends the old one (an earlier generation than the row's), once the backend lets it
	flaky.fail.Store(false)
	require.NoError(t, m.SweepOrphans(ctx))
	h.clock.Advance(coding.DefaultOrphanGrace + time.Minute)
	require.NoError(t, m.SweepOrphans(ctx))
	assert.Equal(t, provision.StateGone, h.stateOf(oldRef))
	assert.Equal(t, provision.StateRunning, h.stateOf(newRef), "the new host is untouched")
}

// ---- calls in flight ---------------------------------------------------------------------------------------

// refusal sends a status and reads how it was refused, as a method's error or as the reply's.
func (h *hostWorld) refusal(m *coding.Module, id string) (code, reason string) {
	h.t.Helper()
	r, err := h.callAs(m, "p.w1", id, "status", map[string]any{})
	if err != nil {
		de := domain.As(err)
		require.NotNil(h.t, de, "%v", err)
		return de.Code, de.Reason
	}
	require.NotNil(h.t, r.Error, "the operation was not refused")
	return r.Error.Code, r.Error.Reason
}

// asyncCall is a call of the actor's method made in the background: its answer on the channel.
func (h *hostWorld) asyncCall(m *coding.Module, id, method string, args any) <-chan error {
	raw, _ := json.Marshal(args)
	done := make(chan error, 1)
	go func() {
		_, err := h.methods(m, "p.w1")[method](context.Background(), module.CallInfo{CallID: id, Session: hostRef, Actor: "p.w1"}, raw)
		done <- err
	}()
	return done
}

// A call that began inside the one-minute write throttle of the activity stamp is still in use of its host:
// a node that relays it counts it exactly, whatever the row's bound says, so a recycle waits for it.
func TestACallBegunInsideTheActivityThrottleKeepsTheHostFromBeingRecycled(t *testing.T) {
	ctx := context.Background()
	h, m := recycleWorld(t)
	h.toLifetime(m, 45*time.Minute)
	_, err := h.callAs(m, "p.w1", "c0", "status", map[string]any{}) // the stamp
	require.NoError(t, err)
	h.clock.Advance(59 * time.Second)
	hold := h.d.HoldNext("write")
	done := h.asyncCall(m, "c-long", "write", map[string]any{"path": "b.txt", "content": "y\n"})
	hold.Wait(t) // in flight, its begin not written to the row (the throttle)

	h.toLifetime(m, 14*time.Minute) // far past the row's bound, into the recycle window
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "a call is running: nothing is ended under it")
	assert.Equal(t, 0, h.d.Saves())

	hold.Release()
	require.NoError(t, <-done)
	h.clock.Advance(7 * time.Minute) // its bound is out
	require.NoError(t, m.Reconcile(ctx))
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State, "ended once it is done")
}

// Another node, which does not relay the call, reads the row's bound: a call that begins finds the bound covering it
// for its own length, or extends it, so the stamp's throttle cannot hide it from the node that recycles.
func TestAnotherNodeSeesACallBegunInsideTheActivityThrottle(t *testing.T) {
	h, a := recycleWorld(t)
	b := h.nodeTuned("node-b", func(d *coding.Deps) { d.IdleStop = -1 })
	h.toLifetime(a, 17*time.Minute)
	_, err := h.callAs(a, "p.w1", "c0", "status", map[string]any{}) // its stamp's bound ends 3 minutes on
	require.NoError(t, err)
	h.clock.Advance(59 * time.Second)
	hold := h.d.HoldNext("write")
	done := h.asyncCall(a, "c-long", "write", map[string]any{"path": "b.txt", "content": "y\n"})
	hold.Wait(t) // begun inside the throttle: the stamp's bound is not written again

	assert.True(t, h.row("p.w1").Host.Deadline.After(h.clock.Now().Add(3*time.Minute-time.Second)), "the row's bound covers the call that began")
	h.toLifetime(b, 13*time.Minute+2*time.Second) // past the first stamp's bound (3 minutes), inside the new call's own, in the recycle window
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "node b does not end a host a call of node a is running on")
	assert.Equal(t, 0, h.d.Saves())
	hold.Release()
	require.NoError(t, <-done)
}

// ---- the same call handed to two nodes -------------------------------------------------------------------

// refusalOf reads how a call was refused, as a method's error or as the reply's.
func refusalOf(t *testing.T, r reply, err error) (code, reason string) {
	t.Helper()
	if err != nil {
		de := domain.As(err)
		require.NotNil(t, de, "%v", err)
		return de.Code, de.Reason
	}
	require.NotNil(t, r.Error, "the call was not refused")
	return r.Error.Code, r.Error.Reason
}

// Two nodes handed the same call id for the same host: the record decides, and the first writer sends. The
// second is refused, retryably, and the daemon sees one call; once the first is answered a repeat is the next
// holder's (the daemon answers it as the call it answered).
func TestTheSameCallHandedToTwoNodesIsSentOnce(t *testing.T) {
	h, a := savingWorld(t, withAuth())
	b := h.nodeWithSecrets("node-b", daemontest.MadeUpGitToken)
	writes := count(h.toolsCalled(), "write")
	hold := h.d.HoldNext("write")
	done := h.asyncCall(a, "w-dup", "write", map[string]any{"path": "dup.txt", "content": "x\n"})
	hold.Wait(t) // node a has recorded the call and sent it

	r, err := h.callAs(b, "p.w1", "w-dup", "write", map[string]any{"path": "dup.txt", "content": "x\n"})
	code, reason := refusalOf(t, r, err)
	assert.Equal(t, coding.CodeCallInFlight, code)
	assert.Contains(t, reason, "being sent by another node")
	assert.Equal(t, writes+1, count(h.toolsCalled(), "write"), "the daemon saw the call once")

	hold.Release()
	require.NoError(t, <-done)
	r, err = h.callAs(b, "p.w1", "w-dup", "write", map[string]any{"path": "dup.txt", "content": "x\n"})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "answered: a repeat is the next holder's: %+v", r.Error)
}

// A node that died with a call held does not hold it for ever: its lease is out and another node sends the repeat.
func TestACallHeldByANodeThatDiedIsSentByAnotherAfterItsLease(t *testing.T) {
	h, a := savingWorld(t, withAuth())
	b := h.nodeWithSecrets("node-b", daemontest.MadeUpGitToken)
	_, _, err := h.store.RecordCall(context.Background(), coding.CallRecord{Actor: "p.w1", Session: hostRef.ID, CallID: "w-dead", Generation: 1, Holder: "node-dead",
		At: h.clock.Now(), Until: h.clock.Now().Add(3 * time.Minute)})
	require.NoError(t, err)
	r, err := h.callAs(b, "p.w1", "w-dead", "write", map[string]any{"path": "d.txt", "content": "x\n"})
	code, _ := refusalOf(t, r, err)
	assert.Equal(t, coding.CodeCallInFlight, code, "held, within its lease")
	h.clock.Advance(4 * time.Minute)
	r, err = h.callAs(a, "p.w1", "w-dead", "write", map[string]any{"path": "d.txt", "content": "x\n"})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "%+v", r.Error)
}

// ---- beginning a call and ending the host --------------------------------------------------------------------

// A call that begins on a host that has been ended (a row it read before) finds it so: not sent, answered
// CodeHostEnding, retryable.
func TestACallThatBeginsOnAHostJustEndedIsNotSent(t *testing.T) {
	ctx := context.Background()
	h, a := recycleWorld(t)
	b := h.nodeTuned("node-b", func(d *coding.Deps) { d.IdleStop = -1 })
	h.toLifetime(a, 17*time.Minute)
	stale := h.row("p.w1") // a call of node a read this row, open
	writes := count(h.toolsCalled(), "write")

	h.toLifetime(b, 14*time.Minute) // node b saves and ends the host
	require.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)

	_, err := a.CallBeganForTest(ctx, stale)
	require.Error(t, err)
	assert.Equal(t, coding.CodeHostEnding, domain.CodeOf(err))
	assert.True(t, domain.IsRetryable(err))
	assert.Equal(t, writes, count(h.toolsCalled(), "write"))
}

// A call that begins while node b is saving to end the host writes the row: b's end finds the host in use
// and ends nothing. One of the two loses, and it is the end.
func TestACallThatBeginsWhileTheHostIsBeingSavedToEndItKeepsIt(t *testing.T) {
	ctx := context.Background()
	h, a := recycleWorld(t)
	b := h.nodeTuned("node-b", func(d *coding.Deps) { d.IdleStop = -1 })
	h.toLifetime(a, 17*time.Minute)
	hold := h.d.HoldNext("save")
	h.clock.Advance(2 * time.Minute) // into the window
	done := make(chan error, 1)
	go func() { done <- b.Reconcile(ctx) }()
	hold.Wait(t) // b has read the row and is in the save

	end, err := a.CallBeganForTest(ctx, h.row("p.w1")) // a call begins: the row's version moves
	require.NoError(t, err)
	hold.Release()
	require.NoError(t, <-done)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "the end lost, and knows it")
	end()
}

// ---- a destroy that keeps failing, on a backend that cannot list its hosts ------------------------------------

func cannotListCaps() provision.Capabilities {
	c := unkeptCaps()
	c.CannotList = true
	return c
}

func owedWorld(t *testing.T) (*hostWorld, *flakyDestroy, *coding.Module, provision.HostRef) {
	t.Helper()
	h := newHostsOf(t, daemontest.Config{})
	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh"}
	h.prov.SetCapabilities(cannotListCaps())
	flaky := &flakyDestroy{Provisioner: h.prov}
	m := h.nodeTuned("node-a", func(d *coding.Deps) {
		d.Provisioners = map[string]provision.Provisioner{provision.MemoryBackend: flaky}
	})
	h.up(m, "p.w1")
	old := h.refOf(h.row("p.w1"))
	flaky.fail.Store(true)
	h.idle(m)
	require.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	return h, flaky, m, old
}

// The old host is never forgotten: a destroy that fails for an hour and then succeeds leaves nothing running
// and no debt, on a backend that cannot be listed (the orphan sweep never asks it, and finds nothing).
func TestADestroyThatFailsForAnHourThenSucceedsLeavesNothingRunningOnABackendThatCannotList(t *testing.T) {
	ctx := context.Background()
	h, flaky, m, old := owedWorld(t)
	owed, err := h.store.OwedDestroys(ctx)
	require.NoError(t, err)
	require.Len(t, owed, 1, "the failed destroy is kept as a debt")
	assert.Equal(t, old.ID, owed[0].Handle)
	assert.Equal(t, 1, owed[0].Generation)
	assert.False(t, owed[0].EndsBy.IsZero(), "the end the backend states for the host")

	// past the row's own bound the next host is built, and the row forgets the old handle
	h.clock.Advance(31 * time.Minute)
	h.d.RestartLosingTree()
	code, _ := h.refusal(m, "c1")
	require.Equal(t, coding.CodeHostStarting, code)
	assert.Empty(t, h.row("p.w1").Host.ID)
	w := h.rebuild(m)
	newRef := h.refOf(w)
	owed, _ = h.store.OwedDestroys(ctx)
	require.Len(t, owed, 1, "the row forgot the host; the store did not")

	// the backend still refuses: the debt is asked again, with a backoff, and stays
	h.clock.Advance(20 * time.Minute)
	require.NoError(t, m.Reconcile(ctx))
	owed, _ = h.store.OwedDestroys(ctx)
	require.Len(t, owed, 1)
	assert.Positive(t, owed[0].Attempts)
	assert.Equal(t, provision.StateRunning, h.stateOf(old))

	flaky.fail.Store(false)
	h.clock.Advance(6 * time.Minute) // the backoff is out
	require.NoError(t, m.Reconcile(ctx))
	owed, _ = h.store.OwedDestroys(ctx)
	assert.Empty(t, owed, "nothing is owed")
	assert.Equal(t, provision.StateGone, h.stateOf(old), "nothing is left running of the old host")
	assert.Equal(t, provision.StateRunning, h.stateOf(newRef), "the new host is untouched")
	require.NoError(t, m.SweepOrphans(ctx))
	assert.Equal(t, 0, h.prov.Calls(provision.OpList), "a backend that cannot list is never listed")
}

// A debt is dropped, with a Warn naming the host, once the end the backend states for that host has passed.
func TestADebtIsDroppedWithAWarnWhenTheHostsOwnEndHasPassed(t *testing.T) {
	ctx := context.Background()
	h, _, m, old := owedWorld(t)
	h.clock.Advance(9 * time.Hour) // past the lifetime of eight hours
	require.NoError(t, m.Reconcile(ctx))
	owed, _ := h.store.OwedDestroys(ctx)
	assert.Empty(t, owed)
	assert.Contains(t, h.logs.String(), "passed the end its backend states for it")
	assert.Contains(t, h.logs.String(), old.ID)
}

// ---- a repeat on the same host -----------------------------------------------------------------------------

// endingStore decorates the store: once armed, the first write of a call's bound (a change of the row's Deadline alone) is
// answered as lost to another change that left the host stopped, as it is when the host is ended while a call begins.
type endingStore struct {
	coding.Store
	armed atomic.Bool
}

func (s *endingStore) SetHost(ctx context.Context, actor string, version int, to coding.HostPlacement) (coding.Workspace, bool, error) {
	if s.armed.Load() {
		cur, err := s.Store.Get(ctx, actor)
		if err == nil && to.State == coding.HostOpen && to.ActiveAt.Equal(cur.Host.ActiveAt) && to.Deadline.After(cur.Host.Deadline) && s.armed.CompareAndSwap(true, false) {
			cur.Host.State = coding.HostStopped
			return cur, false, nil
		}
	}
	return s.Store.SetHost(ctx, actor, version, to)
}

// A shell command is answered by the daemon from the process it started when its id comes again: a repeat on the same host,
// after a reply that was lost, runs it once. (Read from the daemon's code: the id is on the process's row in its state files.)
func TestAShellCommandWhoseReplyWasLostIsSentAgainToTheSameHostAndRunsOnce(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.d.CutNext("shell")
	r, err := h.callAs(m, "p.w1", "sh1", "shell", map[string]any{"command": "echo ran >> runs.txt"})
	if err == nil {
		require.NotNil(t, r.Error, "the cut reply is a failure the step retries")
	}
	r, err = h.callAs(m, "p.w1", "sh1", "shell", map[string]any{"command": "echo ran >> runs.txt"})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "%+v", r.Error)
	runs, rerr := os.ReadFile(filepath.Join(h.d.Root(), "runs.txt"))
	require.NoError(t, rerr)
	assert.Equal(t, "ran\n", string(runs), "the command ran once")
}

// A commit is answered by the daemon from its memory only: a repeat after a lost reply is not sent, and the agent is told to look.
func TestACommitWhoseReplyWasLostIsNotSentAgainToTheSameHost(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.d.CutNext("git_commit")
	r, err := h.callAs(m, "p.w1", "cm1", "commit", map[string]any{"message": "work"})
	if err == nil {
		require.NotNil(t, r.Error)
	}
	commits := count(h.toolsCalled(), "git_commit")
	require.Equal(t, 1, commits)
	r, err = h.callAs(m, "p.w1", "cm1", "commit", map[string]any{"message": "work"})
	code, reason := refusalOf(t, r, err)
	assert.Equal(t, coding.CodeCallMayHaveRun, code)
	assert.Contains(t, reason, "no answer to it was received")
	assert.Contains(t, reason, "Check ws_log: the commit may already be there")
	assert.Contains(t, reason, "tree is at")
	assert.Equal(t, commits, count(h.toolsCalled(), "git_commit"), "the daemon saw one commit")
	// a new call is a new call
	r, err = h.callAs(m, "p.w1", "cm2", "commit", map[string]any{"message": "again"})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "%+v", r.Error)
}

// A refused call was not done: its repeat is sent (a new decision), also for a call the daemon does not answer from disk.
func TestARefusedCallIsSentAgainEvenWhenTheDaemonDoesNotRemember(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	r, err := h.callAs(m, "p.w1", "cm1", "commit", map[string]any{"message": ""}) // arguments that do not fit: refused before anything is done
	code, _ := refusalOf(t, r, err)
	require.Contains(t, []string{"req.invalid.params", "req.invalid"}, code, "the daemon refused before it did anything")
	calls := count(h.toolsCalled(), "git_commit")
	r, err = h.callAs(m, "p.w1", "cm1", "commit", map[string]any{"message": "work"})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "%+v", r.Error)
	assert.Equal(t, calls+1, count(h.toolsCalled(), "git_commit"), "the repeat of a refused call was sent")
}

// The holder of a call died after it sent: another node takes it past the lease. A commit is not sent (the daemon
// may have lost its answer), a shell command is (the daemon answers a repeat from the process it started): the daemon runs it once.
func TestACallWhoseHolderDiedAfterSendingIsTakenPastItsLeaseAndSentOnlyWhereTheDaemonRemembers(t *testing.T) {
	h, a := savingWorld(t, withAuth())
	b := h.nodeWithSecrets("node-b", daemontest.MadeUpGitToken)
	// the shell command ran on node a, whose reply was cut; then a node that took the call died holding it
	h.d.CutNext("shell")
	_, _ = h.callAs(a, "p.w1", "sh1", "shell", map[string]any{"command": "echo ran >> runs.txt"})
	for _, id := range []string{"sh1", "cm1"} {
		_, _, err := h.store.RecordCall(context.Background(), coding.CallRecord{Actor: "p.w1", Session: hostRef.ID, CallID: id, Generation: 1, Holder: "node-dead",
			At: h.clock.Now(), Until: h.clock.Now().Add(3 * time.Minute)})
		require.NoError(t, err)
	}
	h.clock.Advance(4 * time.Minute)
	commits := count(h.toolsCalled(), "git_commit")
	r, err := h.callAs(b, "p.w1", "cm1", "commit", map[string]any{"message": "work"})
	code, _ := refusalOf(t, r, err)
	assert.Equal(t, coding.CodeCallMayHaveRun, code)
	assert.Equal(t, commits, count(h.toolsCalled(), "git_commit"), "not sent")
	r, err = h.callAs(b, "p.w1", "sh1", "shell", map[string]any{"command": "echo ran >> runs.txt"})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "%+v", r.Error)
	runs, rerr := os.ReadFile(filepath.Join(h.d.Root(), "runs.txt"))
	require.NoError(t, rerr)
	assert.Equal(t, "ran\n", string(runs), "the command ran once")
}

// A call refused because its host is being ended is not on record as sent: its retry, on the rebuilt host, runs once.
func TestACallRefusedAsEndingIsNotOnRecordAndRunsOnceOnTheRetry(t *testing.T) {
	h, _ := savingWorld(t, withAuth())
	es := &endingStore{Store: h.store}
	e := h.nodeTuned("node-e", func(d *coding.Deps) { d.Store = es })
	_, err := h.callAs(e, "p.w1", "w0", "write", map[string]any{"path": "a.txt", "content": "0\n"})
	require.NoError(t, err)
	recorded := h.store.CallsKept()
	h.clock.Advance(5 * time.Minute) // past the stamp's throttle and the call bound: the next call writes the row's bound
	writes := count(h.toolsCalled(), "write")

	es.armed.Store(true)
	r, err := h.callAs(e, "p.w1", "w-end", "write", map[string]any{"path": "b.txt", "content": "1\n"})
	code, _ := refusalOf(t, r, err)
	assert.Equal(t, coding.CodeHostEnding, code)
	assert.Equal(t, recorded, h.store.CallsKept(), "a call that was never sent is not on record as sent")
	assert.Equal(t, writes, count(h.toolsCalled(), "write"))

	r, err = h.callAs(e, "p.w1", "w-end", "write", map[string]any{"path": "b.txt", "content": "1\n"}) // the retry
	require.NoError(t, err)
	assert.Nil(t, r.Error, "%+v", r.Error)
	assert.Equal(t, writes+1, count(h.toolsCalled(), "write"), "it ran once")
	assert.Equal(t, recorded+1, h.store.CallsKept())
}

// A commit that the host answered, whose answer was lost with the node, is not sent again and is said to have run.
func TestACommitTheHostAnsweredWhoseReplyWasLostIsSaidToHaveRun(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	_, err := h.callAs(m, "p.w1", "cm1", "commit", map[string]any{"message": "work"})
	require.NoError(t, err) // answered: the record says so
	r, err := h.callAs(m, "p.w1", "cm1", "commit", map[string]any{"message": "work"})
	code, reason := refusalOf(t, r, err)
	assert.Equal(t, coding.CodeCallMayHaveRun, code)
	assert.Contains(t, reason, "ran on the workspace's host and its reply was lost")
	assert.NotContains(t, reason, "no answer to it was received")
}

// A push is safe to send again: it is, after a lost reply, and the branch holds the work once.
func TestAPushWhoseReplyWasLostIsSentAgain(t *testing.T) {
	h, a := withCredential(t, daemontest.Config{})
	_, err := h.callAs(a, "p.w1", "w1", "write", map[string]any{"path": "p.txt", "content": "p\n"})
	require.NoError(t, err)
	_, err = h.callAs(a, "p.w1", "c1", "commit", map[string]any{"message": "p"})
	require.NoError(t, err)
	h.d.CutNext("git_push")
	_, _ = h.callAs(a, "p.w1", "push-1", "push", map[string]any{})
	again, err := h.callAs(a, "p.w1", "push-1", "push", map[string]any{})
	require.NoError(t, err)
	assert.Nil(t, again.Error, "%+v", again.Error)
	assert.Equal(t, 2, count(h.toolsCalled(), "git_push"))
}

// The daemon keeps its last 100 receipts, so a repeat of a write that was first sent long ago is not trusted to be recognised: past the
// window it is refused, within it sent again.
func TestARepeatOfAWriteIsSentAgainOnlyWithinTheWindowTheDaemonsReceiptsAreTrusted(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.d.CutNext("write")
	_, _ = h.callAs(m, "p.w1", "wr-old", "write", map[string]any{"path": "w.txt", "content": "1\n"})
	h.d.CutNext("write")
	_, _ = h.callAs(m, "p.w1", "wr-new", "write", map[string]any{"path": "w2.txt", "content": "2\n"})
	h.clock.Advance(5 * time.Minute)
	r, err := h.callAs(m, "p.w1", "wr-new", "write", map[string]any{"path": "w2.txt", "content": "2\n"})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "within the window: sent again, the daemon answers from the receipt: %+v", r.Error)
	h.clock.Advance(10 * time.Minute)
	r, err = h.callAs(m, "p.w1", "wr-old", "write", map[string]any{"path": "w.txt", "content": "1\n"})
	code, reason := refusalOf(t, r, err)
	assert.Equal(t, coding.CodeCallMayHaveRun, code)
	assert.Contains(t, reason, "a while ago")
}

// ---- the module's own calls are not agent calls ------------------------------------------------------------

// The kill that quiets a host's processes before a save has an id of its own, "quiesce:<actor>:<process>", and is the module's own idempotent
// step: a host built again numbers its processes again, and its kill must not be taken for the earlier host's. A save after the first, on
// the same host and on a rebuilt one, kills and saves. (Internal callers of Operate: quiesce's kill, the standing read, the process table,
// the push plan's status, and the waits' runner; only an agent's call, Module.operate, is recorded.)
func TestTheModulesOwnKillBeforeASaveIsNeverRefusedAsACallThatMayHaveRun(t *testing.T) {
	ctx := context.Background()
	h, m := savingWorld(t, withAuth())
	h.start(m, "p.w1", "sleep 600")
	require.NoError(t, m.SaveHostForTest(ctx, h.row("p.w1")))
	saves := h.d.Saves()
	// a second save on the same host, with a process again
	h.start(m, "p.w1", "sleep 600")
	require.NoError(t, m.SaveHostForTest(ctx, h.row("p.w1")))
	assert.Equal(t, saves+1, h.d.Saves())

	// the host is lost and built again: its daemon numbers its processes from the start
	h.lostHost(m)
	h.rebuild(m)
	h.start(m, "p.w1", "sleep 600")
	require.NoError(t, m.SaveHostForTest(ctx, h.row("p.w1")), "the process is killed and the host saved: the kill is not an agent's call")
	assert.Equal(t, saves+2, h.d.Saves())
}
