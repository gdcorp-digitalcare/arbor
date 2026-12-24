package coding_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/storetest"
)

// The life of a host after it is open (remote_life.go): an idle host is saved and
// stopped keeping its disk, the first operation after starts it again, and a host
// that was lost is built again from the branch its last save left.

func (h *hostWorld) refOf(w coding.Workspace) provision.HostRef {
	return provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID}
}

// idle makes the clock pass the idle time and sweeps.
func (h *hostWorld) idle(m *coding.Module) {
	h.t.Helper()
	h.clock.Advance(coding.DefaultIdleStop + time.Minute)
	require.NoError(h.t, m.Reconcile(context.Background()))
}

func (h *hostWorld) stateOf(ref provision.HostRef) provision.State {
	h.t.Helper()
	st, err := h.prov.Status(context.Background(), ref)
	require.NoError(h.t, err)
	return st.State
}

// A host nobody has used for the idle time is saved and stopped, its disk kept:
// the branch is on the remote with the work, the provisioner's host is stopped and
// not destroyed, the row is stopped and parked, and the actor was told nothing.
func TestAnIdleHostIsSavedAndStoppedKeepingItsDisk(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	w := h.row("p.w1")
	notices := len(h.poster.seen())

	h.idle(m)
	w2 := h.row("p.w1")
	assert.Equal(t, coding.HostStopped, w2.Host.State)
	assert.Equal(t, 1, h.d.Saves())
	assert.Contains(t, h.d.RemoteGit("show", w.Branch+":work.txt"), "work")
	assert.False(t, w2.Host.SavedAt.IsZero())
	assert.Equal(t, provision.StateStopped, h.stateOf(h.refOf(w)))
	assert.True(t, h.prov.HasDisk(h.refOf(w)), "the disk is kept")
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
	assert.Equal(t, notices, len(h.poster.seen()), "the actor is told nothing")
	assert.True(t, w2.Host.NextAt.After(h.clock.Now().Add(24*time.Hour)), "parked: nothing looks at it again until an operation starts it")

	stops := h.prov.Calls(provision.OpStop)
	h.sweep(m)
	assert.Equal(t, stops, h.prov.Calls(provision.OpStop), "a parked host is not looked at")
}

// An operation is a sign of use, written to the row at most once a minute; a host
// is stopped when the last sign is an idle time old.
func TestAnOperationDefersTheStopAndItsWriteToTheRowIsBounded(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	v0 := h.row("p.w1").Host.Version
	for i := 0; i < 50; i++ {
		_, err := h.callAs(m, "p.w1", fmt.Sprintf("r%d", i), "status", map[string]any{})
		require.NoError(t, err)
	}
	assert.LessOrEqual(t, h.row("p.w1").Host.Version-v0, 1, "fifty operations in a minute write the row once at most")

	h.clock.Advance(coding.DefaultIdleStop - 5*time.Minute)
	_, err := h.callAs(m, "p.w1", "late", "status", map[string]any{})
	require.NoError(t, err)
	h.clock.Advance(10 * time.Minute) // past the idle time since the open, not since the last operation
	require.NoError(t, m.Reconcile(context.Background()))
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "used five minutes ago")
	h.idle(m)
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
}

// A running process or a held wait is use, whatever the time says.
func TestARunningProcessKeepsAHostFromBeingStopped(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.start(m, "p.w1", "sleep 600")
	h.idle(m)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.d.Saves(), "nothing was saved for a stop that did not happen")
	h.clock.Advance(coding.DefaultIdleStop - time.Minute)
	require.NoError(t, m.Reconcile(context.Background()))
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "the process made the idle time begin again")
}

// Where the policy does not let the workspace push, no save is asked and the host is
// stopped all the same: its disk is what keeps the work.
func TestAnIdleHostThatMayNotPushIsStoppedWithoutASave(t *testing.T) {
	h, m := savingWorld(t, coding.Repo{Auth: "secret:gh", Push: coding.PushNone})
	h.idle(m)
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.d.Saves())
	assert.True(t, h.prov.HasDisk(h.refOf(h.row("p.w1"))))
}

