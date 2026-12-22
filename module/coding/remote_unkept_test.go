package coding_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
)

// A host whose disk is not kept (provision.Capabilities.KeepsDisk false): the
// idle stop is "save, then destroy", the next operation rebuilds from the saved
// branch, a host the backend ends by lifetime is saved and recycled before it,
// and what cannot be preserved is refused at the open (remote_ephemeral.go).

// unkeptCaps is a managed runtime: no disk, an idle end at two hours, a lifetime of eight.
func unkeptCaps() provision.Capabilities {
	return provision.Capabilities{IdleEndsBy: 2 * time.Hour, MaxLifetime: 8 * time.Hour}
}

// nodeWith is a node over the deps the change gives, resolving the repository's credential.
func (h *hostWorld) nodeTuned(name string, change func(*coding.Deps)) *coding.Module {
	h.t.Helper()
	d := h.deps(name)
	d.Secrets = func(context.Context, domain.SecretContext, string) (string, error) {
		return daemontest.MadeUpGitToken, nil
	}
	if change != nil {
		change(&d)
	}
	m, err := coding.New(d)
	require.NoError(h.t, err)
	m.OpenOn(provision.MemoryBackend)
	h.nodes[name] = m
	return m
}

// unkeptWorld is savingWorld on a backend of the capabilities given: a host up for p.w1 with a
// file written and not committed.
func unkeptWorld(t *testing.T, caps provision.Capabilities, repo coding.Repo, change func(*coding.Deps)) (*hostWorld, *coding.Module) {
	t.Helper()
	h := newHostsOf(t, daemontest.Config{})
	repo.URL = gitRemote
	h.set.s.Repos["app"] = repo
	h.prov.SetCapabilities(caps)
	m := h.nodeTuned("node-a", change)
	h.up(m, "p.w1")
	_, err := h.callAs(m, "p.w1", "w1", "write", map[string]any{"path": "work.txt", "content": "work\n"})
	require.NoError(t, err)
	return h, m
}

// An idle host on a backend that keeps no disk is saved whole and destroyed: the branch is on the
// remote with the work, the host is gone (nothing was stopped to be started), and the row is
// stopped, holds no handle, and is parked.
func TestAnIdleHostOnABackendThatKeepsNoDiskIsSavedAndDestroyed(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	w := h.row("p.w1")
	ref := h.refOf(w)
	notices := len(h.poster.seen())

	h.idle(m)
	w2 := h.row("p.w1")
	assert.Equal(t, coding.HostStopped, w2.Host.State)
	assert.Contains(t, w2.Host.Reason, "does not keep a host's disk")
	assert.Equal(t, 1, h.d.Saves())
	assert.Contains(t, h.d.RemoteGit("show", coding.SaveBranchOf(w.Session, w.Name)+":work.txt"), "work", "the work is on the save ref")
	assert.False(t, h.refExists(w.Branch), "and no branch was written")
	assert.Equal(t, provision.StateGone, h.stateOf(ref))
	assert.False(t, h.prov.HasDisk(ref))
	assert.Equal(t, 1, h.prov.Calls(provision.OpDestroy))
	assert.Equal(t, 0, h.prov.Calls(provision.OpStop), "nothing is stopped to be started again")
	assert.Empty(t, w2.Host.ID, "the row keeps no handle of a host that is gone")
	assert.Equal(t, notices, len(h.poster.seen()), "the actor is told nothing")
	assert.True(t, w2.Host.NextAt.After(h.clock.Now().Add(24*time.Hour)), "parked")

	h.sweep(m)
	assert.Equal(t, 1, h.prov.Calls(provision.OpDestroy), "a parked row is not looked at")
}

