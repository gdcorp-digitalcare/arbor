package coding_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/provision/agentcore"
	"github.com/loaapp/arbor/module/coding/provision/agentcore/agentcoretest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools/mcp"
)

// A workspace on the AgentCore backend, end to end on the fakes: the provisioner over the fake client, the
// node's real SigV4 signer, a front door that verifies every signature for real, and the stand-in daemon behind
// it (an open, a command, a save at the close, a close), and the host whose machine the service ended and a request
// made again, empty.

const (
	acRegion = "us-east-1"
	acARN    = "arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/small-AbCdEf"
)

type acWorld struct {
	*hostWorld
	cfg        agentcore.Config
	dial       func(context.Context, coding.DaemonAddress) (coding.Daemon, error)
	hostClient func(context.Context, coding.DaemonAddress) (*http.Client, error)
	m          *coding.Module
	fake       *agentcore.Fake
	front      *agentcoretest.Front
	prov       *agentcore.Provisioner
	via        *toStandin
	secret     *string // the bootstrap secret the node holds for the runtime
	fault      *acFault
	quiet      *atomic.Bool // the store refuses every host swap quietly (a row moved under the caller)
	dials      *atomic.Int32
}

// quietSwap is the coding store whose host swaps are refused without an error while on is set: the swap of a row a version behind.
type quietSwap struct {
	coding.Store
	on *atomic.Bool
}

func (q quietSwap) SetHost(ctx context.Context, actor string, version int, to coding.HostPlacement) (coding.Workspace, bool, error) {
	if q.on.Load() {
		w, err := q.Store.Get(ctx, actor)
		return w, false, err
	}
	return q.Store.SetHost(ctx, actor, version, to)
}

// acFault makes the node's own connection to a host fail the way a stale one does after the service replaced the machine
// behind it: a call on a client already made, or the dial of a new one.
type acFault struct {
	mu            sync.Mutex
	callErr, dial error
	// sentThen, when set, makes a failing call go to the daemon first (it runs there) and then be followed by the hook (the
	// machine is replaced) before its reply is lost: the request was sent and the connection was lost.
	sentThen func()
}

func (f *acFault) hook() func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sentThen
}

func (f *acFault) get() (call, dial error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.callErr, f.dial
}

// faultyDaemon is a host's daemon whose calls fail while the fault says so.
type faultyDaemon struct {
	coding.Daemon
	f *acFault
}

func (d faultyDaemon) Call(ctx context.Context, tool string, args json.RawMessage, meta map[string]json.RawMessage) (coding.DaemonResult, error) {
	if call, _ := d.f.get(); call != nil {
		if then := d.f.hook(); then != nil {
			_, _ = d.Daemon.Call(ctx, tool, args, meta) // the daemon ran it
			then()                                      // and the machine was replaced before the reply came
		}
		return coding.DaemonResult{}, call
	}
	return d.Daemon.Call(ctx, tool, args, meta)
}

func newAgentCoreWorld(t *testing.T) *acWorld {
	t.Helper()
	return newAgentCoreWorldWith(t, "")
}

// bootstrapSecret is the secret a runtime's fresh daemons start from in the tests that have one.
const bootstrapSecret = "wst_bootstrap-of-the-runtime"