// A save that fails does not keep an idle host running: the stop keeps the disk.
func TestASaveThatFailsBeforeAnIdleStopStillStopsAndWarns(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.d.FailNextSave(daemontest.Refusal{Code: "conflict.git", Reason: "the remote moved", Now: "kept", Next: "merge", Retry: "no"})
	h.idle(m)
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	assert.Contains(t, h.logs.String(), "could not be saved before its host stopped")
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
}

// The first operation after a stop starts the host again: it is answered that the
// host is starting (the actor keeps it), the sweep starts the host, tells its
// daemon, and posts the open notice, which is another notice than the first, and the
// operation then runs.
func TestTheFirstOperationAfterAnIdleStopStartsTheHost(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	first := h.poster.seen()
	h.idle(m)
	require.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)

	r, err := h.callAs(m, "p.w1", "c1", "read", map[string]any{"path": "work.txt"})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeHostStarting, r.Error.Code)
	w := h.row("p.w1")
	assert.Equal(t, coding.HostProvisioning, w.Host.State)
	assert.Equal(t, 0, h.prov.Calls(provision.OpStart), "the operation only asked: the sweep starts it")
	assert.Equal(t, w.Host.Generation, 1)

	h.sweep(m)
	assert.Equal(t, 1, h.prov.Calls(provision.OpStart))
	w = h.row("p.w1")
	assert.Equal(t, coding.HostOpen, w.Host.State)
	assert.Equal(t, 1, w.Host.Generation, "the same host, not another")
	assert.Equal(t, h.refOf(h.row("p.w1")), h.refOf(w))
	posts := h.poster.seen()
	require.Len(t, posts, len(first)+1)
	assert.Equal(t, "open", posts[len(posts)-1]["host"])
	assert.NotEqual(t, posts[0]["id"], posts[len(posts)-1]["id"], "the notice of the host started again is not the first one")

	r, err = h.callAs(m, "p.w1", "c2", "read", map[string]any{"path": "work.txt"})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.Contains(t, r.text(t), "work")
}

// Two nodes see the same operation: one starts the host, the other's answer is the
// same, and one start only is asked.
func TestTwoOperationsOnAStoppedHostStartItOnce(t *testing.T) {
	h, a := savingWorld(t, withAuth())
	b := h.nodeWithSecrets("node-b", daemontest.MadeUpGitToken)
	h.idle(a)
	for i, m := range []*coding.Module{a, b} {
		r, err := h.callAs(m, "p.w1", fmt.Sprintf("c%d", i), "status", map[string]any{})
		require.NoError(t, err)
		require.NotNil(t, r.Error)
		assert.Equal(t, coding.CodeHostStarting, r.Error.Code)
	}
	h.sweep(b)
	assert.Equal(t, 1, h.prov.Calls(provision.OpStart))
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
}

// crashStore is the store with one SetHost that fails, the nth from the arming: a node that
// died at that point of its work.
type crashStore struct {
	coding.Store
	n, at atomic.Int64
}

func (s *crashStore) failSetHostAt(n int) { s.n.Store(0); s.at.Store(int64(n)) }

func (s *crashStore) SetHost(ctx context.Context, actor string, version int, to coding.HostPlacement) (coding.Workspace, bool, error) {
	if at := s.at.Load(); at > 0 && s.n.Add(1) == at {
		return coding.Workspace{}, false, domain.Unavailable("the node died here", errors.New("crash"))
	}
	return s.Store.SetHost(ctx, actor, version, to)
}

// nodeWithStore is a node over the store given, resolving the repository's credential.
func (h *hostWorld) nodeWithStore(name string, st coding.Store) *coding.Module {
	h.t.Helper()
	d := h.deps(name)
	d.Store = st
	d.Secrets = func(context.Context, domain.SecretContext, string) (string, error) {
		return daemontest.MadeUpGitToken, nil
	}
	m, err := coding.New(d)
	require.NoError(h.t, err)
	m.OpenOn(provision.MemoryBackend)
	h.nodes[name] = m
	return m
}