// The first operation after is a rebuild from the saved branch, and the agent is told the truth: what
// was saved, that the disk is never kept on this backend, and that build caches are gone.
func TestTheOperationAfterAnUnkeptIdleStopRebuildsFromTheSavedBranchAndSaysSo(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	branch := coding.SaveBranchOf(h.row("p.w1").Session, h.row("p.w1").Name)
	h.idle(m)
	savedHead := strings.TrimSpace(h.d.RemoteGit("rev-parse", branch))
	h.d.RestartLosingTree() // the next host's daemon is a blank one

	w := h.rebuild(m)
	assert.Equal(t, 2, w.Host.Generation, "the next generation: a new host, never the stopped one")
	assert.Equal(t, 0, h.prov.Calls(provision.OpStart), "no host is started again")
	r, text := h.noticeText(m, w)
	assert.Contains(t, text, "saved and ended")
	assert.Contains(t, text, "never keeps a host's disk")
	assert.Contains(t, text, "build caches")
	assert.Contains(t, text, branch)
	assert.Contains(t, text, savedHead[:7])
	assert.NotContains(t, text, "lost with the host", "nothing was lost: it was saved")
	assert.Equal(t, "true", string(r.Result["rebuilt"]))
	read, err := h.callAs(m, "p.w1", "rd", "read", map[string]any{"path": "work.txt"})
	require.NoError(t, err)
	require.Nil(t, read.Error, "%+v", read.Error)
	assert.Contains(t, read.text(t), "work")
	// and the rebuilt host is a host like any: it is saved and ended when idle again
	h.idle(m)
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
}

// A save that fails keeps the host up: work that is not on the remote is never destroyed by the node. It
// is tried again after a while, and then ends the host.
func TestASaveThatFailsKeepsAnUnkeptHostUpAndIsTriedAgain(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	ref := h.refOf(h.row("p.w1"))
	h.d.FailNextSave(daemontest.Refusal{Code: "conflict.git", Reason: "the remote moved", Now: "kept", Next: "merge", Retry: "no"})
	h.idle(m)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
	assert.Equal(t, provision.StateRunning, h.stateOf(ref))
	assert.Contains(t, h.logs.String(), "could not be saved whole")
	assert.Equal(t, 1, h.d.Saves())

	h.clock.Advance(time.Minute)
	require.NoError(t, m.Reconcile(context.Background()))
	assert.Equal(t, 1, h.d.Saves(), "not tried again at every sweep")

	h.clock.Advance(10 * time.Minute)
	require.NoError(t, m.Reconcile(context.Background()))
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	assert.Equal(t, 2, h.d.Saves())
	assert.Equal(t, provision.StateGone, h.stateOf(ref))
}

// A save that leaves a path out is not whole: the host is kept up, as a failed one is.
func TestASaveThatLeavesAPathOutKeepsAnUnkeptHostUp(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	path := filepath.Join(h.d.Root(), ".github", "workflows", "ci.yml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("on: push\n"), 0o644))
	h.idle(m)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
	assert.Equal(t, 1, h.d.Saves())
}

// A save that was never asked (the repository has no credential the node can give) keeps the host up.
func TestAnUnkeptHostWhoseSaveIsNotPossibleIsNeverDestroyedByTheNode(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), coding.Repo{}, nil)
	h.idle(m)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
	assert.Equal(t, 0, h.d.Saves())
}

// A running process or a held wait is use here as everywhere: nothing is saved or ended.
func TestARunningProcessKeepsAnUnkeptHostFromBeingEnded(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	h.start(m, "p.w1", "sleep 600")
	h.idle(m)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.d.Saves())
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
}

