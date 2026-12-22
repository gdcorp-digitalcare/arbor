package coding_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/host"
	"github.com/loaapp/arbor/module/coding/provision"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/arbor/module/coding/storetest"
)

// gated is a provisioner whose first call of op stops at the door until the
// test lets it through, and may then answer what the test says: a node that
// is slow in the middle of a step, whose lease lapses meanwhile.
type gated struct {
	provision.Provisioner
	op      string
	state   provision.State // when set, the held Status answers it
	entered chan struct{}
	release chan struct{}
	used    atomic.Bool
}

func newGated(p provision.Provisioner, op string) *gated {
	return &gated{Provisioner: p, op: op, entered: make(chan struct{}), release: make(chan struct{})}
}

func (g *gated) hold(op string) bool {
	if op != g.op || !g.used.CompareAndSwap(false, true) {
		return false
	}
	close(g.entered)
	<-g.release
	return true
}

func (g *gated) Status(ctx context.Context, ref provision.HostRef) (provision.HostStatus, error) {
	if g.hold(provision.OpStatus) && g.state != "" {
		return provision.HostStatus{State: g.state}, nil
	}
	return g.Provisioner.Status(ctx, ref)
}

func (g *gated) Provision(ctx context.Context, spec provision.Spec) (provision.Host, error) {
	g.hold(provision.OpProvision)
	return g.Provisioner.Provision(ctx, spec)
}

// nodeWith is a node whose provisioner is p.
func (h *hostWorld) nodeWith(name string, p provision.Provisioner) *coding.Module {
	h.t.Helper()
	d := h.deps(name)
	d.Provisioners = map[string]provision.Provisioner{provision.MemoryBackend: p}
	m, err := coding.New(d)
	require.NoError(h.t, err)
	m.OpenOn(provision.MemoryBackend)
	return m
}

// F1: a node whose lease lapsed in the middle of a step and which read the
// host as gone must not destroy a host that another node has since opened:
// it swaps the row first, loses the swap, and does nothing.
func TestAStaleNodeNeverDestroysAHostAnotherOpened(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	first := h.node("node-c")
	h.begin(first, "p.w1")
	h.ready()
	h.clock.Advance(time.Minute)

	gate := newGated(h.prov, provision.OpStatus)
	gate.state = provision.StateGone // what the slow node reads, wrongly or late
	a := h.nodeWith("node-a", gate)
	b := h.node("node-b")

	done := make(chan error, 1)
	go func() { done <- a.Reconcile(ctx) }()
	<-gate.entered // node-a is inside its step, holding its lease
	h.clock.Advance(time.Minute)
	require.NoError(t, b.Reconcile(ctx))
	require.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "node-b opened the host")
	close(gate.release)
	require.NoError(t, <-done)

	w := h.row("p.w1")
	assert.Equal(t, coding.HostOpen, w.Host.State, "the stale node changed nothing")
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy), "and destroyed nothing")
	hosts, err := h.prov.List(ctx)
	require.NoError(t, err)
	assert.Len(t, hosts, 1)
	assert.Len(t, h.poster.seen(), 1)
}

// A node whose lease lapsed in the middle of Provision, still running and
// finishing, leaves one host and one open row.
func TestALapsedLeaseMidProvisionLeavesOneHost(t *testing.T) {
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
	h.clock.Advance(time.Minute)
	require.NoError(t, b.Reconcile(ctx)) // provisions the same host, tells its setup
	h.ready()
	close(gate.release)
	require.NoError(t, <-done)
	h.sweep(b)

	w := h.row("p.w1")
	assert.Equal(t, coding.HostOpen, w.Host.State)
	hosts, err := h.prov.List(ctx)
	require.NoError(t, err)
	assert.Len(t, hosts, 1)
	assert.Len(t, h.poster.seen(), 1)
}