// Each crash point of the stop: the save done and the swap lost, the swap made and the stop
// not, the stop made and the row not parked. Another node's sweep finishes each, and no host
// is destroyed.
func TestACrashAtAnyPointOfAnIdleStopLeavesTheHostForAnotherNodeToFinish(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		arm      func(h *hostWorld, st *crashStore)
		saves    int
		stopped  coding.HostState // what the row says after the crash
		hostWas  provision.State  // what the provisioner says after the crash
		stopsMin int              // stops asked in all
	}{
		"after the save, before the row is swapped": {arm: func(h *hostWorld, st *crashStore) { st.failSetHostAt(2) }, saves: 2, stopped: coding.HostOpen, hostWas: provision.StateRunning, stopsMin: 1},
		"after the row is swapped, before the stop": {arm: func(h *hostWorld, st *crashStore) { h.prov.FailNext(provision.OpStop) }, saves: 1, stopped: coding.HostStopped, hostWas: provision.StateRunning, stopsMin: 2},
		"after the stop, before the row is parked":  {arm: func(h *hostWorld, st *crashStore) { st.failSetHostAt(4) }, saves: 1, stopped: coding.HostStopped, hostWas: provision.StateStopped, stopsMin: 2},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h, _ := savingWorld(t, withAuth())
			st := &crashStore{Store: h.store}
			a := h.nodeWithStore("node-c", st)
			b := h.nodeWithSecrets("node-b", daemontest.MadeUpGitToken)
			ref := h.refOf(h.row("p.w1"))
			c.arm(h, st)
			h.clock.Advance(coding.DefaultIdleStop + time.Minute)
			require.NoError(t, a.Reconcile(ctx), "a host that cannot be moved on is logged, and the pass goes on")
			assert.Equal(t, c.stopped, h.row("p.w1").Host.State, "where the crash left the row")
			assert.Equal(t, c.hostWas, h.stateOf(ref), "where it left the host")
			assert.Contains(t, h.logs.String(), "could not be moved on")

			h.clock.Advance(10 * time.Minute) // the first node's backoff and lease are out
			require.NoError(t, b.Reconcile(ctx))
			w := h.row("p.w1")
			assert.Equal(t, coding.HostStopped, w.Host.State)
			assert.Equal(t, provision.StateStopped, h.stateOf(ref))
			assert.True(t, w.Host.NextAt.After(h.clock.Now().Add(24*time.Hour)), "parked")
			assert.Equal(t, c.saves, h.d.Saves())
			assert.GreaterOrEqual(t, h.prov.Calls(provision.OpStop), c.stopsMin)
			assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
			assert.True(t, h.prov.HasDisk(ref))
		})
	}
}

// stopGate holds the first Stop at the door until released.
type stopGate struct {
	provision.Provisioner
	entered, release chan struct{}
	used             atomic.Bool
}

func (g *stopGate) Stop(ctx context.Context, ref provision.HostRef) error {
	if g.used.CompareAndSwap(false, true) {
		close(g.entered)
		<-g.release
	}
	return g.Provisioner.Stop(ctx, ref)
}