// Opening a workspace that never saves on a backend that keeps no disk is refused, readably, since
// nothing it did could be preserved; the same workspace opens where a disk is kept.
func TestAWorkspaceThatNeverSavesIsNotOpenedOnABackendThatKeepsNoDisk(t *testing.T) {
	h := newHostsOf(t, daemontest.Config{})
	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh", Push: coding.PushNone}
	h.prov.SetCapabilities(unkeptCaps())
	m := h.nodeTuned("node-a", nil)
	_, err := m.Open(context.Background(), hostRef, "p.w1", coding.OpenInput{Repo: "app"})
	require.Error(t, err)
	de := domain.As(err)
	require.NotNil(t, de)
	assert.Equal(t, coding.CodeUnkeptNoSave, de.Code)
	assert.False(t, de.Retryable)
	assert.Contains(t, de.Reason, "does not keep a host's disk")
	assert.Contains(t, de.Reason, "push is none")
	assert.Contains(t, de.Reason, "nothing it did could ever be preserved")
	_, gerr := h.store.Get(context.Background(), "p.w1")
	assert.True(t, domain.HasCode(gerr, coding.CodeWorkspaceNotFound), "no row was made")

	h.prov.SetCapabilities(provision.DockerCapabilities())
	_, err = m.Open(context.Background(), hostRef, "p.w2", coding.OpenInput{Repo: "app"})
	require.NoError(t, err, "a backend that keeps a disk takes it")
}

// The boot refuses a node whose idle stop cannot fire before the backend's own idle end, naming both figures.
func TestTheBootRefusesAnIdleStopThatCannotFireBeforeTheBackendsIdleEnd(t *testing.T) {
	for name, c := range map[string]struct {
		idle       time.Duration
		caps       provision.Capabilities
		wantInText []string
	}{
		"later than the backend's":   {idle: 3 * time.Hour, caps: provision.Capabilities{IdleEndsBy: 2 * time.Hour}, wantInText: []string{"2h0m0s", "3h0m0s"}},
		"too close to save in":       {idle: 119 * time.Minute, caps: provision.Capabilities{IdleEndsBy: 2 * time.Hour}, wantInText: []string{"2h0m0s", "1h59m0s"}},
		"inside the real worst case": {idle: 117*time.Minute + 30*time.Second, caps: provision.Capabilities{IdleEndsBy: 2 * time.Hour}, wantInText: []string{"2h0m0s", "1h57m30s", "the quiet of the processes up to 1m0s", "a sweep up to 5s", "a lease 30s"}},
		"off":                        {idle: -1, caps: provision.Capabilities{IdleEndsBy: 2 * time.Hour}, wantInText: []string{"2h0m0s", "off"}},
		"a lifetime too short":       {idle: time.Hour, caps: provision.Capabilities{MaxLifetime: 10 * time.Minute}, wantInText: []string{"10m0s"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHosts(t)
			h.prov.SetCapabilities(c.caps)
			d := h.deps("node-a")
			d.IdleStop = c.idle
			_, err := coding.New(d)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, coding.CodeIdleStop), domain.CodeOf(err))
			for _, s := range c.wantInText {
				assert.Contains(t, err.Error(), s)
			}
		})
	}
	// the defaults fit a backend whose idle end is two hours, and Docker's fit everything
	h := newHosts(t)
	h.prov.SetCapabilities(unkeptCaps())
	_, err := coding.New(h.deps("node-a"))
	require.NoError(t, err)
}

// recycleWorld is a managed runtime whose lifetime is eight hours and that has no idle end, with the
// node's idle stop off, so that only the lifetime ends a host.
func recycleWorld(t *testing.T) (*hostWorld, *coding.Module) {
	t.Helper()
	return unkeptWorld(t, provision.Capabilities{MaxLifetime: 8 * time.Hour}, withAuth(), func(d *coding.Deps) { d.IdleStop = -1 })
}

// toLifetime moves the clock to d before the host's lifetime ends and sweeps.
func (h *hostWorld) toLifetime(m *coding.Module, before time.Duration) {
	h.t.Helper()
	created := h.row("p.w1").Host.CreatedAt
	h.clock.Advance(created.Add(8*time.Hour - before).Sub(h.clock.Now()))
	require.NoError(h.t, m.Reconcile(context.Background()))
}

