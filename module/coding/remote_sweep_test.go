package coding_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/provision"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/store/memory"
)

// The orphan sweep (remote_sweep.go): a host the provisioner lists that no
// workspace claims is destroyed after a grace period.

func (h *hostWorld) hostFor(t *testing.T, workspace string, labels map[string]string) provision.HostRef {
	t.Helper()
	env, err := h.node("env").Environment(context.Background())
	require.NoError(t, err)
	l := map[string]string{coding.LabelSession: hostRef.ID, coding.LabelEnvironment: env}
	for k, v := range labels {
		if v == "" {
			delete(l, k)
			continue
		}
		l[k] = v
	}
	host, err := h.prov.Provision(context.Background(), provision.Spec{WorkspaceID: workspace, TokenSHA256: tokenHash(hostToken), Labels: l})
	require.NoError(t, err)
	return host.Ref
}

// orphanPasses is a pass of the sweep, the grace, and a pass again: a host is destroyed only when
// seen an orphan on two passes at least the grace apart.
func (h *hostWorld) orphanPasses(m *coding.Module) error {
	first := m.SweepOrphans(context.Background())
	h.clock.Advance(coding.DefaultOrphanGrace + time.Minute)
	if err := m.SweepOrphans(context.Background()); err != nil {
		return err
	}
	return first
}

func (h *hostWorld) alive(ref provision.HostRef) bool {
	for _, i := range h.hosts(h.t) {
		if i.Ref == ref {
			return true
		}
	}
	return false
}

// A host whose workspace row is gone is destroyed, but not before the grace:
// the window in which a Provision completes after its row moved on is that long.
func TestAHostWithNoWorkspaceIsDestroyedOnlyAfterTheGrace(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	ref := h.hostFor(t, "p.gone", nil)

	require.NoError(t, a.SweepOrphans(ctx))
	assert.True(t, h.alive(ref), "a host just made is not an orphan yet")
	h.clock.Advance(coding.DefaultOrphanGrace - time.Minute)
	require.NoError(t, a.SweepOrphans(ctx))
	assert.True(t, h.alive(ref))
	h.clock.Advance(2 * time.Minute)
	require.NoError(t, a.SweepOrphans(ctx))
	assert.False(t, h.alive(ref))
	assert.Contains(t, h.logs.String(), "no workspace claims was destroyed")
	require.NoError(t, a.SweepOrphans(ctx), "a pass over nothing is no error")
}

// What a row claims is never destroyed, however old the host: an open one, one
// still being made whose row has not learned its handle, and a stopped one kept
// for the workspace's keep.
func TestTheSweepLeavesWhatARowClaims(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	up := h.up(a, "p.w1")
	h.open(a, "p.w2") // provisioning, no handle yet
	late := h.hostFor(t, "p.w2", map[string]string{coding.LabelGeneration: "1"})
	h.clock.Advance(3 * coding.DefaultOrphanGrace)
	require.NoError(t, a.SweepOrphans(ctx))
	assert.True(t, h.alive(provision.HostRef{Backend: up.Host.Backend, ID: up.Host.ID}))
	assert.True(t, h.alive(late), "a host a row will adopt is not an orphan")
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
}

// A host that a closed row still lists is a leak, the window of a Provision that
// completed after the row's end: destroyed after the grace.
func TestAHostOfAClosedRowIsDestroyedAfterTheGrace(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	_, err := h.call(a, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Equal(t, coding.HostClosed, h.row("p.w1").Host.State)
	require.Empty(t, h.hosts(t))
	ref := h.hostFor(t, "p.w1", nil) // the late Provision

	require.NoError(t, h.orphanPasses(a))
	assert.False(t, h.alive(ref))
}

// A host of an earlier generation than its workspace's row is the disk a rebuild left.
func TestAHostOfAnEarlierGenerationIsDestroyed(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	w := h.up(a, "p.w1")
	ref := provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID}
	// the host the provisioner made for generation 1 carries its label
	require.NoError(t, h.orphanPasses(a))
	require.True(t, h.alive(ref), "its own generation is its row's")

	next := w.Host
	next.Generation = 2
	_, swapped, err := h.store.SetHost(ctx, "p.w1", w.Host.Version, next)
	require.NoError(t, err)
	require.True(t, swapped)
	require.NoError(t, h.orphanPasses(a))
	assert.False(t, h.alive(ref), "the row moved to generation 2: the host of generation 1 is the earlier one")
}

// A disk a lost host left is a host to the provisioner and follows the same rules.
func TestADiskOnlyHostWithNoWorkspaceIsDestroyed(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	ref := h.hostFor(t, "p.gone", nil)
	h.prov.Lose(ref)
	require.True(t, h.prov.HasDisk(ref))
	require.NoError(t, h.orphanPasses(a))
	assert.False(t, h.prov.HasDisk(ref))
}