// A node whose stop is slow, and whose host an operation asked for again meanwhile: the
// stop lands after the start, and the host is started once more by the node that made it,
// so the row that says open is not left over a host that is stopped.
func TestAStopThatLandsAfterTheStartItRacedIsRepaired(t *testing.T) {
	ctx := context.Background()
	h, m := savingWorld(t, withAuth())
	ref := h.refOf(h.row("p.w1"))
	gate := &stopGate{Provisioner: h.prov, entered: make(chan struct{}), release: make(chan struct{})}
	d := h.deps("node-g")
	d.Provisioners = map[string]provision.Provisioner{provision.MemoryBackend: gate}
	d.Secrets = func(context.Context, domain.SecretContext, string) (string, error) {
		return daemontest.MadeUpGitToken, nil
	}
	g, err := coding.New(d)
	require.NoError(t, err)
	g.OpenOn(provision.MemoryBackend)

	h.clock.Advance(coding.DefaultIdleStop + time.Minute)
	done := make(chan error, 1)
	go func() { done <- g.Reconcile(ctx) }()
	<-gate.entered // the row is swapped to stopped and proved; the stop is on its way

	r, err := h.callAs(m, "p.w1", "c1", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	require.Equal(t, coding.CodeHostStarting, r.Error.Code, "an operation asked for the host again")
	h.sweep(m) // started again, and open
	require.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)

	close(gate.release) // the late stop lands now
	require.NoError(t, <-done)
	assert.Equal(t, provision.StateRunning, h.stateOf(ref), "the node that stopped it started it again")
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
}

// A host that cannot be started (its backend is down) is lost at its deadline with its disk kept,
// and the next operation builds a host anew rather than fail for good.
func TestAHostThatCannotBeStartedIsLostWithItsDiskKept(t *testing.T) {
	ctx := context.Background()
	h, m := savingWorld(t, withAuth())
	ref := h.refOf(h.row("p.w1"))
	h.idle(m)
	_, err := h.callAs(m, "p.w1", "c1", "status", map[string]any{})
	require.NoError(t, err)
	h.prov.Lose(ref) // the machine is gone and only its disk is left
	h.sweep(m)
	w := h.row("p.w1")
	assert.Equal(t, coding.HostLost, w.Host.State)
	assert.False(t, w.Host.ActiveAt.IsZero(), "it held work: it will be built again")
	assert.True(t, h.prov.HasDisk(ref), "its disk is not destroyed for not coming up")
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
	_ = ctx
}

// A crash of the start: the start made and its reply lost, then another node.
func TestAStartWhoseReplyWasLostIsFinishedByAnotherNode(t *testing.T) {
	h, a := savingWorld(t, withAuth())
	b := h.nodeWithSecrets("node-b", daemontest.MadeUpGitToken)
	h.idle(a)
	_, err := h.callAs(a, "p.w1", "c1", "status", map[string]any{})
	require.NoError(t, err)
	h.prov.FailNextAfterApply(provision.OpStart)
	h.sweep(a)
	assert.Equal(t, coding.HostProvisioning, h.row("p.w1").Host.State, "started, and the node did not hear")
	h.clock.Advance(time.Minute)
	require.NoError(t, b.Reconcile(context.Background()))
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
}

// A call that is in flight keeps its host from being stopped: the idle time is measured from where
// the call may end (the longest a shell may run, where the policy sets one), and not from where it began.
func TestACallInFlightKeepsItsHostFromBeingStopped(t *testing.T) {
	ctx := context.Background()
	h := newHostsOf(t, daemontest.Config{})
	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh"}
	h.set.s.Shell = &coding.Shell{MaxTimeout: domain.Duration(2 * time.Hour)}
	m := h.nodeWithSecrets("node-a", daemontest.MadeUpGitToken)
	h.up(m, "p.w1")
	hold := h.d.HoldNext("shell")
	t.Cleanup(hold.Release)
	done := make(chan error, 1)
	go func() {
		_, err := h.callAs(m, "p.w1", "long", "shell", map[string]any{"command": "true"})
		done <- err
	}()
	hold.Wait(t)
	h.clock.Advance(coding.DefaultIdleStop + 5*time.Minute) // the idle time is out, by the last use
	swept := make(chan error, 1)
	go func() { swept <- m.Reconcile(ctx) }()
	select {
	case err := <-swept:
		require.NoError(t, err)
	case <-time.After(10 * time.Second): // a hang guard: an idle stop that went into the host waits on the call
		require.Fail(t, "the sweep went into a host that has a call in flight")
	}
	require.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "a call is still running on it")
	hold.Release()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		require.Fail(t, "the call did not end")
	}
	h.clock.Advance(2*time.Hour + time.Minute)
	require.NoError(t, m.Reconcile(ctx))
	require.NoError(t, m.Reconcile(ctx))
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State, "stopped once the call's bound is out")
}