// A host is saved and recycled before the backend's lifetime ends it: the work is on the branch, the
// host is destroyed by the node, and the next operation rebuilds it.
func TestAHostIsSavedAndRecycledBeforeTheBackendsLifetime(t *testing.T) {
	h, m := recycleWorld(t)
	ref := h.refOf(h.row("p.w1"))
	h.toLifetime(m, 30*time.Minute)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "not before the margin")
	assert.Equal(t, 0, h.d.Saves())

	h.toLifetime(m, 14*time.Minute)
	w := h.row("p.w1")
	assert.Equal(t, coding.HostStopped, w.Host.State)
	assert.Contains(t, w.Host.Reason, "before the backend's maximum lifetime")
	assert.Equal(t, 1, h.d.Saves())
	assert.Contains(t, h.d.RemoteGit("show", coding.SaveBranchOf(w.Session, w.Name)+":work.txt"), "work")
	assert.Equal(t, provision.StateGone, h.stateOf(ref))
	assert.Equal(t, 1, h.prov.Calls(provision.OpDestroy))

	h.d.RestartLosingTree()
	w = h.rebuild(m)
	assert.Equal(t, 2, w.Host.Generation)
	_, text := h.noticeText(m, w)
	assert.Contains(t, text, "never keeps a host's disk")
	read, err := h.callAs(m, "p.w1", "rd", "read", map[string]any{"path": "work.txt"})
	require.NoError(t, err)
	require.Nil(t, read.Error, "%+v", read.Error)
	// the new host has its own lifetime
	assert.True(t, h.row("p.w1").Host.CreatedAt.After(w.Host.CreatedAt.Add(-time.Second)))
}

// A running process defers the recycle to the last safe moment, and then the host is saved and ended,
// its processes ended for the save as a close ends them.
func TestARunningProcessDefersARecycleToTheLastSafeMoment(t *testing.T) {
	h, m := recycleWorld(t)
	h.start(m, "p.w1", "sleep 600")
	h.toLifetime(m, 14*time.Minute)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "a process is running")
	assert.Equal(t, 0, h.d.Saves())
	h.toLifetime(m, 10*time.Minute)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.d.Saves())

	h.toLifetime(m, 2*time.Minute) // past the last safe moment
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State, "the last safe moment: nothing waits past it")
	assert.Equal(t, 1, h.d.Saves())
}

// A call in flight defers the recycle, and it is done when the call's bound is out.
func TestACallInFlightDefersARecycle(t *testing.T) {
	h, m := recycleWorld(t)
	h.toLifetime(m, 18*time.Minute)
	_, err := h.callAs(m, "p.w1", "c1", "status", map[string]any{}) // in flight for its bound
	require.NoError(t, err)
	h.clock.Advance(2 * time.Minute) // past the soft time, inside the call's bound
	require.NoError(t, m.Reconcile(context.Background()))
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.d.Saves())
	h.clock.Advance(5 * time.Minute)
	require.NoError(t, m.Reconcile(context.Background()))
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	assert.Equal(t, 1, h.d.Saves())
}

// A recycle whose save fails keeps the host up and is tried again, until the backend's own lifetime ends
// the host: a loss, told in the words of what the backend did.
func TestABackendThatEndsTheHostBeforeItWasSavedIsALossToldAsOne(t *testing.T) {
	h, m := recycleWorld(t)
	for i := 0; i < 20; i++ {
		h.d.FailNextSave(daemontest.Refusal{Code: "conflict.git", Reason: "the remote moved", Now: "kept", Next: "merge", Retry: "no"})
	}
	h.toLifetime(m, 14*time.Minute)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
	// the backend ends it
	h.toLifetime(m, -time.Minute)
	w := h.row("p.w1")
	assert.Equal(t, coding.HostLost, w.Host.State)
	assert.Contains(t, w.Host.Reason, "maximum lifetime")
	h.d.RestartLosingTree()
	w = h.rebuild(m)
	_, text := h.noticeText(m, w)
	assert.Contains(t, text, "never been saved", "what was and was not saved is told: nothing was")
}

