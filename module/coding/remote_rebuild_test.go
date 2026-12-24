package coding_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
)

// A host that was lost is built again on the next operation (remote_life.go): a new
// generation, a host provisioned beside the disk the lost one left (which is destroyed
// first), its daemon told the same setup with existing_branch open, and the agent told
// once what its tree is.

// lostHost takes w's open host away as a machine that is gone, and has the sweep find it
// out; the stand-in daemon is a blank one again, as a new host's is.
func (h *hostWorld) lostHost(m *coding.Module) {
	h.t.Helper()
	h.lostHostKept(m)
	// the disk it left held what was not saved: a new host is built after the keep
	h.clock.Advance(coding.DefaultKeep() + time.Hour)
}

// lostHostKept is lostHost with the disk of the lost host still within its keep.
func (h *hostWorld) lostHostKept(m *coding.Module) {
	h.t.Helper()
	w := h.row("p.w1")
	h.prov.Lose(h.refOf(w))
	h.d.RestartLosingTree()
	h.clock.Advance(2 * time.Hour)
	require.NoError(h.t, m.Reconcile(context.Background()))
	require.Equal(h.t, coding.HostLost, h.row("p.w1").Host.State)
}

// rebuilt asks for the host again by an operation and has the sweep build it, to open.
func (h *hostWorld) rebuild(m *coding.Module) coding.Workspace {
	h.t.Helper()
	r, err := h.callAs(m, "p.w1", "rb", "status", map[string]any{})
	require.NoError(h.t, err)
	require.NotNil(h.t, r.Error)
	require.Equal(h.t, coding.CodeHostStarting, r.Error.Code)
	for i := 0; i < 5 && h.row("p.w1").Host.State != coding.HostOpen; i++ {
		h.sweep(m)
		h.ready()
	}
	w := h.row("p.w1")
	require.Equal(h.t, coding.HostOpen, w.Host.State)
	return w
}

// noticeText is what the module answers the actor's notice of the host that is open now.
func (h *hostWorld) noticeText(m *coding.Module, w coding.Workspace) (reply, string) {
	h.t.Helper()
	r, err := h.callAs(m, "p.w1", "n-"+coding.NoticeID(w), coding.MethodHost, map[string]any{"host": "open", "generation": w.Host.Generation, "notice": coding.NoticeID(w)})
	require.NoError(h.t, err)
	require.Nil(h.t, r.Error, "%+v", r.Error)
	return r, r.text(h.t)
}

// A workspace that was saved, whose host was then lost: the new host's tree is the saved
// branch, and the agent is told, once, from what and what is not in it.
func TestALostHostIsBuiltAgainFromTheBranchItsLastSaveLeft(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.idle(m) // saved, and stopped
	require.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	_, err := h.callAs(m, "p.w1", "s1", "status", map[string]any{})
	require.NoError(t, err)
	h.sweep(m) // started again
	require.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	branch := h.row("p.w1").Branch
	savedHead := strings.TrimSpace(h.d.RemoteGit("rev-parse", branch))

	h.lostHost(m)
	w := h.rebuild(m)
	assert.Equal(t, 2, w.Host.Generation, "the next generation")
	var told map[string]any
	for _, q := range h.d.Control().Requests() {
		if q.Method == "PUT" {
			require.NoError(t, json.Unmarshal(q.Body, &told))
		}
	}
	assert.Equal(t, "open", told["existing_branch"], "the host built again is told to open the saved branch")
	assert.Equal(t, 1, h.prov.Calls(provision.OpDestroy), "the disk the lost host left was destroyed, once")
	assert.Len(t, h.hosts(t), 1)

	r, text := h.noticeText(m, w)
	assert.Contains(t, text, "lost and a new one was built")
	assert.Contains(t, text, branch)
	assert.Contains(t, text, savedHead[:7], "the commit the tree opened at")
	assert.Contains(t, text, "Not restored:")
	assert.Contains(t, text, "ignored files")
	assert.Contains(t, text, "processes that are running")
	assert.Equal(t, "true", string(r.Result["rebuilt"]))
	var restored map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(r.Result["restored"], &restored))
	assert.Contains(t, string(restored["head"]), savedHead)
	require.NotNil(t, r.Fact)
	assert.Equal(t, "true", string(r.Fact.Body["rebuilt"]))

	read, err := h.callAs(m, "p.w1", "rd", "read", map[string]any{"path": "work.txt"})
	require.NoError(t, err)
	require.Nil(t, read.Error, "%+v", read.Error)
	assert.Contains(t, read.text(t), "work", "the saved work is in the new host's tree")
}

