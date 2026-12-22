package coding_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/provision"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/arbor/module/coding/storetest"
)

// deafStore and deafProv carry on under a cancelled context, as a stalled
// node's last calls may: what they do shows what the module decided.
type deafStore struct{ *codingmem.Store }

func (s deafStore) SetHost(ctx context.Context, actor string, v int, to coding.HostPlacement) (coding.Workspace, bool, error) {
	return s.Store.SetHost(context.WithoutCancel(ctx), actor, v, to)
}

func (s deafStore) Get(ctx context.Context, actor string) (coding.Workspace, error) {
	return s.Store.Get(context.WithoutCancel(ctx), actor)
}

type deafProv struct {
	provision.Provisioner
	cancel context.CancelFunc
}

// Provision makes the host and then fails as a final refusal would, with the
// node's context done.
func (p deafProv) Provision(ctx context.Context, spec provision.Spec) (provision.Host, error) {
	_, _ = p.Provisioner.Provision(ctx, spec)
	p.cancel()
	return provision.Host{}, provision.SpecConflict(spec.WorkspaceID, "size.cpus")
}

func (p deafProv) Get(ctx context.Context, id string) (provision.Host, error) {
	return p.Provisioner.Get(context.WithoutCancel(ctx), id)
}

func (p deafProv) Destroy(ctx context.Context, ref provision.HostRef) error {
	return p.Provisioner.Destroy(context.WithoutCancel(ctx), ref)
}