// The crash points of save-and-end: each leaves the row so that another node's sweep finishes it, and
// the host is destroyed once the row says so, never before the save.
func TestACrashAtAnyPointOfSaveAndEndLeavesTheHostForAnotherNodeToFinish(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		arm      func(h *hostWorld, st *crashStore)
		saves    int
		afterRow coding.HostState // what the row says after the crash
		hostWas  provision.State  // what the provisioner says after the crash
	}{
		"after the save, before the row is swapped":          {arm: func(h *hostWorld, st *crashStore) { st.failSetHostAt(2) }, saves: 2, afterRow: coding.HostOpen, hostWas: provision.StateRunning},
		"after the row is swapped, before the destroy":       {arm: func(h *hostWorld, st *crashStore) { h.prov.FailNext(provision.OpDestroy) }, saves: 1, afterRow: coding.HostStopped, hostWas: provision.StateRunning},
		"after the destroy, before its reply":                {arm: func(h *hostWorld, st *crashStore) { h.prov.FailNextAfterApply(provision.OpDestroy) }, saves: 1, afterRow: coding.HostStopped, hostWas: provision.StateGone},
		"after the destroy, before the row forgets the host": {arm: func(h *hostWorld, st *crashStore) { st.failSetHostAt(4) }, saves: 1, afterRow: coding.HostStopped, hostWas: provision.StateGone},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h, _ := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
			st := &crashStore{Store: h.store}
			a := h.nodeTuned("node-c", func(d *coding.Deps) { d.Store = st })
			b := h.nodeTuned("node-b", nil)
			ref := h.refOf(h.row("p.w1"))
			c.arm(h, st)
			h.clock.Advance(coding.DefaultIdleStop + time.Minute)
			require.NoError(t, a.Reconcile(ctx), "a host that cannot be moved on is logged, and the pass goes on")
			assert.Equal(t, c.afterRow, h.row("p.w1").Host.State, "where the crash left the row")
			assert.Equal(t, c.hostWas, h.stateOf(ref), "where it left the host")
			if c.afterRow == coding.HostOpen {
				assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy), "nothing is destroyed before the row says so")
			}

			h.clock.Advance(10 * time.Minute) // the first node's backoff and lease are out
			require.NoError(t, b.Reconcile(ctx))
			w := h.row("p.w1")
			assert.Equal(t, coding.HostStopped, w.Host.State)
			assert.Empty(t, w.Host.ID, "the host is destroyed and forgotten")
			assert.Equal(t, provision.StateGone, h.stateOf(ref))
			assert.Equal(t, c.saves, h.d.Saves())
			assert.True(t, w.Host.NextAt.After(h.clock.Now().Add(24*time.Hour)), "parked")
		})
	}
}

// The same crash points on the lifetime's recycle (it ends the host through the one path).
func TestACrashDuringARecycleLeavesTheHostForAnotherNodeToFinish(t *testing.T) {
	ctx := context.Background()
	h, _ := recycleWorld(t)
	st := &crashStore{Store: h.store}
	a := h.nodeTuned("node-c", func(d *coding.Deps) { d.Store, d.IdleStop = st, -1 })
	b := h.nodeTuned("node-b", func(d *coding.Deps) { d.IdleStop = -1 })
	ref := h.refOf(h.row("p.w1"))
	h.prov.FailNext(provision.OpDestroy)
	created := h.row("p.w1").Host.CreatedAt
	h.clock.Advance(created.Add(8*time.Hour - 14*time.Minute).Sub(h.clock.Now()))
	require.NoError(t, a.Reconcile(ctx))
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	assert.Equal(t, provision.StateRunning, h.stateOf(ref))
	h.clock.Advance(10 * time.Minute)
	require.NoError(t, b.Reconcile(ctx))
	assert.Empty(t, h.row("p.w1").Host.ID)
	assert.Equal(t, provision.StateGone, h.stateOf(ref))
	assert.Equal(t, 1, h.d.Saves())
}

