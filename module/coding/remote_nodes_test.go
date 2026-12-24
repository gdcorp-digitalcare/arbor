package coding_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/arbor/module/coding/storetest"
)

// A move is made once when two nodes read the same row: the compare-and-set
// on its version lets one swap, and the loser does nothing more with the
// row it read.
func TestTwoNodesThatReadTheSameRowMoveItOnce(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a, b := h.node("node-a"), h.node("node-b")
	h.begin(a, "p.w1")
	h.ready()
	stale := h.row("p.w1") // provisioning, its daemon ready
	h.sweep(a)             // node-a opens it and tells the actor
	require.Len(t, h.poster.seen(), 1)

	require.NoError(t, b.Advance(ctx, stale))
	assert.Len(t, h.poster.seen(), 1, "the loser of the compare-and-set does nothing more")
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
}

// Two nodes that both owe the notice at once: exactly one claims it (run
// under -race).
func TestTwoNodesRacingTheSameRowPostTheNoticeOnce(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a, b := h.node("node-a"), h.node("node-b")
	h.begin(a, "p.w1")
	h.ready()
	h.poster.fail = assert.AnError // the pass that opens the host dies before it posts
	h.sweep(a)
	h.poster.fail = nil
	h.clock.Advance(time.Minute)
	owed := h.row("p.w1")
	require.Equal(t, coding.HostOpen, owed.Host.State)
	require.False(t, owed.Host.ReadyShown)

	var wg sync.WaitGroup
	for _, m := range []*coding.Module{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = m.Advance(ctx, owed)
		}()
	}
	wg.Wait()
	assert.Len(t, h.poster.seen(), 1)
	assert.True(t, h.row("p.w1").Host.ReadyShown)
}

// A node's lease keeps the others off a row until it lapses by the clock:
// a node that took the row and died is waited out, not raced.
func TestALeaseKeepsAnotherNodeOffTheRowUntilItLapses(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a, b := h.node("node-a"), h.node("node-b")
	h.begin(a, "p.w1")
	h.ready()
	h.clock.Advance(time.Minute)

	held, err := h.store.Attend(ctx, "p.w1", "node-a", h.clock.Now(), h.clock.Now().Add(30*time.Second))
	require.NoError(t, err)
	require.True(t, held)
	require.NoError(t, b.Reconcile(ctx))
	assert.Equal(t, coding.HostProvisioning, h.row("p.w1").Host.State, "the other node's lease holds")

	h.clock.Advance(31 * time.Second)
	require.NoError(t, b.Reconcile(ctx))
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Len(t, h.poster.seen(), 1)
}

// What a node refuses and what it is not configured to do.
func TestARemoteOpenIsRefusedWhatAHostCannotHonour(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		set  func(c *coding.Config)
		keys []string
	}{
		"check":   {func(c *coding.Config) { c.Check = map[string]string{"go": "go vet"} }, []string{"coding.check"}},
		"browser": {func(c *coding.Config) { c.Browser = "on" }, []string{"coding.browser"}},
		"all": {func(c *coding.Config) {
			c.Browser, c.Check = "on", map[string]string{"go": "x"}
		}, []string{"coding.browser", "coding.check"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHosts(t)
			c.set(&h.set.s)
			_, err := h.node("node-a").Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
			require.True(t, domain.HasCode(err, coding.CodeRemotePolicy), "%v", err)
			var fields []string
			for _, d := range domain.As(err).Details {
				fields = append(fields, d.Field)
			}
			assert.ElementsMatch(t, c.keys, fields)
			assert.Equal(t, 0, h.prov.Calls(provision.OpProvision), "nothing was asked of the provisioner")
			ws, _ := h.store.List(ctx, hostRef.ID)
			assert.Empty(t, ws, "a refused open writes no row")
		})
	}
	t.Run("a local clone", func(t *testing.T) {
		h := newHosts(t)
		h.set.s.Workspace = &coding.WorkspaceSection{Local: "/somewhere"}
		_, err := h.node("node-a").Open(ctx, hostRef, "p.w1", coding.OpenInput{Local: true})
		assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	})
}

// A node that was not given what a host needs refuses the open with
// unavailable.workspace_remote, and no configuration selects a remote
// workspace: the same node without the tests' option opens locally.
func TestAnUnconfiguredNodeCannotPlaceAWorkspaceOnAHost(t *testing.T) {
	ctx := context.Background()
	for name, edit := range map[string]func(d *coding.Deps){
		"no host token":  func(d *coding.Deps) { d.HostToken = nil },
		"no dial":        func(d *coding.Deps) { d.Dial = nil },
		"no provisioner": func(d *coding.Deps) { d.Provisioners = nil },
		"no poster":      func(d *coding.Deps) { d.Post = nil },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHosts(t)
			d := h.deps("node-a")
			edit(&d)
			m, err := coding.New(d)
			require.NoError(t, err)
			m.OpenOn(provision.MemoryBackend)
			_, err = m.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
			assert.True(t, domain.HasCode(err, coding.CodeRemote), "%v", err)
			assert.False(t, domain.IsRetryable(err))
		})
	}
	t.Run("nothing selects it", func(t *testing.T) {
		h := newHosts(t)
		m, err := coding.New(h.deps("node-a")) // provisioners, token and dial, and no OpenOn
		require.NoError(t, err)
		_, err = m.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
		require.Error(t, err)
		assert.False(t, domain.HasCode(err, coding.CodeRemote), "a node with no git and no selection opens locally, which it cannot: %v", err)
		assert.True(t, domain.HasCode(err, "unavailable.git"), "%v", err)
		assert.Equal(t, 0, h.prov.Calls(provision.OpProvision))
	})
}

