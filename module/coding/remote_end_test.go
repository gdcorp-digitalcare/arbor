package coding_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/provision"
)

// Ruling 5: a setup sent again with a credential made now (another expiry)
// is the same spec to the daemon, which keeps the credential out of a spec's
// identity (the Workspace module's daemon/setup.go: "no part of the spec's
// identity"): the repeat is answered with the status, not as another spec.
func TestASetupRepeatedWithAnotherCredentialIsTheSameSpec(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	c, err := control.New(control.Config{Endpoint: h.d.URL(), Token: hostToken})
	require.NoError(t, err)
	spec := func(exp time.Time) control.SetupSpec {
		return control.SetupSpec{Remote: "https://git.example.test/app.git", Branch: "arbor/x/y", Author: control.Author{Name: "n", Email: "e@x.invalid"},
			Credential: &control.Credential{Remote: "https://git.example.test/app.git", Token: "tok-1", Operations: []string{control.OpFetch}, ExpiresAt: exp}}
	}
	first, err := c.Setup(ctx, spec(storetestT0()))
	require.NoError(t, err)
	assert.True(t, first.Began)
	again, err := c.Setup(ctx, spec(storetestT0().Add(55*time.Minute)))
	require.NoError(t, err, "another expiry is not another spec")
	assert.False(t, again.Began)
}

func storetestT0() time.Time { return time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC) }

// Ruling 6: the end of a workspace on a host destroys the host (the swap of
// the row first), whatever state the host was in; the work is not saved.
func TestClosingAWorkspaceOnAHostDestroysItsHost(t *testing.T) {
	ctx := context.Background()
	for name, make := range map[string]func(h *hostWorld, a *coding.Module) coding.Workspace{
		"a host being made": func(h *hostWorld, a *coding.Module) coding.Workspace { return h.open(a, "p.w1") },
		"an open host":      func(h *hostWorld, a *coding.Module) coding.Workspace { return h.up(a, "p.w1") },
		"a lost host": func(h *hostWorld, a *coding.Module) coding.Workspace {
			w := h.up(a, "p.w1")
			h.prov.Crash(provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID}, 1)
			h.clock.Advance(2 * time.Hour)
			require.NoError(t, a.Reconcile(ctx))
			return h.row("p.w1")
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHosts(t)
			a := h.node("node-a")
			make(h, a)
			r, err := h.call(a, "p.w1", coding.MethodClose, map[string]any{})
			require.NoError(t, err)
			assert.Nil(t, r.Error)
			assert.Equal(t, "true", string(r.Result["unsaved"]), "the close says the work was not saved")
			require.NotNil(t, r.Fact)
			assert.Equal(t, "true", string(r.Fact.Body["unsaved"]))
			assert.Contains(t, r.text(t), "not pushed")
			w := h.row("p.w1")
			assert.Equal(t, coding.StateClosed, w.State)
			assert.Equal(t, coding.HostClosed, w.Host.State)
			hosts, err := h.prov.List(ctx)
			require.NoError(t, err)
			assert.Empty(t, hosts, "the host is destroyed")
		})
	}
}

// A session's delete destroys the hosts of its workspaces before it drops
// their rows; a destroy that fails keeps the row and the delete is tried
// again; a session's close destroys them too.
func TestDeletingASessionDestroysItsHostsAndNeverStrandsOne(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.open(a, "p.w2")
	h.prov.FailNext(provision.OpDestroy) // the end's, which is only logged
	h.prov.FailNext(provision.OpDestroy) // and the removal's, which is the error
	err := a.SessionDeleted(ctx, hostRef)
	require.Error(t, err, "a host that could not be destroyed is not forgotten")
	rows, _ := h.store.List(ctx, hostRef.ID)
	assert.Len(t, rows, 2, "the rows are still there to retry from")

	require.NoError(t, a.SessionDeleted(ctx, hostRef))
	rows, _ = h.store.List(ctx, hostRef.ID)
	assert.Empty(t, rows)
	hosts, err := h.prov.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, hosts)

	h2 := newHosts(t)
	b := h2.node("node-a")
	h2.up(b, "p.w1")
	require.NoError(t, b.SessionClosed(ctx, hostRef))
	assert.Equal(t, coding.StateClosed, h2.row("p.w1").State)
	hosts, _ = h2.prov.List(ctx)
	assert.Empty(t, hosts)
}

// A closed workspace on a host is pruned after its keep, with no git on the
// node, and its row marked pruned; nothing is destroyed twice to harm.
func TestAClosedWorkspaceOnAHostIsPrunedAfterItsKeep(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	require.NoError(t, a.SessionClosed(ctx, hostRef))
	n, err := a.Prune(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, n, "kept first")
	h.clock.Advance(coding.DefaultKeep() + time.Hour)
	n, err = a.Prune(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, coding.StatePruned, h.row("p.w1").State)
}

// A turn's checkpoint of a workspace on a host does nothing and says so; it
// is no failure the agent's turn would stop for.
func TestACheckpointOfAWorkspaceOnAHostSaysItDidNothing(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	r, err := h.call(a, "p.w1", coding.MethodCheckpoint, map[string]any{})
	require.NoError(t, err)
	assert.Nil(t, r.Error)
	assert.Equal(t, "false", string(r.Result["checkpointed"]))
}