// newAgentCoreWorldWith is the world; a bootstrap secret makes its daemon start as a first_call daemon of a runtime
// does, holding that secret's hash and no placement, and the node knows the secret (Deps.Bootstrap).
func newAgentCoreWorldWith(t *testing.T, bootstrap string) *acWorld {
	t.Helper()
	h := newHostsOf(t, daemontest.Config{TokenHeader: "X-Workspace-Token", Token: bootstrap})
	h.d.Control().TakesTokenIn("X-Workspace-Token")
	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh"}
	fake := agentcore.NewFake(h.clock)
	fake.AddRuntime(acARN)
	ap, err := agentcore.New(agentcore.Config{Runtimes: []agentcore.Runtime{{Name: "small", ARN: acARN, CPUs: 2, MemoryBytes: 8 << 30, Epoch: 1}},
		Client: fake, Clock: h.clock, IDs: memory.NewIDGen("ac"), Environment: func(context.Context) (string, error) { return "env-test", nil },
		IdleEndsBy: 2 * time.Hour}) // the runtime is made with an idle timeout the node's idle stop (30m) fires well before
	require.NoError(t, err)

	creds := aws.Credentials{AccessKeyID: "AKIDEXAMPLEEXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"}
	signer := agentcore.NewSigner(credentials.NewStaticCredentialsProvider(creds.AccessKeyID, creds.SecretAccessKey, ""), acRegion, h.clock)
	signer.SetHostRule(ap.HostRule())
	standin, err := url.Parse(h.d.URL())
	require.NoError(t, err)
	via := &toStandin{to: standin}
	front := &agentcoretest.Front{Next: via, Creds: creds, Region: acRegion}
	client := &http.Client{Transport: provision.SignedTransport(front, signer)}

	cfg := agentcore.Config{Runtimes: []agentcore.Runtime{{Name: "small", ARN: acARN, CPUs: 2, MemoryBytes: 8 << 30, Epoch: 1}}, Client: fake, Clock: h.clock, IDs: memory.NewIDGen("ac"),
		Environment: func(context.Context) (string, error) { return "env-test", nil }, IdleEndsBy: 2 * time.Hour}
	d := h.deps("node-a")
	d.Provisioners = map[string]provision.Provisioner{agentcore.Backend: ap}
	d.Secrets = func(context.Context, domain.SecretContext, string) (string, error) {
		return daemontest.MadeUpGitToken, nil
	}
	fault := &acFault{}
	dials := &atomic.Int32{}
	dial := func(ctx context.Context, to coding.DaemonAddress) (coding.Daemon, error) {
		dials.Add(1)
		if _, derr := fault.get(); derr != nil {
			return nil, derr
		}
		r, err := mcp.Dial(ctx, mcp.RemoteConfig{URL: to.Endpoint, Token: to.Token, TokenHeader: to.TokenHeader, Client: client, Clock: h.clock})
		if err != nil {
			return nil, err
		}
		return faultyDaemon{rwsDaemon{r}, fault}, nil
	}
	hostClient := func(context.Context, coding.DaemonAddress) (*http.Client, error) { return client, nil }
	// the module is driven by the test (Reconcile), never by its own timers: a wait that never fires, so no sweep runs on a real
	// timer beside the injected clock
	d.After = func(time.Duration) <-chan time.Time { return nil }
	quiet := &atomic.Bool{}
	d.Store = quietSwap{Store: h.store, on: quiet}
	d.Dial, d.HostClient = dial, hostClient
	secret := &bootstrap
	if bootstrap != "" {
		d.Bootstrap = func(context.Context, provision.HostRef) (string, bool, error) { return *secret, true, nil }
	}
	m, err := coding.New(d)
	require.NoError(t, err)
	m.OpenOn(agentcore.Backend)
	h.nodes["node-a"] = m
	return &acWorld{hostWorld: h, m: m, fake: fake, front: front, prov: ap, via: via, secret: secret, fault: fault, quiet: quiet, dials: dials, cfg: cfg, dial: dial, hostClient: hostClient}
}

func TestAWorkspaceOnAgentCoreIsOpenedUsedSavedAndClosedOverSignedRequests(t *testing.T) {
	w := newAgentCoreWorld(t)
	row := w.up(w.m, "p.w1")
	assert.Equal(t, agentcore.Backend, row.Host.Backend)
	tr, err := provision.DecodeTransport(row.Host.Endpoint)
	require.NoError(t, err)
	assert.Equal(t, agentcore.Access(), tr.Access, "the row keeps how the host is reached: the token's header, signed, remote")
	assert.NotContains(t, row.Host.Endpoint, hostToken, "the row holds no token")
	assert.Len(t, w.fake.Sessions(), 1)
	assert.NotEmpty(t, row.Host.ID)

	r, err := w.callAs(w.m, "p.w1", "wr", "write", map[string]any{"path": "work.txt", "content": "work\n"})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	sh, err := w.callAs(w.m, "p.w1", "sh", "shell", map[string]any{"command": "echo hi"})
	require.NoError(t, err)
	require.Nil(t, sh.Error, "%+v", sh.Error)

	// the host is saved whole before it is ended, since no disk is kept
	w.idle(w.m)
	assert.Equal(t, coding.HostStopped, w.row("p.w1").Host.State)
	assert.Equal(t, 1, w.d.Saves())
	// the save went to the save ref (Workspace v0.13.4): no approved push wrote the branch
	assert.Contains(t, w.d.RemoteGit("show", coding.SaveBranchOf(row.Session, row.Name)+":work.txt"), "work")
	assert.Empty(t, strings.TrimSpace(w.d.RemoteGit("branch", "--list", row.Branch)), "no branch is written without an approved push")
	assert.Empty(t, w.fake.Sessions(), "the session was ended")

	assert.Positive(t, w.front.Verified, "requests reached the daemon through the front door")
	assert.Empty(t, w.front.Refused, "every request carried a signature that verifies")
	var signedToken bool
	for _, hd := range w.via.headers() {
		assert.Contains(t, hd.Get("Authorization"), "AWS4-HMAC-SHA256", "the front door was reached with a signature, not the daemon's bearer token")
		signedToken = signedToken || hd.Get("X-Workspace-Token") == hostToken
	}
	assert.True(t, signedToken, "the daemon's token rode in its own header")
}