// A node that shares its fleet still opens a workspace on a host: the
// fleet's rule is about trees on a node, and a host has none.
func TestASharedFleetDoesNotRefuseAWorkspaceOnAHost(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	d := h.deps("node-a")
	d.Fleet = func(context.Context) (int, error) { return 2, nil }
	m, err := coding.New(d)
	require.NoError(t, err)
	m.OpenOn(provision.MemoryBackend)
	w, err := m.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
	require.NoError(t, err)
	assert.Equal(t, coding.HostProvisioning, w.Host.State)
}

// The credential of a push is resolved on the node and travels as an
// argument of the call: it reaches the daemon in the call's _meta and is in
// no reply, no error and no log.
func TestAPushCarriesTheCredentialAsAnArgumentOfTheCall(t *testing.T) {
	ctx := context.Background()
	const secret = "ghs_THE-REPOSITORY-TOKEN-0123456789"
	h := newHosts(t)
	d := h.deps("node-a")
	var sawTool string
	var sawMeta map[string]json.RawMessage
	d.Dial = func(context.Context, coding.DaemonAddress) (coding.Daemon, error) {
		return fakeDaemon{call: func(tool string, meta map[string]json.RawMessage) (coding.DaemonResult, error) {
			if tool == "git_push" {
				sawTool, sawMeta = tool, meta
			}
			refusal := `{"code":"conflict.push_refused","reason":"the remote refused the push","now":"nothing was pushed","next":"pull","retry":"no"}`
			return coding.DaemonResult{IsError: true, Structured: json.RawMessage(refusal), Text: refusal}, nil
		}}, nil
	}
	d.Secrets = func(_ context.Context, _ domain.SecretContext, ref string) (string, error) {
		assert.Equal(t, "secret:gh", ref)
		return secret, nil
	}
	m, err := coding.New(d)
	require.NoError(t, err)
	m.OpenOn(provision.MemoryBackend)
	w := storetest.Sample("p.w1", hostRef.ID)
	w.Session, w.App, w.Remote, w.Node, w.Clone, w.Mirror, w.StateDir = hostRef.ID, "fixer", "https://git.example.test/app.git", "", "", "", ""
	w.Policy = json.RawMessage(`{"repo":{"url":"https://git.example.test/app.git","auth":"secret:gh"}}`)
	w.Host = coding.HostPlacement{Backend: provision.MemoryBackend, ID: "host-1", Endpoint: "http://127.0.0.1:9", State: coding.HostOpen,
		Generation: 1, ReadyShown: true, TokenSHA256: tokenHash(hostToken), NextAt: h.clock.Now().Add(time.Hour)}
	_, _, err = h.store.Create(ctx, w)
	require.NoError(t, err)

	r, err := h.call(m, "p.w1", "push", map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, "git_push", sawTool)
	require.Contains(t, sawMeta, remote.MetaCredential, "the credential rode in the call's _meta")
	assert.Contains(t, string(sawMeta[remote.MetaCredential]), secret)
	raw, _ := json.Marshal(r)
	assert.NotContains(t, string(raw), secret)
	assert.NotContains(t, h.logs.String(), secret)

	// a repository without auth sends none: the daemon asks for it
	w2 := w
	w2.Actor, w2.Policy = "p.w2", json.RawMessage(`{"repo":{"url":"https://git.example.test/app.git"}}`)
	_, _, err = h.store.Create(ctx, w2)
	require.NoError(t, err)
	sawMeta = nil
	_, err = h.call(m, "p.w2", "push", map[string]any{})
	require.NoError(t, err)
	assert.NotContains(t, sawMeta, remote.MetaCredential)
}

type fakeDaemon struct {
	call func(tool string, meta map[string]json.RawMessage) (coding.DaemonResult, error)
}

func (f fakeDaemon) Call(_ context.Context, tool string, _ json.RawMessage, meta map[string]json.RawMessage) (coding.DaemonResult, error) {
	return f.call(tool, meta)
}
func (f fakeDaemon) Close() error { return nil }

// Run sweeps the hosts that are due on its tick, on a node that was given
// provisioners, and arms no such timer on a node that was not.
func TestRunSweepsDueHostsOnItsTick(t *testing.T) {
	h := newHosts(t)
	tick := make(chan time.Time, 1)
	d := h.deps("node-a")
	d.ReconcileEvery = 7 * time.Second
	d.After = func(wait time.Duration) <-chan time.Time {
		if wait == 7*time.Second {
			return tick
		}
		return nil
	}
	told := make(chan struct{}, 1)
	h.poster.onPost = func() { told <- struct{}{} }
	m, err := coding.New(d)
	require.NoError(t, err)
	m.OpenOn(provision.MemoryBackend)
	h.begin(m, "p.w1")
	h.ready()
	h.clock.Advance(time.Minute)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	tick <- h.clock.Now()
	select {
	case <-told:
	case <-time.After(10 * time.Second):
		t.Fatal("the sweep did not tell the actor its host is open")
	}
	cancel()
	<-done
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
}