// An operation that arrives while the node saves a host to end it keeps the host: the end finds it
// used and destroys nothing.
func TestAnOperationRacingTheSaveOfAnUnkeptEndKeepsTheHost(t *testing.T) {
	ctx := context.Background()
	h, a := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	b := h.nodeTuned("node-b", nil)
	hold := h.d.HoldNext("save")
	h.clock.Advance(coding.DefaultIdleStop + time.Minute)
	done := make(chan error, 1)
	go func() { done <- a.Reconcile(ctx) }()
	hold.Wait(t)
	r, err := h.callAs(b, "p.w1", "c1", "status", map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	hold.Release()
	require.NoError(t, <-done)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "used while it was saved")
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
}

// A node whose destroy is slow, and an operation on another node that asks for the host again meanwhile:
// the operation finishes the destroy the row owes (the host's handle is its own, so a late destroy of it can
// never take the next host), builds the next generation, and the slow destroy then lands on a host that
// is not there. The new host is untouched, with its work.
func TestADestroyThatLandsAfterTheRebuildItRacedNeverTakesTheNewHost(t *testing.T) {
	ctx := context.Background()
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	oldRef := h.refOf(h.row("p.w1"))
	gate := &destroyGate{Provisioner: h.prov, entered: make(chan struct{}), release: make(chan struct{})}
	g := h.nodeTuned("node-g", func(d *coding.Deps) { d.Provisioners = map[string]provision.Provisioner{provision.MemoryBackend: gate} })

	h.clock.Advance(coding.DefaultIdleStop + time.Minute)
	done := make(chan error, 1)
	go func() { done <- g.Reconcile(ctx) }()
	<-gate.entered // the row is stopped and proved; the destroy is on its way

	h.d.RestartLosingTree()
	r, err := h.callAs(m, "p.w1", "c1", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	require.Equal(t, coding.CodeHostStarting, r.Error.Code, "an operation asked for a host again")
	require.Equal(t, 2, h.row("p.w1").Host.Generation)
	assert.Equal(t, provision.StateGone, h.stateOf(oldRef), "the operation finished the destroy the row owed, before it built the next")

	w := h.rebuild(m)
	newRef := h.refOf(w)
	assert.NotEqual(t, oldRef, newRef, "a host's handle is its own")

	close(gate.release) // the late destroy lands now, on the old handle
	require.NoError(t, <-done)
	assert.Equal(t, provision.StateRunning, h.stateOf(newRef), "the new host is untouched by the late destroy")
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	read, err := h.callAs(m, "p.w1", "rd", "read", map[string]any{"path": "work.txt"})
	require.NoError(t, err)
	require.Nil(t, read.Error, "%+v", read.Error)
	assert.Contains(t, read.text(t), "work")
}

// A crash between the row's swap to stopped and the destroy leaves a handle the row still owes: an
// operation that comes first finishes that destroy, and never forgets the old host by building over it.
func TestAnOperationFinishesTheDestroyTheRowOwesBeforeItBuildsAgain(t *testing.T) {
	ctx := context.Background()
	h, a := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	oldRef := h.refOf(h.row("p.w1"))
	h.prov.FailNext(provision.OpDestroy)
	h.clock.Advance(coding.DefaultIdleStop + time.Minute)
	require.NoError(t, a.Reconcile(ctx))
	require.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	require.Equal(t, oldRef.ID, h.row("p.w1").Host.ID, "the destroy is owed")
	require.Equal(t, provision.StateRunning, h.stateOf(oldRef))

	h.d.RestartLosingTree()
	code, _ := h.refusal(a, "c0")
	assert.Equal(t, provision.CodeUnavailable, code, "inside the backoff of the destroy that failed the operation is asked to come again")
	assert.Equal(t, provision.StateRunning, h.stateOf(oldRef))
	h.clock.Advance(time.Minute)
	code, _ = h.refusal(a, "c1")
	assert.Equal(t, coding.CodeHostStarting, code)
	assert.Equal(t, provision.StateGone, h.stateOf(oldRef), "the old host is destroyed, not left an orphan")
}

// A session that closes with its work not saved, on a backend that keeps no disk: nothing is called kept.
// The host is left running, the reply says so, the save is tried again with a backoff, and the host is
// destroyed once the save is whole.
func TestACloseWithUnsavedWorkOnABackendThatKeepsNoDiskLeavesTheHostRunning(t *testing.T) {
	ctx := context.Background()
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	ref := h.refOf(h.row("p.w1"))
	h.d.FailNextSave(daemontest.Refusal{Code: "conflict.git", Reason: "the remote moved", Now: "kept", Next: "merge", Retry: "no"})
	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	text := r.text(t)
	assert.Contains(t, text, "keeps no host's disk")
	assert.Contains(t, text, "left running")
	assert.NotContains(t, text, "disk is kept")
	assert.NotContains(t, text, "stopped")
	assert.Equal(t, 0, h.prov.Calls(provision.OpStop), "a stop would have ended the only copy")
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
	assert.Equal(t, provision.StateRunning, h.stateOf(ref))
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Equal(t, coding.StateClosed, h.row("p.w1").State)

	h.clock.Advance(time.Minute)
	require.NoError(t, m.Reconcile(ctx))
	assert.Equal(t, 1, h.d.Saves(), "not tried again at every sweep")
	h.clock.Advance(10 * time.Minute)
	require.NoError(t, m.Reconcile(ctx))
	assert.Equal(t, 2, h.d.Saves())
	assert.Equal(t, provision.StateGone, h.stateOf(ref), "destroyed once the save was whole")
	assert.Equal(t, coding.HostClosed, h.row("p.w1").Host.State)
}

// A recycle at the last safe moment with a process running says so: the rebuilt notice keeps the sentence
// that what changed after the save is lost, and names the call that may or may not have run.
func TestARecycleDoneWithSomethingInUseSaysWhatIsLost(t *testing.T) {
	h, m := recycleWorld(t)
	h.start(m, "p.w1", "sleep 600")
	h.toLifetime(m, 2*time.Minute+30*time.Second) // past the last safe moment
	require.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	h.d.RestartLosingTree()
	w := h.rebuild(m)
	_, text := h.noticeText(m, w)
	assert.Contains(t, text, "last safe moment")
	assert.Contains(t, text, "lost with the host")
	assert.Contains(t, text, "may or may not have run")
}

// A recycle whose save fails is not tried again past the last safe moment: the one attempt there is the
// last, and the backend ends the host.
func TestARecycleRetryIsNeverScheduledPastTheLastSafeMoment(t *testing.T) {
	ctx := context.Background()
	h, m := recycleWorld(t)
	for i := 0; i < 20; i++ {
		h.d.FailNextSave(daemontest.Refusal{Code: "conflict.git", Reason: "the remote moved", Now: "kept", Next: "merge", Retry: "no"})
	}
	h.toLifetime(m, 13*time.Minute) // soft time: first attempt, fails
	assert.Equal(t, 1, h.d.Saves())
	h.toLifetime(m, 10*time.Minute) // not before the retry
	assert.Equal(t, 1, h.d.Saves())
	h.toLifetime(m, 7*time.Minute) // the retry
	assert.Equal(t, 2, h.d.Saves())
	h.toLifetime(m, 5*time.Minute) // the retry is capped at the last safe moment, not 5 minutes on
	assert.Equal(t, 2, h.d.Saves())
	h.toLifetime(m, 3*time.Minute+50*time.Second) // the last safe moment: the last attempt
	assert.Equal(t, 3, h.d.Saves())
	h.clock.Advance(time.Minute)
	require.NoError(t, m.Reconcile(ctx))
	assert.Equal(t, 3, h.d.Saves(), "no attempt after the last: the backend ends the host")
}

// A backend that is the Docker truth behaves as it always did: the same idle stop keeps its disk.
func TestADockerLikeBackendKeepsItsDiskAcrossAnIdleStopAsBefore(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.idle(m)
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
	assert.Equal(t, 1, h.prov.Calls(provision.OpStop))
}