// A workspace that was never saved and is lost says so plainly, and the new host begins at
// the repository's ref.
func TestAWorkspaceThatWasNeverSavedAndIsLostSaysSo(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.lostHost(m)
	w := h.rebuild(m)
	r, text := h.noticeText(m, w)
	assert.Contains(t, text, "never been saved")
	assert.Contains(t, text, "its work on the lost host is gone")
	assert.Contains(t, text, "default branch")
	assert.NotContains(t, text, "Not restored")
	_, has := r.Result["restored"]
	assert.False(t, has)
	read, err := h.callAs(m, "p.w1", "rd", "read", map[string]any{"path": "work.txt"})
	require.NoError(t, err)
	require.NotNil(t, read.Error, "the work was not on the remote")
}

// A host that ended with its workspace, or one that was never open, is not built again.
func TestAHostThatEndedOrNeverWasOpenIsNotBuiltAgain(t *testing.T) {
	h := newHosts(t)
	m := h.node("node-a")
	h.open(m, "p.w1")
	h.clock.Advance(time.Hour) // past the deadline: lost, never open
	require.NoError(t, m.Reconcile(context.Background()))
	require.Equal(t, coding.HostLost, h.row("p.w1").Host.State)
	r, err := h.callAs(m, "p.w1", "c1", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.NotEqual(t, coding.CodeHostStarting, r.Error.Code, "no host is built for a workspace that never had one")
	assert.Equal(t, 1, h.row("p.w1").Host.Generation)
}

// provNth runs the real Provision and says what a node that died at that point says: the
// nth call fails before it does anything (before) or after it was applied (after).
type provNth struct {
	provision.Provisioner
	n             atomic.Int64
	at            int64
	before, after bool
}

func (p *provNth) Provision(ctx context.Context, spec provision.Spec) (provision.Host, error) {
	c := p.n.Add(1)
	if c == p.at && p.before {
		return provision.Host{}, provision.Unavailable("the node died before it was made", nil)
	}
	h, err := p.Provisioner.Provision(ctx, spec)
	if c == p.at && p.after && err == nil {
		return provision.Host{}, provision.Unavailable("the node died after it was made", nil)
	}
	return h, err
}

// Each crash point of a rebuild: the row swapped to the next generation and nothing more, the
// earlier host's disk destroyed and the new host not made, the new host made and the row not
// told. Another node's sweep finishes each, with one host and no disk left over.
func TestACrashAtAnyPointOfARebuildLeavesTheHostForAnotherNodeToFinish(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct{ before, after bool }{
		"after the row was swapped, before anything was asked":      {},
		"after the earlier disk was destroyed, before the new host": {before: true},
		"after the new host was made, before the row learned it":    {after: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h, m := savingWorld(t, withAuth())
			h.lostHost(m)
			// the operation swaps the row; node-c is the node that then dies
			r, err := h.callAs(m, "p.w1", "rb", "status", map[string]any{})
			require.NoError(t, err)
			require.Equal(t, coding.CodeHostStarting, r.Error.Code)
			require.Equal(t, 2, h.row("p.w1").Host.Generation)
			if c.before || c.after {
				// the conflicting Provision is the first call; the second is the one that dies
				p := &provNth{Provisioner: h.prov, at: 2, before: c.before, after: c.after}
				d := h.deps("node-c")
				d.Provisioners = map[string]provision.Provisioner{provision.MemoryBackend: p}
				d.Secrets = func(context.Context, domain.SecretContext, string) (string, error) {
					return daemontest.MadeUpGitToken, nil
				}
				dead, err := coding.New(d)
				require.NoError(t, err)
				dead.OpenOn(provision.MemoryBackend)
				require.NoError(t, dead.Reconcile(ctx))
				assert.Equal(t, coding.HostProvisioning, h.row("p.w1").Host.State)
				h.clock.Advance(time.Minute)
			}
			b := h.nodeWithSecrets("node-b", daemontest.MadeUpGitToken)
			for i := 0; i < 5 && h.row("p.w1").Host.State != coding.HostOpen; i++ {
				h.sweep(b)
				h.ready()
			}
			w := h.row("p.w1")
			assert.Equal(t, coding.HostOpen, w.Host.State)
			assert.Equal(t, 2, w.Host.Generation)
			assert.Len(t, h.hosts(t), 1, "one host, and no disk of the lost one beside it")
		})
	}
}

// getGate holds the first Get at the door until released.
type getGate struct {
	provision.Provisioner
	entered, release chan struct{}
	used             atomic.Bool
}

func (g *getGate) Get(ctx context.Context, id string) (provision.Host, error) {
	h, err := g.Provisioner.Get(ctx, id)
	if g.used.CompareAndSwap(false, true) {
		close(g.entered)
		<-g.release
	}
	return h, err
}