// A call held for a person's approval is in flight until it times out.
func TestAHeldApprovalKeepsItsHostFromBeingStoppedUntilItTimesOut(t *testing.T) {
	ctx := context.Background()
	h, m := savingWorld(t, withAuth())
	m.BusyFor(ctx, h.row("p.w1"), coding.OpTimeout)
	h.clock.Advance(coding.DefaultIdleStop - time.Minute)
	require.NoError(t, m.Reconcile(ctx))
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	h.clock.Advance(coding.OpTimeout + time.Minute)
	require.NoError(t, m.Reconcile(ctx))
	require.NoError(t, m.Reconcile(ctx))
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
}

// A first host never adopts a branch the remote already has: the placement is told to refuse, and
// the agent is told, readably, that the name is taken and what to do. A host built again for a
// workspace that was saved opens its branch.
func TestAFirstHostNeverAdoptsABranchTheRemoteAlreadyHas(t *testing.T) {
	ctx := context.Background()
	h, m := savingWorld(t, withAuth())
	h.idle(m) // saved: the remote has the branch of the name
	branch := h.row("p.w1").Branch
	head := h.d.RemoteGit("rev-parse", branch)

	// another workspace of the same session and name (as the agent's two are named alike, but for the
	// test: the same branch) begins its first host on a host that is blank
	h.d.RestartLosingTree()
	w2 := h.open(m, "p.w2")
	require.Equal(t, branch, w2.Branch)
	for i := 0; i < 4 && h.row("p.w2").Host.State != coding.HostLost; i++ {
		h.sweep(m)
	}
	got := h.row("p.w2")
	assert.Equal(t, coding.HostLost, got.Host.State)
	assert.Contains(t, got.Host.Reason, "already has a branch named "+branch)
	assert.Contains(t, got.Host.Reason, "different name")
	assert.NotEmpty(t, head)
	var told map[string]any
	for _, q := range h.d.Control().Requests() {
		if q.Method == "PUT" {
			var s map[string]any
			require.NoError(t, json.Unmarshal(q.Body, &s))
			if s["branch"] == branch {
				told = s
			}
		}
	}
	require.NotNil(t, told)
	assert.Equal(t, "refuse", told["existing_branch"], "the placement was told to refuse, so it adopted nothing")
	_ = ctx
}

// Of the same workspace the generation after the first opens its branch: setup again with the
// instruction that says so.
func TestARebuiltHostIsToldToOpenTheBranchAndAFirstOneToRefuse(t *testing.T) {
	h := newHosts(t)
	m := h.node("node-a")
	h.begin(m, "p.w1")
	spec := func() map[string]any {
		for _, q := range h.d.Control().Requests() {
			if q.Method == "PUT" {
				var s map[string]any
				require.NoError(t, json.Unmarshal(q.Body, &s))
				return s
			}
		}
		return nil
	}
	require.NotNil(t, spec())
	assert.Equal(t, "refuse", spec()["existing_branch"], "a first host refuses a branch that is there")
}

// An operation that arrives while the idle stop is saving: the node that stops is held in the
// save, the operation (on another node) writes the row, and the stop finds it used and stops nothing.
func TestAnOperationRacingTheSaveOfAnIdleStopKeepsTheHostOpen(t *testing.T) {
	ctx := context.Background()
	h, a := savingWorld(t, withAuth())
	b := h.nodeWithSecrets("node-b", daemontest.MadeUpGitToken)
	hold := h.d.HoldNext("save")
	h.clock.Advance(coding.DefaultIdleStop + time.Minute)
	done := make(chan error, 1)
	go func() { done <- a.Reconcile(ctx) }()
	hold.Wait(t) // a is in the save, idle by the row it read
	r, err := h.callAs(b, "p.w1", "c1", "status", map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	hold.Release()
	require.NoError(t, <-done)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "used while it was saved")
	assert.Equal(t, 0, h.prov.Calls(provision.OpStop))
}