// The host's machine ended while the workspace was open (an idle end, the service's lifetime) and a request
// made another, at the same address, with nothing on it: the operation does not answer the agent with the
// daemon's refusal; it takes the path every lost host takes, and the workspace is built again from its branch.
func TestARequestThatWakesAnEmptyHostIsBuiltAgainNotAnErrorToTheAgent(t *testing.T) {
	w := newAgentCoreWorld(t)
	row := w.up(w.m, "p.w1")
	_, err := w.callAs(w.m, "p.w1", "wr", "write", map[string]any{"path": "work.txt", "content": "work\n"})
	require.NoError(t, err)
	first := row.Host.ID

	w.fake.End(first)
	w.d.Fresh()

	r, err := w.callAs(w.m, "p.w1", "st", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeHostStarting, r.Error.Code, "the operation waits for the rebuilt host: the actor keeps it")
	cur := w.row("p.w1")
	assert.Equal(t, coding.HostProvisioning, cur.Host.State)
	assert.Equal(t, 2, cur.Host.Generation, "a new generation: never the host that ended")
	assert.False(t, w.fake.Alive(first), "the dead host's session is ended")

	for i := 0; i < 6 && w.row("p.w1").Host.State != coding.HostOpen; i++ {
		w.sweep(w.m)
		w.ready()
	}
	open := w.row("p.w1")
	require.Equal(t, coding.HostOpen, open.Host.State)
	assert.NotEqual(t, first, open.Host.ID)
	assert.Len(t, w.fake.Sessions(), 1)
	_, text := w.noticeText(w.m, open)
	assert.Contains(t, text, "never been saved", "the agent is told that what it had done was never saved")
}

// A changing call that wakes an empty host did nothing (the daemon holds no workspace: it refuses before it runs anything), so it is a
// refusal on record and not a call that may have run: the host is built again, and the retry of the same call id, on the new host, runs
// once. The wake tests above use a read; a write and a shell command are the calls the record guards.
func TestAChangingCallThatWakesAnEmptyHostRunsOnceOnTheRebuiltHost(t *testing.T) {
	for _, c := range []struct {
		name, method, file, want string
		args                     map[string]any
	}{
		{"a write", "write", "notes/a.txt", "hello\n", map[string]any{"path": "notes/a.txt", "content": "hello\n"}},
		{"a shell command", "shell", "runs.txt", "ran\n", map[string]any{"command": "echo ran >> runs.txt"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newAgentCoreWorld(t)
			row := w.up(w.m, "p.w1")
			w.fake.End(row.Host.ID)
			w.d.Fresh()

			r, err := w.callAs(w.m, "p.w1", "wake-1", c.method, c.args)
			require.NoError(t, err)
			require.NotNil(t, r.Error)
			require.Equal(t, coding.CodeHostStarting, r.Error.Code, "the host is built again and the call waits")
			for i := 0; i < 6 && w.row("p.w1").Host.State != coding.HostOpen; i++ {
				w.sweep(w.m)
				w.ready()
			}
			require.Equal(t, coding.HostOpen, w.row("p.w1").Host.State)
			require.Equal(t, 2, w.row("p.w1").Host.Generation)

			r, err = w.callAs(w.m, "p.w1", "wake-1", c.method, c.args) // the same call id, on the new host
			require.NoError(t, err)
			require.Nil(t, r.Error, "it did not run on the empty host, so it is not a call that may have run: %+v", r.Error)
			assert.Equal(t, c.want, readFile(t, w.d.Root(), c.file), "it ran once")
		})
	}
}

// A host that keeps its disk is not rebuilt for an unplaced daemon: it is the daemon's answer as it was.
func TestAnUnplacedDaemonOnABackendThatKeepsItsDiskIsNotRebuilt(t *testing.T) {
	h := newHosts(t)
	m := h.nodeTuned("node-a", nil)
	h.up(m, "p.w1")
	h.d.Fresh()
	_, err := h.callAs(m, "p.w1", "st", "status", map[string]any{})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, provision.CodeUnavailable), domain.CodeOf(err))
	assert.True(t, domain.IsRetryable(err))
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State, "the row is as it was: the daemon's own refusal, retryable")
	assert.Equal(t, 1, h.row("p.w1").Host.Generation)
}