// A node whose lease lapsed while it was about to destroy the earlier host's disk, and which
// read the row before another node rebuilt the host: its swap of the row loses, and it destroys
// nothing, so the host the other built is not taken.
func TestAStaleNodeNeverDestroysTheHostAnotherBuiltInItsPlace(t *testing.T) {
	ctx := context.Background()
	h, m := savingWorld(t, withAuth())
	h.lostHost(m)
	r, err := h.callAs(m, "p.w1", "rb", "status", map[string]any{})
	require.NoError(t, err)
	require.Equal(t, coding.CodeHostStarting, r.Error.Code)

	gate := &getGate{Provisioner: h.prov, entered: make(chan struct{}), release: make(chan struct{})}
	d := h.deps("node-g")
	d.Provisioners = map[string]provision.Provisioner{provision.MemoryBackend: gate}
	d.Secrets = func(context.Context, domain.SecretContext, string) (string, error) {
		return daemontest.MadeUpGitToken, nil
	}
	g, err := coding.New(d)
	require.NoError(t, err)
	g.OpenOn(provision.MemoryBackend)

	done := make(chan error, 1)
	go func() { done <- g.Reconcile(ctx) }()
	<-gate.entered // the stale node holds the earlier host's handle and the row it read
	h.clock.Advance(time.Minute)
	b := h.nodeWithSecrets("node-b", daemontest.MadeUpGitToken)
	for i := 0; i < 5 && h.row("p.w1").Host.State != coding.HostOpen; i++ {
		h.sweep(b)
		h.ready()
	}
	require.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	destroys := h.prov.Calls(provision.OpDestroy)
	close(gate.release)
	require.NoError(t, <-done)
	assert.Equal(t, destroys, h.prov.Calls(provision.OpDestroy), "the stale node destroyed nothing")
	assert.Len(t, h.hosts(t), 1)
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
}

// The notice of a host built again says so once: an idle stop and a start of the same generation
// afterwards says nothing of a loss, and a workspace that was never saved says it was not, only
// at the rebuild.
func TestTheAgentIsToldOfARebuildOnceAndNotAgainAfterARestart(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.lostHost(m)
	w := h.rebuild(m)
	_, text := h.noticeText(m, w)
	assert.Contains(t, text, "lost and a new one was built")

	h.idle(m) // stopped
	require.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	_, err := h.callAs(m, "p.w1", "again", "status", map[string]any{})
	require.NoError(t, err)
	h.sweep(m) // started again, the same generation
	w2 := h.row("p.w1")
	require.Equal(t, coding.HostOpen, w2.Host.State)
	require.Equal(t, w.Host.Generation, w2.Host.Generation)
	r, err := h.callAs(m, "p.w1", "n2", coding.MethodHost, map[string]any{"host": "open", "generation": w2.Host.Generation, "notice": coding.NoticeID(w2)})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	_, rebuilt := r.Result["rebuilt"]
	assert.False(t, rebuilt, "a restart says nothing of a loss")
	assert.NotContains(t, r.text(t), "lost")
	assert.NotContains(t, r.text(t), "never been saved")
}

// The message of a rebuild says that what was changed after the last save is gone, and says
// when it was saved where the daemon says so.
func TestTheRebuiltMessageSaysWorkAfterTheSaveIsGone(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.idle(m)
	_, err := h.callAs(m, "p.w1", "s1", "status", map[string]any{})
	require.NoError(t, err)
	h.sweep(m)
	h.lostHost(m)
	w := h.rebuild(m)
	_, text := h.noticeText(m, w)
	assert.Contains(t, text, "Anything changed after that save, committed or not, is not in this tree")
	assert.Contains(t, text, "as it was saved at")
}