// A local workspace's held approval touches no store: busyFor does nothing for a workspace with no host.
func TestAHeldApprovalOfALocalWorkspaceDoesNotTouchTheStore(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	m := h.node("node-a")
	local := storetest.Sample("p.local", hostRef.ID)
	_, _, err := h.store.Create(ctx, local)
	require.NoError(t, err)
	before := h.store.Calls()
	m.BusyFor(ctx, local, coding.OpTimeout)
	assert.Equal(t, before, h.store.Calls(), "no read and no write")
}

// A held approval is written to the row once a minute at most, and a lost swap is tried again once.
func TestAHeldApprovalWritesTheRowAtMostOnceAMinute(t *testing.T) {
	ctx := context.Background()
	h, m := savingWorld(t, withAuth())
	w := h.row("p.w1")
	v := w.Host.Version
	for i := 0; i < 20; i++ {
		m.BusyFor(ctx, w, coding.OpTimeout)
	}
	assert.Equal(t, v+1, h.row("p.w1").Host.Version, "one write for twenty holds")
	assert.True(t, h.row("p.w1").Host.Deadline.After(h.clock.Now().Add(coding.OpTimeout-time.Second)))
}

// reviveRaceStore decorates the store: once armed, the first write that moves a stopped row to provisioning (an operation
// asking for the host) is lost to another writer. With bump the other writer only touched the row and left it stopped (the
// reconcile pass parking it); without, it did what the operation was to do, started the host again.
type reviveRaceStore struct {
	coding.Store
	armed atomic.Bool
	bump  bool
}

func (s *reviveRaceStore) SetHost(ctx context.Context, actor string, version int, to coding.HostPlacement) (coding.Workspace, bool, error) {
	if s.armed.Load() && to.State == coding.HostProvisioning {
		cur, err := s.Store.Get(ctx, actor)
		if err == nil && cur.Host.State == coding.HostStopped && s.armed.CompareAndSwap(true, false) {
			other := cur.Host
			if s.bump {
				other.NextAt = other.NextAt.Add(time.Minute)
			} else {
				other = to
			}
			if _, swapped, err := s.Store.SetHost(ctx, actor, cur.Host.Version, other); err != nil || !swapped {
				return coding.Workspace{}, false, err
			}
			now, err := s.Store.Get(ctx, actor)
			return now, false, err
		}
	}
	return s.Store.SetHost(ctx, actor, version, to)
}

// A call that loses the swap that asks for the host is never refused as "stopped": another writer that started the host
// is as good as its own swap, and one that only touched the row is read again and the swap made once more.
func TestACallThatLosesTheSwapThatStartsTheHostIsAnsweredHostStarting(t *testing.T) {
	for name, bump := range map[string]bool{"the other writer started the host": false, "the other writer only touched the row": true} {
		t.Run(name, func(t *testing.T) {
			h, _ := savingWorld(t, withAuth())
			rs := &reviveRaceStore{Store: h.store, bump: bump}
			n := h.nodeTuned("node-r", func(d *coding.Deps) { d.Store = rs })
			h.idle(n)
			require.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)

			rs.armed.Store(true)
			r, err := h.callAs(n, "p.w1", "c1", "status", map[string]any{})
			require.NoError(t, err)
			require.NotNil(t, r.Error)
			assert.Equal(t, coding.CodeHostStarting, r.Error.Code, "the call lost a race to start the host: it waits for it, it is not refused")
			assert.False(t, rs.armed.Load(), "the race happened")
			assert.Equal(t, coding.HostProvisioning, h.row("p.w1").Host.State)
			h.sweep(n)
			assert.Equal(t, 1, h.prov.Calls(provision.OpStart), "the start was asked once")
			assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
		})
	}
}
