package coding_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools/mcp"
)

// What a workspace on a host goes through on the node: provisioning to open
// (or lost), driven by the module's sweep over the memory stores, the memory
// provisioner and the stand-in daemon. Two modules over one store are two
// nodes.

const hostToken = "wst_RWS5A-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

var hostRef = module.SessionRef{ID: "p.11aa-0b5c9e2a", App: "fixer"}

// hostPoster is the module's Poster: each post kept, and a fault before or
// after one.
type hostPoster struct {
	mu     sync.Mutex
	posts  []map[string]any
	fail   error
	onPost func()
}

func (p *hostPoster) PostAs(ctx context.Context, s module.SessionRef, actor, id string, payload json.RawMessage) (int64, string, error) {
	return p.post(ctx, s, actor, id, payload)
}

func (p *hostPoster) Post(ctx context.Context, s module.SessionRef, actor string, payload json.RawMessage) (int64, string, error) {
	return p.post(ctx, s, actor, "", payload)
}

func (p *hostPoster) post(_ context.Context, _ module.SessionRef, actor, id string, payload json.RawMessage) (int64, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail != nil {
		return 0, "", p.fail
	}
	var m map[string]any
	_ = json.Unmarshal(payload, &m)
	m["actor"] = actor
	m["id"] = id
	p.posts = append(p.posts, m)
	if p.onPost != nil {
		p.onPost()
	}
	return 1, "m", nil
}

func (p *hostPoster) seen() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]map[string]any(nil), p.posts...)
}

// rwsDaemon is the module's Daemon over tools/mcp's caller.
type rwsDaemon struct{ r *mcp.Remote }

func (d rwsDaemon) Call(ctx context.Context, tool string, args json.RawMessage, meta map[string]json.RawMessage) (coding.DaemonResult, error) {
	m := map[string]any{}
	for k, raw := range meta {
		var x any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&x); err != nil {
			return coding.DaemonResult{}, err
		}
		m[k] = x
	}
	res, err := d.r.Call(ctx, tool, args, m)
	if err != nil {
		return coding.DaemonResult{}, err
	}
	out := coding.DaemonResult{Structured: res.Structured, Text: res.Text, IsError: res.IsError}
	if len(res.Meta) > 0 {
		out.Meta = map[string]json.RawMessage{}
		for k, x := range res.Meta {
			raw, _ := json.Marshal(x)
			out.Meta[k] = raw
		}
	}
	return out, nil
}

func (d rwsDaemon) Close() error { return d.r.Close() }

// hostWorld is the world of the tests: one store, one provisioner, one stand-in
// daemon every host points at, and the nodes built over them.
type hostWorld struct {
	t      *testing.T
	clock  *memory.Clock
	store  *codingmem.Store
	prov   *provision.Memory
	d      *daemontest.Daemon
	set    *settings
	poster *hostPoster
	logs   *bytes.Buffer
	nodes  map[string]*coding.Module
}

func newHosts(t *testing.T) *hostWorld { return newHostsOf(t, daemontest.Config{}) }