// A backend that cannot be listed never blocks the others, and the failure is
// the pass's error, said in the log.
func TestAnUnreachableBackendDoesNotBlockTheOthers(t *testing.T) {
	h := newHosts(t)
	ref := h.hostFor(t, "p.gone", nil)
	d := h.deps("node-a")
	down := provision.NewMemory(h.clock)
	down.SetUnavailable(true)
	d.Provisioners = map[string]provision.Provisioner{"a-down": down, provision.MemoryBackend: h.prov}
	a, err := coding.New(d)
	require.NoError(t, err)
	require.Error(t, h.orphanPasses(a))
	assert.False(t, h.alive(ref), "the reachable backend was swept")
	assert.Contains(t, h.logs.String(), "a-down")
}

// One pass destroys at most a batch, so a node pointed at the wrong database (no
// row at all) cannot take every host in one pass; the next pass goes on.
func TestOnePassOfTheSweepDestroysABatchAtMost(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	for i := 0; i < 60; i++ {
		h.hostFor(t, "p.gone-"+strconv.Itoa(i), nil)
	}
	require.NoError(t, h.orphanPasses(a))
	assert.Equal(t, 10, len(h.hosts(t)), fmt.Sprint("left after the first pass that destroys"))
	require.NoError(t, a.SweepOrphans(ctx))
	assert.Empty(t, h.hosts(t))
}

// listGate holds the at-th List at the door until released.
type listGate struct {
	provision.Provisioner
	entered chan struct{}
	release chan struct{}
	n       atomic.Int64
	at      int64
}

func (g *listGate) List(ctx context.Context) ([]provision.HostInfo, error) {
	infos, err := g.Provisioner.List(ctx)
	if g.n.Add(1) == g.at {
		close(g.entered)
		<-g.release
	}
	return infos, err
}

// Two nodes sweep at once: the one that read the listing first is held while the
// other destroys what is listed; its own destroy is of a host that is gone, which
// is not an error, and nothing else is touched.
func TestTwoNodesSweepingTheSameOrphanDestroyItOnceWithoutHarm(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	keep := h.up(h.node("node-c"), "p.w1")
	orphan := h.hostFor(t, "p.gone", nil)
	gate := &listGate{Provisioner: h.prov, entered: make(chan struct{}), release: make(chan struct{}), at: 2}
	a := h.nodeWith("node-a", gate)
	b := h.node("node-b")
	require.NoError(t, a.SweepOrphans(ctx)) // both have seen it an orphan
	require.NoError(t, b.SweepOrphans(ctx))
	h.clock.Advance(coding.DefaultOrphanGrace + time.Minute)

	done := make(chan error, 1)
	go func() { done <- a.SweepOrphans(ctx) }()
	<-gate.entered
	require.NoError(t, b.SweepOrphans(ctx))
	require.False(t, h.alive(orphan))
	close(gate.release)
	require.NoError(t, <-done)
	assert.True(t, h.alive(provision.HostRef{Backend: keep.Host.Backend, ID: keep.Host.ID}), "the claimed host is untouched")
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
}

// A node of another database, or an empty one, on the same provisioner and scope destroys nothing
// of the first's however long it looks, and says once that it left them alone; a host with no
// environment label is never touched either.
func TestANodeOfAnotherEnvironmentDestroysNothingOfThisOnes(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	first := h.node("node-a")
	up := h.up(first, "p.w1")
	theirs := h.hostFor(t, "p.other", nil)
	bare := h.hostFor(t, "p.bare", map[string]string{coding.LabelEnvironment: ""})

	d := h.deps("node-x")
	d.Store, d.IDs = codingmem.New(), memory.NewIDGen("other") // an empty database
	stranger, err := coding.New(d)
	require.NoError(t, err)
	for i := 0; i < 3; i++ {
		require.NoError(t, h.orphanPasses(stranger))
	}
	assert.True(t, h.alive(provision.HostRef{Backend: up.Host.Backend, ID: up.Host.ID}))
	assert.True(t, h.alive(theirs))
	assert.True(t, h.alive(bare))
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
	assert.Equal(t, 3, strings.Count(h.logs.String(), "is of another environment, or of none"), "once for each host, not once a pass")
	envA, err := first.Environment(ctx)
	require.NoError(t, err)
	envX, err := stranger.Environment(ctx)
	require.NoError(t, err)
	assert.NotEqual(t, envA, envX)
	again, err := h.node("node-b").Environment(ctx)
	require.NoError(t, err)
	assert.Equal(t, envA, again, "every node of a database reads the same environment")
}