// F2, F3: a lost row whose notice is delivered and whose host is destroyed
// is parked, not due again, and a hundred of them do not hold up a row that
// is being provisioned.
func TestLostRowsAreSweptOnceAndDoNotStarveANewRow(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	for i := 0; i < 150; i++ {
		w := storetest.Sample(fmt.Sprintf("p.lost%03d", i), hostRef.ID)
		w.Node, w.Clone, w.Mirror, w.StateDir = "", "", "", ""
		w.Host = coding.HostPlacement{Backend: provision.MemoryBackend, State: coding.HostLost, Generation: 1, ReadyShown: true,
			Reason: "the host was lost", NextAt: storetest.T0.Add(-time.Hour), StateAt: storetest.T0.Add(-time.Hour), ActiveAt: storetest.T0.Add(-2 * time.Hour)}
		_, _, err := h.store.Create(ctx, w)
		require.NoError(t, err)
	}
	h.open(a, "p.new")
	require.NoError(t, a.Reconcile(ctx))
	assert.NotEmpty(t, h.row("p.new").Host.ID, "the new row was provisioned in the same pass")

	versions := map[string]int{}
	for i := 0; i < 150; i++ {
		id := fmt.Sprintf("p.lost%03d", i)
		versions[id] = h.row(id).Host.Version
		assert.True(t, h.row(id).Host.NextAt.After(h.clock.Now().Add(24*time.Hour*365)), "a lost row that is told is parked")
	}
	h.clock.Advance(30 * 24 * time.Hour)
	require.NoError(t, a.Reconcile(ctx))
	for id, v := range versions {
		require.Equal(t, v, h.row(id).Host.Version, "%s was swept again", id)
	}
	for _, p := range h.poster.seen() {
		assert.NotContains(t, p["actor"], "p.lost", "a parked row is not told again")
	}
}

// A lost host that held no work is destroyed once, the handle forgotten,
// then parked; the notice is told once.
func TestALostRowIsParkedOnceItsHostIsDestroyedAndTold(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	w := h.begin(a, "p.w1")
	h.prov.Lose(provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID})
	h.sweep(a)
	got := h.row("p.w1")
	require.Equal(t, coding.HostLost, got.Host.State)
	assert.Empty(t, got.Host.ID)
	assert.Equal(t, 1, h.prov.Calls(provision.OpDestroy))
	v := got.Host.Version
	h.clock.Advance(48 * time.Hour)
	require.NoError(t, a.Reconcile(ctx))
	assert.Equal(t, v, h.row("p.w1").Host.Version)
	assert.Equal(t, 1, h.prov.Calls(provision.OpDestroy))
	assert.Len(t, h.poster.seen(), 1)
}

// A failing host backs off by the clock, bounded, and is not looked at again
// at once; a post that keeps failing is retried at its interval, the host
// open and the notice never marked told.
func TestAFailingHostBacksOffAndAPostThatKeepsFailingIsRetriedSparingly(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.begin(a, "p.w1")
	for i := 0; i < 5; i++ {
		h.prov.FailNext(provision.OpStatus)
	}
	h.sweep(a)
	calls := h.prov.Calls(provision.OpStatus)
	assert.True(t, h.row("p.w1").Host.NextAt.After(h.clock.Now()), "the failed pass says when it is next looked at")
	require.NoError(t, a.Reconcile(ctx))
	assert.Equal(t, calls, h.prov.Calls(provision.OpStatus), "not looked at again at once")

	// an open host that has been so a long time and fails again: the cap
	h3 := newHosts(t)
	c := h3.node("node-a")
	h3.up(c, "p.w1")
	h3.clock.Advance(240 * time.Hour)
	h3.prov.FailNext(provision.OpStatus)
	require.NoError(t, c.Reconcile(ctx))
	assert.Equal(t, h3.clock.Now().Add(5*time.Minute), h3.row("p.w1").Host.NextAt, "never past the cap")

	h2 := newHosts(t)
	b := h2.node("node-a")
	h2.begin(b, "p.w1")
	h2.ready()
	h2.poster.fail = assert.AnError
	for i := 0; i < 3; i++ {
		h2.sweep(b)
	}
	w := h2.row("p.w1")
	assert.Equal(t, coding.HostOpen, w.Host.State)
	assert.False(t, w.Host.ReadyShown)
	assert.True(t, w.Host.NextAt.After(h2.clock.Now()))
}