// A node that restarts asks nothing of any session: its provisioner has seen no host, answers unknown for each, and the sweep
// that follows leaves an open host as it is and wakes no session the service ended while the node was down.
func TestARestartedNodeWakesNoSessionAndLeavesTheOpenHostAlone(t *testing.T) {
	w := newAgentCoreWorld(t)
	row := w.up(w.m, "p.w1")
	started := w.fake.Calls(agentcore.OpStart)
	w.fake.End(row.Host.ID) // the service ended it while the node was down

	fresh, err := agentcore.New(w.cfg)
	require.NoError(t, err)
	d := w.hostWorld.deps("node-b")
	d.Provisioners = map[string]provision.Provisioner{agentcore.Backend: fresh}
	d.Dial = w.dial
	d.HostClient = w.hostClient
	d.Secrets = func(context.Context, domain.SecretContext, string) (string, error) {
		return daemontest.MadeUpGitToken, nil
	}
	m2, err := coding.New(d)
	require.NoError(t, err)
	m2.OpenOn(agentcore.Backend)

	for i := 0; i < 3; i++ {
		w.sweep(m2)
	}
	assert.Equal(t, started, w.fake.Calls(agentcore.OpStart), "the sweep sent no request to any session")
	assert.Zero(t, w.fake.Wakes(row.Host.ID))
	cur := w.row("p.w1")
	assert.Equal(t, coding.HostOpen, cur.Host.State, "an unknown host is not a lost one: the next operation's own answer decides")
	assert.Equal(t, row.Host.ID, cur.Host.ID)
}

// emptyTheHost is the service ending a session by itself and a request making another, empty: its session ended, and its daemon
// a fresh one.
func (w *acWorld) emptyTheHost() string {
	id := w.row("p.w1").Host.ID
	w.fake.End(id)
	w.d.Fresh()
	return id
}

func (w *acWorld) noFalseWarning(t *testing.T) {
	t.Helper()
	logs := w.logs.String()
	assert.NotContains(t, logs, "could not be saved whole", "no failed save is counted against a host that holds nothing")
	assert.NotContains(t, logs, "is about to be destroyed", "no work is said to sit on a host that holds nothing")
	assert.NotContains(t, logs, "work done on the host", "no work is said to sit on a host that holds nothing")
}

// The idle stop saves before it ends a host. Of a host whose machine came back empty it finds nothing to save, ends the host the way a lost
// one is ended, and counts no failed save against it: no five-minute retry, no empty session kept alive, no false warning.
func TestTheIdleStopOfAnEmptiedHostIsALostHostNotAFailedSave(t *testing.T) {
	w := newAgentCoreWorld(t)
	w.up(w.m, "p.w1")
	_, err := w.callAs(w.m, "p.w1", "wr", "write", map[string]any{"path": "work.txt", "content": "work\n"})
	require.NoError(t, err)
	id := w.emptyTheHost()

	w.idle(w.m)
	cur := w.row("p.w1")
	assert.Equal(t, coding.HostLost, cur.Host.State)
	assert.Contains(t, cur.Host.Reason, "came back empty")
	assert.False(t, w.fake.Alive(id), "the empty session is ended, not kept alive")
	assert.Equal(t, 0, w.d.Saves(), "nothing was asked of an empty daemon")
	w.noFalseWarning(t)

	// the next operation builds the workspace again from its saved branch
	r, err := w.callAs(w.m, "p.w1", "st", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeHostStarting, r.Error.Code)
	assert.Equal(t, 2, w.row("p.w1").Host.Generation)
}

// A recycle before the backend's lifetime saves first. Of an emptied host it is the same: the host is a lost one.
func TestTheRecycleOfAnEmptiedHostIsALostHostNotAFailedSave(t *testing.T) {
	w := newAgentCoreWorld(t)
	w.up(w.m, "p.w1")
	id := w.emptyTheHost()
	w.clock.Advance(agentcore.DefaultMaxLifetime - 10*time.Minute) // inside the recycle margin
	require.NoError(t, w.m.Reconcile(context.Background()))
	cur := w.row("p.w1")
	assert.Equal(t, coding.HostLost, cur.Host.State, "state %s reason %q", cur.Host.State, cur.Host.Reason)
	assert.False(t, w.fake.Alive(id))
	w.noFalseWarning(t)
}

// The close of a workspace whose host came back empty has nothing to save: the host is ended, the close says why, and nothing
// says that work sits on a host that holds nothing.
func TestTheCloseOfAnEmptiedHostSaysThereWasNothingToSave(t *testing.T) {
	w := newAgentCoreWorld(t)
	w.up(w.m, "p.w1")
	id := w.emptyTheHost()
	r, err := w.call(w.m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "%+v", r.Error)
	assert.Contains(t, r.text(t), "came back empty")
	assert.False(t, w.fake.Alive(id))
	assert.Empty(t, w.fake.Sessions(), "no host was built for a workspace that ended")
	w.noFalseWarning(t)
	assert.NotEqual(t, coding.HostProvisioning, w.row("p.w1").Host.State)
}