// A host seen an orphan once is not destroyed by the pass that sees it again soon after, however
// old the host.
func TestAHostIsDestroyedOnlyAfterTwoPassesTheGraceApart(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	ref := h.hostFor(t, "p.gone", nil)
	h.clock.Advance(24 * time.Hour) // old, whatever its age
	require.NoError(t, a.SweepOrphans(ctx))
	require.NoError(t, a.SweepOrphans(ctx))
	assert.True(t, h.alive(ref), "seen once, and again at once")
	h.clock.Advance(coding.DefaultOrphanGrace + time.Minute)
	require.NoError(t, a.SweepOrphans(ctx))
	assert.False(t, h.alive(ref))
}

// provAfter makes the host and then holds the call, as a node does that has provisioned and not
// yet written what it learned to the row.
type provAfter struct {
	provision.Provisioner
	entered, release chan struct{}
	used             atomic.Bool
}

func (p *provAfter) Provision(ctx context.Context, spec provision.Spec) (provision.Host, error) {
	h, err := p.Provisioner.Provision(ctx, spec)
	if err == nil && p.used.CompareAndSwap(false, true) {
		close(p.entered)
		<-p.release
	}
	return h, err
}

// A sweep that runs while a node has provisioned a host and not yet told its row destroys nothing:
// the row is the host's own, with no handle yet.
func TestASweepRacingAProvisionDestroysNothing(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	h.open(h.node("node-c"), "p.w1")
	gate := &provAfter{Provisioner: h.prov, entered: make(chan struct{}), release: make(chan struct{})}
	a := h.nodeWith("node-a", gate)
	b := h.node("node-b")
	h.clock.Advance(time.Minute)
	done := make(chan error, 1)
	go func() { done <- a.Reconcile(ctx) }()
	<-gate.entered
	require.Empty(t, h.row("p.w1").Host.ID)
	require.NoError(t, h.orphanPasses(b)) // past any grace, twice
	require.Len(t, h.hosts(t), 1, "the host nobody has told the row about is not an orphan")
	close(gate.release)
	require.NoError(t, <-done)
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
	assert.NotEmpty(t, h.row("p.w1").Host.ID)
}

// A node that holds no provisioner is asked nothing, and a node with one that
// has hosts only of its rows destroys none.
func TestTheSweepOfANodeWithNothingToSweepDoesNothing(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	require.NoError(t, h.orphanPasses(a))
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
}

// The purge of a session that never had a workspace on a host asks no
// provisioner anything, so a backend that is down fails no ordinary purge or
// delete; one that had a workspace on a host lists its backend by label.
func TestAPurgeAsksNoProvisionerOfASessionThatNeverHadAHost(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.prov.SetUnavailable(true)
	require.NoError(t, a.SessionPurged(ctx, hostRef), "no rows at all")
	require.NoError(t, a.SessionDeleted(ctx, hostRef))
	h.prov.SetUnavailable(false)
	assert.Equal(t, 0, h.prov.Calls(provision.OpList), "not one provisioner call")
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))

	// a session with only a local workspace is an ordinary one too
	_, _, err := h.store.Create(ctx, storetest.Sample("p.local", hostRef.ID))
	require.NoError(t, err)
	h.prov.SetUnavailable(true)
	require.NoError(t, a.SessionPurged(ctx, hostRef))
	h.prov.SetUnavailable(false)
	assert.Equal(t, 0, h.prov.Calls(provision.OpList))
}

// A session that had a workspace on a host asks its backend, once, for what is
// left under its label, at its delete and at its purge, and a backend that is
// down fails that call, which is tried again.
func TestADeleteAndAPurgeOfASessionThatHadAHostListItsBackendOnly(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	left := h.hostFor(t, "p.left", nil)
	h.prov.SetUnavailable(true)
	require.Error(t, a.SessionDeleted(ctx, hostRef), "a backend that is down fails the call that asked of it")
	h.prov.SetUnavailable(false)
	require.NoError(t, a.SessionDeleted(ctx, hostRef))
	assert.False(t, h.alive(left), "what was left under the session's label is destroyed")
	assert.Positive(t, h.prov.Calls(provision.OpList))
}

// The environment's id is the store's own: the sweep and the open write no approval row, and no
// row of any other kind than the one the store keeps for it.
func TestTheEnvironmentIsNotAnApprovalRow(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	require.NoError(t, h.orphanPasses(a))
	env, err := a.Environment(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, env)
	for _, session := range []string{"environment", hostRef.ID, ""} {
		for _, key := range []string{"id", "environment", env} {
			_, ok, err := h.store.Approval(ctx, session, key)
			require.NoError(t, err)
			assert.False(t, ok, "no approval of session %q key %q", session, key)
		}
	}
	rows, err := h.store.List(ctx, "environment")
	require.NoError(t, err)
	assert.Empty(t, rows)
	assert.Equal(t, 0, h.store.ApprovalCount(), "the open and the sweep wrote no approval of any session")
}