// Run's other ticks run while a host hangs: the sweep is a pass of its own.
func TestAHungHostDoesNotStopRunsOtherTicks(t *testing.T) {
	h := newHosts(t)
	hung := newGated(h.prov, provision.OpProvision)
	watched := make(chan struct{}, 4)
	d := h.deps("node-a")
	d.Store = &countingStore{Store: h.store, closed: watched}
	d.Provisioners = map[string]provision.Provisioner{provision.MemoryBackend: hung}
	d.ReconcileEvery, d.PruneEvery, d.WatchEvery = 7*time.Second, 11*time.Second, 13*time.Second
	ticks := map[time.Duration]chan time.Time{7 * time.Second: make(chan time.Time, 1), 13 * time.Second: make(chan time.Time, 1)}
	d.After = func(w time.Duration) <-chan time.Time { return ticks[w] }
	m, err := coding.New(d)
	require.NoError(t, err)
	m.OpenOn(provision.MemoryBackend)
	h.open(m, "p.w1")
	h.clock.Advance(time.Minute)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	ticks[7*time.Second] <- time.Time{}
	<-hung.entered // the sweep is stuck in Provision
	ticks[13*time.Second] <- time.Time{}
	select {
	case <-watched:
	case <-time.After(10 * time.Second):
		t.Fatal("the watch tick did not run while the sweep was hung")
	}
	close(hung.release)
	cancel()
	<-done
}

type countingStore struct {
	*codingmem.Store
	closed chan struct{}
}

func (s *countingStore) DueWaits(ctx context.Context, now time.Time) ([]host.Wait, error) {
	select {
	case s.closed <- struct{}{}:
	default:
	}
	return s.Store.DueWaits(ctx, now)
}

// frontDoor is a front door that answers every request with status and no refusal.
func frontDoor(t *testing.T, status int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", status) }))
	t.Cleanup(srv.Close)
	return srv.URL
}

// Ruling 3: the front door of a host that is starting answers 401, 403 or
// 404 for a while; none of it loses or destroys the host. The daemon's own
// final refusal does.
func TestADoorThatRefusesWhileTheHostStartsDoesNotLoseIt(t *testing.T) {
	ctx := context.Background()
	for _, status := range []int{401, 403, 404} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			h := newHosts(t)
			a := h.node("node-a")
			h.begin(a, "p.w1")
			h.prov.RouteTo(func(provision.HostRef) string { return frontDoor(t, status) })
			h.sweep(a)
			assert.Equal(t, coding.HostProvisioning, h.row("p.w1").Host.State)
			assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
			hosts, _ := h.prov.List(ctx)
			assert.Len(t, hosts, 1)
		})
	}
	t.Run("the daemon's own refusal is final", func(t *testing.T) {
		h := newHosts(t)
		a := h.node("node-a")
		h.begin(a, "p.w1")
		h.d.Control().Fail("setup.refused", "the remote is not one this host takes")
		h.sweep(a)
		assert.Equal(t, coding.HostLost, h.row("p.w1").Host.State)
		assert.Equal(t, 1, h.prov.Calls(provision.OpDestroy))
	})
}

// Ruling 4: the sandbox and the browser a host cannot be asked for are
// refused at the open, naming the key.
func TestARemoteOpenRefusesTheSandboxAndTheBrowser(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		set func(c *coding.Config)
		key string
	}{
		"sandbox none":     {func(c *coding.Config) { c.Sandbox = "none" }, "coding.sandbox"},
		"sandbox seatbelt": {func(c *coding.Config) { c.Sandbox = "seatbelt" }, "coding.sandbox"},
		"browser":          {func(c *coding.Config) { c.Browser = "on" }, "coding.browser"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHosts(t)
			c.set(&h.set.s)
			_, err := h.node("node-a").Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
			require.True(t, domain.HasCode(err, coding.CodeRemotePolicy), "%v", err)
			assert.Equal(t, c.key, domain.As(err).Details[0].Field)
		})
	}
	t.Run("auto and a credential are fine", func(t *testing.T) {
		h := newHosts(t)
		h.set.s.Sandbox = "auto"
		h.set.s.Repos["app"] = coding.Repo{URL: "https://git.example.test/app.git", Auth: "secret:gh"}
		_, err := h.node("node-a").Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
		require.NoError(t, err)
	})
}