// A provisioner's error under a done context is never a final refusal: a
// node that is stopping does not lose and destroy a healthy host.
func TestAnErrorUnderADoneContextNeverLosesTheHost(t *testing.T) {
	h := newHosts(t)
	ctx, cancel := context.WithCancel(context.Background())
	d := h.deps("node-a")
	d.Store = deafStore{h.store}
	d.Provisioners = map[string]provision.Provisioner{provision.MemoryBackend: deafProv{h.prov, cancel}}
	m, err := coding.New(d)
	require.NoError(t, err)
	m.OpenOn(provision.MemoryBackend)
	w := h.open(m, "p.w1")
	require.Error(t, m.Advance(ctx, w))
	assert.Equal(t, coding.HostProvisioning, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
	hosts, _ := h.prov.List(context.Background())
	assert.Len(t, hosts, 1)
}

// G1: a close that cannot destroy the host does not park the row: it stays
// due, owing the destroy, the sweep repeats it with its backoff until it
// succeeds, and the row's host is closed only once the host is gone.
func TestACloseThatCannotDestroyTheHostLeavesTheRowOwingIt(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.prov.FailNext(provision.OpDestroy)
	_, err := h.call(a, "p.w1", coding.MethodClose, map[string]any{})
	require.Error(t, err)
	w := h.row("p.w1")
	assert.Equal(t, coding.HostLost, w.Host.State)
	assert.NotEmpty(t, w.Host.ID, "the handle is kept until the host is gone")
	assert.False(t, w.Host.NextAt.After(h.clock.Now()), "due now")

	h.prov.FailNext(provision.OpDestroy)
	require.NoError(t, a.Reconcile(ctx)) // fails again: backed off
	w = h.row("p.w1")
	assert.Equal(t, coding.HostLost, w.Host.State)
	assert.True(t, w.Host.NextAt.After(h.clock.Now()))

	h.sweep(a)
	w = h.row("p.w1")
	assert.Equal(t, coding.HostClosed, w.Host.State, "closed once the host is gone")
	hosts, _ := h.prov.List(ctx)
	assert.Empty(t, hosts)
	// and the actor's close, tried again, now finishes
	_, err = h.call(a, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, coding.StateClosed, h.row("p.w1").State)
}

// G2: a host made while its workspace ended is destroyed by the node that
// made it, not left behind.
func TestAHostMadeAfterTheWorkspaceEndedIsDestroyed(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	h.open(h.node("node-c"), "p.w1")
	gate := newGated(h.prov, provision.OpProvision)
	a := h.nodeWith("node-a", gate)
	b := h.node("node-b")

	done := make(chan error, 1)
	h.clock.Advance(time.Minute)
	go func() { done <- a.Reconcile(ctx) }()
	<-gate.entered
	_, err := h.call(b, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Equal(t, coding.HostClosed, h.row("p.w1").Host.State)
	close(gate.release)
	require.NoError(t, <-done)

	hosts, err := h.prov.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, hosts, "the host made after the end is destroyed")
	assert.Equal(t, coding.HostClosed, h.row("p.w1").Host.State)
}

// G3: a purge destroys what is left of a session's hosts: a row's, and a host
// no row names any more (found by its label); another session's is left; a
// failure is the purge's error.
func TestAPurgeLeavesNoHostOfTheSession(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	var _ module.SessionPurger = a
	h.up(a, "p.w1")
	spec := func(id, session string) provision.Spec {
		return provision.Spec{WorkspaceID: id, TokenSHA256: tokenHash(hostToken), Labels: map[string]string{coding.LabelSession: session}}
	}
	_, err := h.prov.Provision(ctx, spec("orphan", hostRef.ID))
	require.NoError(t, err)
	_, err = h.prov.Provision(ctx, spec("elsewhere", "another-session"))
	require.NoError(t, err)
	local := storetest.Sample("p.local", hostRef.ID)
	_, _, err = h.store.Create(ctx, local)
	require.NoError(t, err)

	h.prov.FailNext(provision.OpDestroy)
	require.Error(t, a.SessionPurged(ctx, hostRef), "a host that lives is the purge's failure")
	require.NoError(t, a.SessionPurged(ctx, hostRef))
	hosts, _ := h.prov.List(ctx)
	require.Len(t, hosts, 1)
	assert.Equal(t, "another-session", hosts[0].Labels[coding.LabelSession])
	rows, _ := h.store.List(ctx, hostRef.ID)
	require.Len(t, rows, 1, "the local row is as before")
	assert.Equal(t, "p.local", rows[0].Actor)
	require.NoError(t, a.SessionPurged(ctx, hostRef), "idempotent")
}

// failingDestroy is a backend that cannot be reached.
type failingDestroy struct{ provision.Provisioner }

func (failingDestroy) Destroy(context.Context, provision.HostRef) error {
	return provision.Unavailable("the backend is down", nil)
}

// G4: a backend that cannot be reached does not hold up the prune of the rows
// behind it: it is recorded, the pass goes on.
func TestAnUnreachableBackendDoesNotBlockThePrune(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	d := h.deps("node-a")
	d.Provisioners = map[string]provision.Provisioner{provision.MemoryBackend: h.prov, "down": failingDestroy{h.prov}}
	a, err := coding.New(d)
	require.NoError(t, err)
	a.OpenOn(provision.MemoryBackend)

	stuck := storetest.Sample("p.stuck", "p.other")
	stuck.Node, stuck.Clone, stuck.Mirror, stuck.StateDir = "", "", "", ""
	stuck.Host = coding.HostPlacement{Backend: "down", ID: "x", State: coding.HostClosed, Generation: 1, ReadyShown: true, NextAt: h.clock.Now().Add(24 * time.Hour)}
	_, _, err = h.store.Create(ctx, stuck)
	require.NoError(t, err)
	require.NoError(t, h.store.Close(ctx, "p.stuck", h.clock.Now().Add(-time.Hour)))

	h.up(a, "p.w1")
	require.NoError(t, a.SessionClosed(ctx, hostRef))
	h.clock.Advance(coding.DefaultKeep() + 2*time.Hour)
	n, err := a.Prune(ctx)
	require.Error(t, err, "the failure is reported")
	assert.Equal(t, 1, n, "the row behind it was pruned")
	assert.Equal(t, coding.StatePruned, h.row("p.w1").State)
	assert.Equal(t, coding.StateClosed, h.row("p.stuck").State)
}