// newHostsOf is newHosts over a stand-in made from cfg (its token and clock are the world's).
func newHostsOf(t *testing.T, cfg daemontest.Config) *hostWorld {
	t.Helper()
	clock := memory.NewClock(storetest.T0)
	h := &hostWorld{t: t, clock: clock, store: codingmem.New(), prov: provision.NewMemory(clock), poster: &hostPoster{}, logs: &bytes.Buffer{},
		set:   &settings{s: coding.Config{Repos: map[string]coding.Repo{"app": {URL: "https://git.example.test/app.git"}}}},
		nodes: map[string]*coding.Module{}}
	if cfg.Token == "" {
		cfg.Token = hostToken
	}
	cfg.Clock = clock
	h.d = daemontest.New(t, cfg)
	h.prov.RouteTo(func(provision.HostRef) string { return h.d.URL() })
	return h
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (h *hostWorld) deps(node string) coding.Deps {
	return coding.Deps{
		Store: h.store, Clock: h.clock, IDs: memory.NewIDGen("id"), Config: h.set, Node: node, Post: h.poster,
		Logger:       slog.New(slog.NewJSONHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Provisioners: map[string]provision.Provisioner{provision.MemoryBackend: h.prov},
		HostToken: func(_ context.Context, id string, gen int) (string, string, error) {
			return hostToken, tokenHash(hostToken), nil
		},
		Dial: func(ctx context.Context, to coding.DaemonAddress) (coding.Daemon, error) {
			r, err := mcp.Dial(ctx, mcp.RemoteConfig{URL: to.Endpoint, Token: to.Token, Clock: h.clock})
			if err != nil {
				return nil, err
			}
			return rwsDaemon{r}, nil
		},
	}
}

// node is the node named, built once, opening its workspaces on the host
// backend.
func (h *hostWorld) node(name string) *coding.Module {
	h.t.Helper()
	if m := h.nodes[name]; m != nil {
		return m
	}
	m, err := coding.New(h.deps(name))
	require.NoError(h.t, err)
	m.OpenOn(provision.MemoryBackend)
	h.nodes[name] = m
	return m
}

func (h *hostWorld) row(actor string) coding.Workspace {
	h.t.Helper()
	w, err := h.store.Get(context.Background(), actor)
	require.NoError(h.t, err)
	return w
}

// ready advances the stand-in daemon's placement to ready.
func (h *hostWorld) ready() { h.d.Control().Advance(); h.d.Control().Advance() }

func (h *hostWorld) methods(m *coding.Module, actor string) map[string]module.Method {
	h.t.Helper()
	return m.For(module.ActorScope{Session: hostRef, Actor: actor, Definition: coding.Definition, Kind: domain.DefinitionActor}, nil).Methods()
}

var hostCalls int

func (h *hostWorld) call(m *coding.Module, actor, method string, args any) (reply, error) {
	h.t.Helper()
	raw, _ := json.Marshal(args)
	hostCalls++
	out, err := h.methods(m, actor)[method](context.Background(), module.CallInfo{CallID: fmt.Sprintf("h%d", hostCalls), Session: hostRef, Actor: actor}, raw)
	if err != nil {
		return reply{}, err
	}
	var r reply
	require.NoError(h.t, json.Unmarshal(out, &r), string(out))
	return r, nil
}

// begin opens a workspace and makes the first pass of the sweep: the host is
// provisioned and its daemon told its setup (the boot itself asks nothing).
func (h *hostWorld) begin(m *coding.Module, actor string) coding.Workspace {
	h.t.Helper()
	h.open(m, actor)
	require.NoError(h.t, m.Reconcile(context.Background()))
	return h.row(actor)
}

// sweep makes the clock pass what a host's next look waits for, and sweeps.
func (h *hostWorld) sweep(m *coding.Module) {
	h.t.Helper()
	h.clock.Advance(time.Minute)
	require.NoError(h.t, m.Reconcile(context.Background()))
}

// up takes a workspace to an open host: opened, provisioned, its daemon told
// and made ready, and seen so.
func (h *hostWorld) up(m *coding.Module, actor string) coding.Workspace {
	h.t.Helper()
	h.begin(m, actor)
	h.ready()
	h.sweep(m)
	w := h.row(actor)
	require.Equal(h.t, coding.HostOpen, w.Host.State)
	return w
}

func (h *hostWorld) open(m *coding.Module, actor string) coding.Workspace {
	h.t.Helper()
	w, err := m.Open(context.Background(), hostRef, actor, coding.OpenInput{Repo: "app"})
	require.NoError(h.t, err)
	return w
}

// A remote workspace opens provisioning and the host is asked for at once;
// the sweep moves it to open when its daemon says ready, and the actor is
// told once. Nothing in the row, the log or an error holds the token.
func TestARemoteWorkspaceGoesFromProvisioningToOpen(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")

	r, err := h.call(a, "p.w1", coding.MethodOpen, coding.OpenInput{Repo: "app"})
	require.NoError(t, err)
	assert.Equal(t, "provisioning", r.str(t, "host"))
	assert.Contains(t, r.text(t), "being made")
	assert.Nil(t, r.Error)
	assert.Empty(t, r.State.Head, "no head before the host is open")

	w := h.row("p.w1")
	assert.Equal(t, coding.HostProvisioning, w.Host.State)
	assert.Equal(t, provision.MemoryBackend, w.Host.Backend)
	assert.Empty(t, w.Host.ID, "the boot asks nothing of the provisioner: the sweep does")
	assert.Equal(t, 1, w.Host.Generation)
	assert.Equal(t, tokenHash(hostToken), w.Host.TokenSHA256)
	assert.Equal(t, coding.StateOpen, w.State)
	assert.Empty(t, w.Node, "no node holds a tree")
	assert.Empty(t, w.Clone)
	assert.Equal(t, storetest.T0.Add(coding.DefaultProvisionDeadline), w.Host.Deadline)
	assert.Equal(t, 0, h.prov.Calls(provision.OpProvision))
	assert.Empty(t, h.d.Requests(), "the daemon was not reached in the boot")
	assert.Empty(t, h.poster.seen())

	// the sweep asks for the host and tells the daemon its setup
	require.NoError(t, a.Reconcile(ctx))
	assert.Equal(t, coding.HostProvisioning, h.row("p.w1").Host.State)
	assert.NotEmpty(t, h.row("p.w1").Host.ID)
	assert.Equal(t, 1, h.prov.Calls(provision.OpProvision))
	var setup bool
	for _, q := range h.d.Requests() {
		setup = setup || (q.Method == "PUT" && q.Path == "/control/setup")
	}
	assert.True(t, setup, "the daemon was told its setup")

	// still placing: the next pass, when it is due, changes nothing
	h.clock.Advance(time.Minute)
	require.NoError(t, a.Reconcile(ctx))
	assert.Equal(t, coding.HostProvisioning, h.row("p.w1").Host.State)
	assert.Equal(t, 1, h.prov.Calls(provision.OpProvision), "a host is asked for once")

	h.ready()
	h.clock.Advance(time.Minute)
	require.NoError(t, a.Reconcile(ctx))
	w = h.row("p.w1")
	assert.Equal(t, coding.HostOpen, w.Host.State)
	assert.True(t, w.Host.ReadyShown)
	posts := h.poster.seen()
	require.Len(t, posts, 1)
	assert.Equal(t, coding.HostNoticeKind, posts[0]["kind"], "a notice of its own kind, not a process notice")
	assert.Equal(t, "open", posts[0]["host"])
	assert.EqualValues(t, 1, posts[0]["generation"])
	// the id is the workspace's, the host's generation and state, and since when it has been in it
	id := fmt.Sprintf("host-notice:p.w1:1:open:%d", w.Host.StateAt.UnixNano())
	assert.Equal(t, id, coding.NoticeID(w))
	assert.Equal(t, id, posts[0]["notice"])
	assert.Equal(t, id, posts[0]["id"], "the post carries a deterministic id")
	assert.Equal(t, "p.w1", posts[0]["actor"])

	// and no more: the host is not looked at again for a while
	require.NoError(t, a.Reconcile(ctx))
	h.clock.Advance(time.Minute)
	require.NoError(t, a.Reconcile(ctx))
	assert.Len(t, h.poster.seen(), 1)

	// the open's reply from now on is the host's standing
	r, err = h.call(a, "p.w1", coding.MethodOpen, coding.OpenInput{Repo: "app"})
	require.NoError(t, err)
	assert.NotEmpty(t, r.State.Head)

	assert.NotContains(t, fmt.Sprintf("%+v", w), hostToken)
	assert.NotContains(t, h.logs.String(), hostToken)
	raw, _ := json.Marshal(w)
	assert.NotContains(t, string(raw), hostToken)
}

// An operation that arrives before the host is open is refused as
// unavailable.workspace_host: retryable, its state in the details, the
// daemon never called (the queueing is the actor's).
func TestAnOperationBeforeTheHostIsOpenIsRefused(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.open(a, "p.w1")
	before := len(h.d.Requests())

	for _, op := range []string{"read", "status", "commit"} {
		_, err := h.call(a, "p.w1", op, map[string]any{"path": "calc.go", "message": "m"})
		require.Error(t, err, op)
		assert.True(t, domain.HasCode(err, provision.CodeUnavailable), "%s: %v", op, err)
		assert.True(t, domain.IsRetryable(err), op)
		de := domain.As(err)
		require.NotNil(t, de)
		require.NotEmpty(t, de.Details)
		assert.Equal(t, "provisioning", de.Details[0].Code, op)
	}
	assert.Len(t, h.d.Requests(), before, "no call reached the daemon")
}

// A file written and read back through the remote place, against the stand-in.
func TestAFileIsWrittenAndReadThroughTheRemotePlace(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")

	r, err := h.call(a, "p.w1", "write", map[string]any{"path": "notes/a.txt", "content": "hello\n"})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "%+v", r.Error)
	data, err := os.ReadFile(filepath.Join(h.d.Root(), "notes", "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "hello\n", string(data))

	r, err = h.call(a, "p.w1", "read", map[string]any{"path": "notes/a.txt"})
	require.NoError(t, err)
	assert.Nil(t, r.Error)
	assert.Contains(t, r.text(t), "hello")
	assert.NotContains(t, h.logs.String(), hostToken)
}

// A host that never becomes ready is lost at its deadline: the host
// destroyed, the actor told once, and no operation is retried into it.
func TestAHostThatNeverBecomesReadyIsLost(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	h.prov.HoldStarting(true)
	a := h.node("node-a")
	h.open(a, "p.w1")
	require.NoError(t, a.Reconcile(ctx))
	assert.Equal(t, coding.HostProvisioning, h.row("p.w1").Host.State, "still starting")

	h.clock.Advance(coding.DefaultProvisionDeadline + time.Second)
	require.NoError(t, a.Reconcile(ctx))
	w := h.row("p.w1")
	assert.Equal(t, coding.HostLost, w.Host.State)
	assert.Contains(t, w.Host.Reason, "deadline")
	assert.True(t, w.Host.ReadyShown)
	assert.Empty(t, w.Host.ID, "the handle is forgotten once the host is destroyed")
	hosts, err := h.prov.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, hosts, "a host that never held work is not left behind")
	posts := h.poster.seen()
	require.Len(t, posts, 1)
	assert.Equal(t, "lost", posts[0]["host"])
	assert.Contains(t, posts[0]["reason"], "deadline")

	// a lost host is a refusal the agent reads, not a retry
	r, err := h.call(a, "p.w1", "read", map[string]any{"path": "calc.go"})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, provision.CodeUnavailable, r.Error.Code)
	assert.Contains(t, r.Error.Reason, "lost")
}

// The other ways a host is lost while it is being made: its daemon's
// placement fails, the machine is gone, the host stopped.
func TestAHostIsLostWhenItsPlacementFailsOrItIsGone(t *testing.T) {
	cases := map[string]struct {
		do   func(h *hostWorld, ref provision.HostRef)
		want string
	}{
		"the daemon's placement failed": {func(h *hostWorld, _ provision.HostRef) {
			h.d.Control().Fail("setup.clone", "the clone was refused")
		}, "clone was refused"},
		"the machine is gone": {func(h *hostWorld, ref provision.HostRef) { h.prov.Lose(ref) }, "gone"},
		"the host stopped":    {func(h *hostWorld, ref provision.HostRef) { h.prov.Crash(ref, 137) }, "137"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHosts(t)
			a := h.node("node-a")
			w := h.begin(a, "p.w1")
			c.do(h, provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID})
			h.sweep(a)
			got := h.row("p.w1")
			assert.Equal(t, coding.HostLost, got.Host.State)
			assert.Contains(t, got.Host.Reason, c.want)
			require.Len(t, h.poster.seen(), 1)
		})
	}
}