// Ruling 1: the notice is a kind of its own and the module's handler of it
// is idempotent: the same notice twice is the same answer; a duplicate that
// arrives late, a ready after the host was lost and a notice of another
// generation are stale and change nothing.
func TestTheHostNoticeHandlerIsIdempotent(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	open := map[string]any{"host": "open", "generation": 1, "notice": "host-notice:p.w1:1:open"}

	r1, err := h.call(a, "p.w1", coding.MethodHost, open)
	require.NoError(t, err)
	r2, err := h.call(a, "p.w1", coding.MethodHost, open)
	require.NoError(t, err)
	assert.Equal(t, r1, r2, "the same notice answered twice is the same reply")
	assert.NotNil(t, r1.Fact)
	assert.NotEmpty(t, r1.State.Head)
	assert.Equal(t, `"host-notice:p.w1:1:open"`, string(r1.Result["notice"]))

	for name, args := range map[string]map[string]any{
		"an older generation": {"host": "open", "generation": 0, "notice": "n"},
		"a later generation":  {"host": "open", "generation": 2, "notice": "n"},
		"the other state":     {"host": "lost", "generation": 1, "notice": "n"},
	} {
		r, err := h.call(a, "p.w1", coding.MethodHost, args)
		require.NoError(t, err, name)
		assert.Equal(t, "true", string(r.Result["stale"]), name)
		assert.Nil(t, r.Fact, name)
		assert.Empty(t, r.State.Head, name)
	}

	// a ready that arrives after the host was lost
	h.prov.Lose(provision.HostRef{Backend: provision.MemoryBackend, ID: h.row("p.w1").Host.ID})
	h.clock.Advance(2 * time.Hour)
	require.NoError(t, a.Reconcile(ctx))
	require.Equal(t, coding.HostLost, h.row("p.w1").Host.State)
	r, err := h.call(a, "p.w1", coding.MethodHost, open)
	require.NoError(t, err)
	assert.Equal(t, "true", string(r.Result["stale"]))
	assert.Nil(t, r.Fact)
	lost, err := h.call(a, "p.w1", coding.MethodHost, map[string]any{"host": "lost", "generation": 1, "notice": "host-notice:p.w1:1:lost"})
	require.NoError(t, err)
	assert.Contains(t, lost.text(t), "lost")
}

// The hidden-path rule covers what a host answers: a refusal that names a
// path the owner hides says it by number, as the local engine's does, in the
// reply the agent reads.
func TestAHostsRefusalNamesNoHiddenPath(t *testing.T) {
	h := newHosts(t)
	d := h.deps("node-a")
	d.Dial = func(context.Context, coding.DaemonAddress) (coding.Daemon, error) {
		return fakeDaemon{call: func(string, map[string]json.RawMessage) (coding.DaemonResult, error) {
			refusal := `{"code":"auth.forbidden.write","reason":"a hidden path is why","now":"nothing was changed","next":"leave it","retry":"no","details":{"hidden_path":"secrets/customers.csv"}}`
			return coding.DaemonResult{IsError: true, Structured: json.RawMessage(refusal), Text: refusal}, nil
		}}, nil
	}
	m, err := coding.New(d)
	require.NoError(t, err)
	m.OpenOn(provision.MemoryBackend)
	w := storetest.Sample("p.w1", hostRef.ID)
	w.Node, w.Clone, w.Mirror, w.StateDir = "", "", "", ""
	w.Host = coding.HostPlacement{Backend: provision.MemoryBackend, ID: "host-1", Endpoint: "http://127.0.0.1:9", State: coding.HostOpen,
		Generation: 1, ReadyShown: true, TokenSHA256: tokenHash(hostToken), NextAt: h.clock.Now().Add(time.Hour), ActiveAt: h.clock.Now()}
	_, _, err = h.store.Create(context.Background(), w)
	require.NoError(t, err)
	r, err := h.call(m, "p.w1", "write", map[string]any{"path": "secrets/customers.csv", "content": "x"})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	raw, _ := json.Marshal(r)
	assert.NotContains(t, string(raw), "customers.csv")
}