// A host lost with its disk holding work no save carried is not replaced while the disk is kept:
// the refusal says where the work may be recovered from, and nothing is destroyed; after the keep a
// new host is built.
func TestALostHostWhoseDiskHoldsUnsavedWorkIsNotRebuiltWithinItsKeep(t *testing.T) {
	h, m := savingWorld(t, coding.Repo{Auth: "secret:gh", Push: coding.PushNone})
	h.lostHostKept(m)
	r, err := h.callAs(m, "p.w1", "rb", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.NotEqual(t, coding.CodeHostStarting, r.Error.Code)
	assert.Contains(t, r.Error.Reason, "holds work that was never saved")
	assert.Contains(t, r.Error.Reason, "provisioner memory, host ")
	assert.Contains(t, r.Error.Reason, "can be rebuilt from its last save")
	assert.NotContains(t, r.Error.Reason, "operator")
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
	assert.Equal(t, 1, h.row("p.w1").Host.Generation)

	h.clock.Advance(coding.DefaultKeep() + time.Hour)
	w := h.rebuild(m)
	assert.Equal(t, 2, w.Host.Generation)
}

// A host that is started again and misses its deadline goes back to stopped with its disk, tells
// the actor, and the next operation tries the start again: nothing is lost or destroyed, where a
// workspace that may not push has nothing but the disk.
func TestARestartThatMissesItsDeadlineLeavesTheHostStoppedAndTheWorkThere(t *testing.T) {
	h, m := savingWorld(t, coding.Repo{Auth: "secret:gh", Push: coding.PushNone})
	ref := h.refOf(h.row("p.w1"))
	h.idle(m)
	require.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	h.prov.SetUnavailable(true) // the backend is down
	r, err := h.callAs(m, "p.w1", "c1", "status", map[string]any{})
	require.NoError(t, err)
	require.Equal(t, coding.CodeHostStarting, r.Error.Code)
	h.sweep(m)
	h.clock.Advance(coding.DefaultProvisionDeadline + time.Minute)
	require.NoError(t, m.Reconcile(context.Background()))
	h.prov.SetUnavailable(false)
	w := h.row("p.w1")
	assert.Equal(t, coding.HostStopped, w.Host.State, "back to stopped, not lost")
	assert.Contains(t, w.Host.Reason, "did not come up")
	h.sweep(m) // the actor is told (as lost), and the host is stopped again
	posts := h.poster.seen()
	assert.Equal(t, "lost", posts[len(posts)-1]["host"])
	assert.True(t, h.prov.HasDisk(ref))
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))

	// the next operation starts it again, and the work is still there
	r, err = h.callAs(m, "p.w1", "c2", "status", map[string]any{})
	require.NoError(t, err)
	require.Equal(t, coding.CodeHostStarting, r.Error.Code)
	h.sweep(m)
	require.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Equal(t, "work\n", readFile(t, h.d.Root(), "work.txt"))
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
}

// A host that will not build is not given a new generation by every operation.
func TestAHostThatDoesNotComeUpIsNotRebuiltAtEveryOperation(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.lostHost(m)
	r, err := h.callAs(m, "p.w1", "rb1", "status", map[string]any{})
	require.NoError(t, err)
	require.Equal(t, coding.CodeHostStarting, r.Error.Code)
	h.clock.Advance(coding.DefaultProvisionDeadline + time.Minute)
	require.NoError(t, m.Reconcile(context.Background())) // not ready by its deadline: lost, never open
	require.Equal(t, coding.HostLost, h.row("p.w1").Host.State)
	gen := h.row("p.w1").Host.Generation
	r, err = h.callAs(m, "p.w1", "rb2", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.NotEqual(t, coding.CodeHostStarting, r.Error.Code)
	assert.Contains(t, r.Error.Reason, "no sooner than")
	assert.Equal(t, gen, h.row("p.w1").Host.Generation, "no new generation")
	h.clock.Advance(6 * time.Minute)
	r, err = h.callAs(m, "p.w1", "rb3", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeHostStarting, r.Error.Code, "after the wait, another is tried")
}

// Two operations on a lost host at once: the one held before its swap finds the other's host
// being built and goes on with it; one generation is built, not two.
func TestTwoOperationsOnALostHostAtOnceBuildOneHost(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.lostHost(m)
	gate := newGated(h.prov, provision.OpStatus) // the slow node is held in its look at the lost disk
	a := h.nodeWith("node-a2", gate)
	type out struct {
		r   reply
		err error
	}
	first := make(chan out, 1)
	go func() { r, err := h.callAs(a, "p.w1", "slow", "status", map[string]any{}); first <- out{r, err} }()
	<-gate.entered
	b := h.nodeWithSecrets("node-b", daemontest.MadeUpGitToken)
	r, err := h.callAs(b, "p.w1", "fast", "status", map[string]any{})
	require.NoError(t, err)
	require.Equal(t, coding.CodeHostStarting, r.Error.Code)
	for i := 0; i < 5 && h.row("p.w1").Host.State != coding.HostOpen; i++ {
		h.sweep(b)
		h.ready()
	}
	require.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	close(gate.release)
	o := <-first
	require.NoError(t, o.err)
	assert.Equal(t, 2, h.row("p.w1").Host.Generation, "one generation was built")
	// the slow operation found the host open and ran on it
	assert.True(t, o.r.Error == nil || o.r.Error.Code != coding.CodeHostStarting, "%+v", o.r.Error)
	assert.Len(t, h.hosts(t), 1)
}