// An open host whose machine is gone is found by its look, not left open.
func TestAnOpenHostThatIsGoneIsLostAtItsLook(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	w := h.up(a, "p.w1")

	h.prov.Lose(provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID})
	require.NoError(t, a.Reconcile(ctx))
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "not due yet")
	h.clock.Advance(2 * time.Hour)
	require.NoError(t, a.Reconcile(ctx))
	got := h.row("p.w1")
	assert.Equal(t, coding.HostLost, got.Host.State)
	assert.Contains(t, got.Host.Reason, "gone")
	assert.NotEmpty(t, got.Host.ID, "a host that was open keeps its disk, and its handle")
	posts := h.poster.seen()
	require.Len(t, posts, 2)
	assert.Equal(t, "lost", posts[1]["host"])
}

// A node that dies at any point leaves the row for another node's sweep to
// finish: each crash point of the open, with the fakes' hooks and no sleeps.
func TestANodeThatDiesLeavesTheHostForAnotherToFinish(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		// first is what the first node does before it dies
		first func(h *hostWorld, a *coding.Module)
		posts int
	}{
		"after the row was written": {first: func(h *hostWorld, a *coding.Module) { h.open(a, "p.w1") }, posts: 1},
		"after the host was provisioned, before the row learned it": {first: func(h *hostWorld, a *coding.Module) {
			h.open(a, "p.w1")
			h.prov.FailNextAfterApply(provision.OpProvision)
			h.sweep(a)
			assert.Empty(t, h.row("p.w1").Host.ID)
		}, posts: 1},
		"after the daemon was told its setup": {first: func(h *hostWorld, a *coding.Module) {
			h.begin(a, "p.w1")
			assert.Equal(t, "placing", h.d.Control().State())
		}, posts: 1},
		"after ready was seen, before the notice": {first: func(h *hostWorld, a *coding.Module) {
			h.begin(a, "p.w1")
			h.ready()
			h.poster.fail = errors.New("the post was lost")
			h.sweep(a)
			assert.False(t, h.row("p.w1").Host.ReadyShown)
		}, posts: 1},
		"after the notice was posted, before the row said so": {first: func(h *hostWorld, a *coding.Module) {
			h.begin(a, "p.w1")
			h.ready()
			h.poster.onPost = func() { h.store.FailNext(codingmem.OpSetHost, 1) }
			h.sweep(a)
			assert.False(t, h.row("p.w1").Host.ReadyShown)
		}, posts: 2},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHosts(t)
			a, b := h.node("node-a"), h.node("node-b")
			c.first(h, a)
			// the first node is gone; another takes the row once its claim lapses
			h.poster.fail, h.poster.onPost = nil, nil
			for i := 0; i < 4; i++ {
				h.sweep(b)
				h.ready()
			}
			w := h.row("p.w1")
			assert.Equal(t, coding.HostOpen, w.Host.State)
			assert.True(t, w.Host.ReadyShown, "the row says the actor was told")
			posts := h.poster.seen()
			assert.Len(t, posts, c.posts)
			for _, p := range posts {
				assert.Equal(t, coding.NoticeID(w), p["id"], "every post of it is under one id")
			}
			hosts, err := h.prov.List(ctx)
			require.NoError(t, err)
			assert.Len(t, hosts, 1, "one host, however many times it was asked for")
		})
	}
}
