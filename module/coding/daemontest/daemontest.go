// Package daemontest is a stand-in for a Workspace daemon, for the tests of
// whatever drives one: the control routes and the workspace/1 MCP endpoint
// served in process on a loopback listener, over a real temporary directory
// with real git, so that a whole remote workspace runs against it on the
// memory stores with no Docker and no second process.
//
// What it is made of. The control routes are module/coding/control/
// controltest's (the setup, the status long poll, the token rotation), the one
// stand-in of them, so that two cannot disagree. The tools are the Workspace
// module's own, at the version this module pins: its tool set over a real
// engine (the engine's test fixture: a real git, a bare remote holding one
// file, a state in memory), behind the module's own MCP binding (stateless
// streamable HTTP, a reply as an event stream with comment keep-alives, a
// refusal a result marked as an error with the text and the six fields). So a
// tool answers in exactly the daemon's shapes (the field names, the refusal
// codes with now and next, "repeated" in a result's _meta for a call id seen
// before), and a tool that is no tool of the contract answers the daemon's
// own "unknown tool". What this package adds is the daemon's door, as the
// Workspace repository's daemon/daemon.go (Handler) and daemon/setup.go
// (notReady, adopt) have it at v0.12.0: the token asked first, in
// Authorization or in the header the configuration names (a 401 in plain text
// that repeats no token), a Host that is the listener's loopback address, a
// 503 in a refusal's form with the state until the workspace is ready, and
// the body bound. A call's credential is the module's own registry's: it takes
// it out of _meta at the door, refuses a malformed one by its part, and refuses
// a well formed one on every tool that takes none, before the arguments are read.
//
// Tools served: those the module's tool set lists over the fixture's engine
// (ToolNames): change, edit, git_commit, git_diff, git_log, git_status, glob,
// grep, list, outline, patch, process_kill, process_list, process_output,
// process_wait, read, shell, stat, workspace and write, and, when Config.Snapshots
// is set (the daemon's default has them on), file_snapshots, restore_files and
// git_reset (Workspace v0.13.3), and git_push where the
// setup named a remote it may push to (push.go: the workspace's own bare
// repository served over HTTP on the loopback listener, a credential carried
// in the call judged as the daemon judges it).
//
// Commands run as a daemon configured held_commands: run runs them (the node
// judges before it sends); Config.HoldCommands has the daemon hold what its
// rules hold, with nobody to answer.
//
// A save is the engine's own (save.go): a checkpoint of the tree and a push of
// the workspace's branch to its remote, with the credential the request carries.
//
// A setup that says existing_branch open opens the tree at the head of the
// branch the remote has, and the workspace tool says it restored it (restore.go).
//
// Nothing that is not modelled answers a success. A call of a contract tool that
// is not served (git_fetch, upload,
// download, and git_push where no setup named a remote or the setup forbids
// pushing) is answered with a refusal in the daemon's form whose reason says the
// stand-in does not model it, and fails the test that made the request
// (t.Errorf on the handle the stand-in was given), unless the test said it
// expects the refusal (Config.ExpectNotModelled). A follow-up models git_fetch.
// The control status's opened_from says ref whatever the remote has.
//
// What else it does not model:
//
//   - A restart's proof. A placed workspace whose tree is intact is ready
//     when Restart returns, where the daemon is proving for a moment.
//   - A confinement. Commands run under no sandbox, as the daemon's do with
//     sandbox: none, and with nothing hidden outside the tree (the daemon
//     still proves its confinement and hides its data directory). Never hand
//     it a command a model wrote.
//   - The engine's internal waits (the shell's own timeout, the grace for a
//     command's output after it ended, the kill-after, the close bound) run on
//     the wall clock, as the daemon's do, so that a backgrounded child or a
//     cleanup never waits for a timer the test forgot to fire; the timers a
//     call's bound and progress wait on are the test's (Fire).
//
// Faults, in the style of the repository's in-memory implementations: Down
// and Up (every request met with a dropped connection), a 503 until the
// workspace is ready (the control state), Control().Fail (the placement
// fails with a refusal), FailNext (the next call of a tool answers a refusal
// and does nothing), HoldNext (a call hangs until released), CutNext (a call
// is applied and its reply cut mid-stream), Restart and RestartLosingTree,
// and a bad token (any token but the one the daemon takes is a 401). The
// clock is handed in, and nothing in a test sleeps.
//
// Neither the token nor a credential is kept in plain, logged, recorded in
// Requests or put in an error: the daemon holds the token's hash.
package daemontest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/enginetest"
	"github.com/loaapp/workspace/engine/sandbox"
	"github.com/loaapp/workspace/mcp"
	"github.com/loaapp/workspace/tool"
	"github.com/loaapp/workspace/toolset"

	"github.com/loaapp/arbor/module/coding/control/controltest"
	"github.com/loaapp/arbor/tooltest"
)

// DefaultEngineVersion is the Workspace version the stand-in answers as when its
// Config names none: the version the test binary links, read from its build
// information exactly as the node's own check reads it (arbor's
// WorkspaceEngineVersion), so a bump of the Workspace module moves the
// stand-in with it and cannot leave it behind. A build with no version to read
// says "(unknown)", as the node does. TestTheStandInIsTheWorkspaceVersionTheNodeLinks
// (root) still holds both to go.mod.
func DefaultEngineVersion() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "(unknown)"
	}
	for _, d := range bi.Deps {
		if d.Path != "github.com/loaapp/workspace" {
			continue
		}
		if d.Replace != nil {
			d = d.Replace
		}
		if d.Version != "" && d.Version != "(devel)" {
			return d.Version
		}
	}
	return "(unknown)"
}

// OlderDaemon is Config.EngineVersion for a daemon of Workspace v0.12.0 or before.
const OlderDaemon = "older"

// CallKey is the _meta key a caller gives a call's id under (workspace-1
// §3.7); RepeatedKey is the result's, where an id was seen before.
const (
	CallKey       = tool.MetaCall
	RepeatedKey   = tool.MetaRepeated
	CredentialKey = tool.MetaCredential
	// EnvKey is the _meta key environment values ride in, for shell alone.
	EnvKey = tool.MetaEnv
)

// maxBody is the most a request may carry (the daemon's).
const maxBody = 1 << 20

// Clock is the clock the stand-in's engine reads. enginetest.Clock is one.
type Clock interface{ Now() time.Time }

// Config is what a stand-in is made from.
type Config struct {
	// Token is the bearer token the daemon takes. Required; only its hash
	// is kept.
	Token string
	// TokenHeader, when set, is a header that carries the token as well as
	// Authorization (a platform that signs Authorization itself).
	TokenHeader string
	// Clock is the engine's clock; nil is a clock of the package's that
	// stands still (Daemon.Clock moves it).
	Clock Clock
	// KeepAlive is how long a reply may be silent before a comment line is
	// written on it: zero is the daemon's ten seconds, negative none.
	KeepAlive time.Duration
	// WatchEvery, when set, ticks the engine that often on a ticker of the
	// package's, as the daemon's serving does (the ports its processes listen
	// on, the tree against its quota). Zero ticks never: a test that reads
	// what a tick learns calls Tick.
	WatchEvery time.Duration
	// Snapshots turns the engine's file snapshots on, as the daemon's default
	// has them: the tool set then lists file_snapshots and restore_files, which
	// the Workspace checker's descriptions name. Off by default: see New.
	Snapshots bool
	// RealTimers makes the timers a call waits on the wall clock's, as the
	// daemon's are, in place of the test's (Fire): for a test that drives a
	// caller which waits as a caller does, the checker among them.
	RealTimers bool
	// CallBound is how long a call that waits (shell, process_wait) may take
	// before it answers; zero is the tool set's.
	CallBound time.Duration
	// ExpectNotModelled says the test expects the refusals of what the
	// stand-in does not model: they then fail nothing.
	ExpectNotModelled bool
	// HoldCommands makes the daemon hold a command its rules hold for a
	// person's approval, as one configured held_commands: hold does and
	// nobody on it can answer. The default is held_commands: run, which the
	// node relies on: the daemon runs what it is sent, the node having judged.
	HoldCommands bool
	// EngineVersion is what the daemon's status says its build is: empty is DefaultEngineVersion and the
	// stand-in answers as that version's daemon does; OlderDaemon is a daemon before v0.13.0 (no
	// engine_version, and a save's left_out holds hidden paths too, uncounted); any other string
	// (dev, a dryrun build) is said as it is.
	EngineVersion string
	// NoCallerCredential makes the daemon one configured with no caller's
	// credential (git.caller_credential false): a credential in a save's body
	// is refused, req.invalid.params naming credential, nothing done.
	NoCallerCredential bool
	// CallerEnv makes the daemon one configured with shell.caller_env: a call to
	// shell may bring environment values for that command alone (_meta, EnvKey),
	// which the real tool set judges, runs the command with and redacts from its
	// output. Without it the daemon refuses the key as a workspace that takes none
	// does, which is the Docker deployment's default.
	CallerEnv bool
	// DenyRead are the daemon's own deny_read globs (the image's, not a spec's):
	// paths its engine never commits or pushes.
	DenyRead []string
	// GitToken is the token the workspace's remote takes (a push to it
	// carries it in the call's credential); zero is MadeUpGitToken.
	GitToken string
}

// Request is one request the daemon received, as the test reads it back. It
// holds nothing of the token or of a credential.
type Request struct {
	Method string
	Path   string
	// Authorized says a token the daemon takes was presented.
	Authorized bool
	// Tool and CallID are of a tools/call: the tool's name and the call's
	// id (_meta, CallKey), "" for any other request.
	Tool   string
	CallID string
	// Dropped says the request was met with a dropped connection (Down).
	Dropped bool
}

// Refusal is a refusal's six parts, for FailNext.
type Refusal struct {
	Code, Reason, Now, Next string
	// Retry is "no", "yes" or "after <seconds>".
	Retry   string
	Details map[string]any
}

// Daemon is one stand-in. Make one with New; it serves until the test ends.
type Daemon struct {
	t    testing.TB
	cfg  Config
	hash string // of the token the daemon was made with
	ctl  *controltest.Daemon
	srv  *httptest.Server

	clock  *enginetest.Clock
	timers *timers

	mu       sync.Mutex
	down     bool
	requests []Request
	fx       *enginetest.Fixture
	space    *enginetest.Space
	mcp      http.Handler
	failures map[string][]*tool.Refusal
	holds    []*Hold
	cuts     []string
	released bool
	stop     chan struct{}
	watching bool
	wg       sync.WaitGroup
	spaces   []*enginetest.Space
	served   map[string]bool
	gen      int

	saveFails []Refusal
	saves     int

	gitServer   *enginetest.GitServer
	namedRemote string

	// buildMu serialises the making of the workspace, which holds no other
	// lock while it clones and builds an engine.
	buildMu sync.Mutex
}

// New starts a stand-in on a loopback listener. It needs git, as the engine
// does: where the tool is absent the test skips, or fails where CI names it
// (tooltest).
func New(t testing.TB, cfg Config) *Daemon {
	t.Helper()
	if cfg.Token == "" {
		t.Fatal("daemontest: a stand-in needs the token it takes")
	}
	tooltest.Path(t, tooltest.Git)
	// every workspace the stand-in makes may push to its own remote, served by git's HTTP backend
	tooltest.Need(t, tooltest.GitHTTPBackend, tooltest.GitHTTPBackendProbe)
	sum := sha256.Sum256([]byte(cfg.Token))
	d := &Daemon{t: t, cfg: cfg, stop: make(chan struct{}), hash: hex.EncodeToString(sum[:]), timers: newTimers(), failures: map[string][]*tool.Refusal{}}
	d.ctl = controltest.New(d.hash)
	switch cfg.EngineVersion {
	case "":
		d.ctl.SetEngineVersion(DefaultEngineVersion())
	case OlderDaemon:
		// as Workspace v0.12.0's daemon: no engine_version in its status, and a save result whose
		// left_out holds the paths the owner hides beside the protected ones, with no count
	default:
		d.ctl.SetEngineVersion(cfg.EngineVersion)
	}
	if cfg.Clock == nil {
		d.clock = enginetest.NewClock(enginetest.T0)
		d.cfg.Clock = d.clock
	}
	d.srv = httptest.NewServer(d)
	t.Cleanup(d.Close)
	return d
}

// URL is the daemon's base URL, where the control routes are.
func (d *Daemon) URL() string { return d.srv.URL }

// MCPURL is the endpoint of the workspace/1 tools.
func (d *Daemon) MCPURL() string { return d.srv.URL + "/mcp" }

// Control is the control routes' state, for a test that moves a placement
// (Advance, Fail); a save is the stand-in's own (FailNextSave).
func (d *Daemon) Control() *controltest.Daemon { return d.ctl }

// Clock is the clock the engine reads when none was handed in, nil
// otherwise: the test moves it with Advance.
func (d *Daemon) Clock() *enginetest.Clock { return d.clock }

// Ready puts the daemon in the state a placed workspace is in, with no setup
// sent: for a test of the tools, which has no use for the placement.
func (d *Daemon) Ready() { d.ctl.Ready() }

// Root is the workspace's tree on disk, made now if no call has made it yet.
// It fails the test while the workspace is not ready.
func (d *Daemon) Root() string {
	d.t.Helper()
	sp, _, err := d.workspace()
	if err != nil {
		d.t.Fatalf("daemontest: %v", err)
	}
	return sp.Root
}

// Git runs git in the tree and answers its output, for a test that makes a
// commit the tools did not, or reads what they did.
func (d *Daemon) Git(args ...string) string {
	d.t.Helper()
	return enginetest.Git(d.t, d.Root(), args...)
}

// Requests is every request received, in order.
func (d *Daemon) Requests() []Request {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Request(nil), d.requests...)
}

// Down makes every request, control or tool, meet a dropped connection until
// Up: a host whose process is gone and whose address still answers.
func (d *Daemon) Down() { d.mu.Lock(); d.down = true; d.mu.Unlock() }

// Up ends Down.
func (d *Daemon) Up() { d.mu.Lock(); d.down = false; d.mu.Unlock() }

// Restart is the process starting again, as the daemon's adopt takes it
// (daemon/setup.go): the engine is closed and its processes ended, as the
// daemon's stop does, and made again over the tree and the state it had, with
// the token the accepted setup chose still the token and the workspace still
// placed. It is ready when Restart returns. A restart in the middle of a
// placement is placing, and needs the spec sent again with a credential made
// now (status need: credential); nothing placed is unplaced.
func (d *Daemon) Restart() { d.restart(false) }

// RestartLosingTree is Restart where the tree is gone with its volume: the
// engine is closed, the tree removed, and the workspace is placing and needs
// the spec sent again with a credential made now. The placement then makes a
// tree of its own from the remote.
func (d *Daemon) RestartLosingTree() { d.restart(true) }

// Fresh is the machine of a session its backend ended and a request made again: the engine
// is closed, the tree and every record of a setup are gone, and the daemon is unplaced (its MCP
// route answers 503 naming the state), as one that has just started.
func (d *Daemon) Fresh() {
	d.restart(true)
	d.ctl.Fresh()
}

func (d *Daemon) restart(loseTree bool) {
	d.buildMu.Lock()
	defer d.buildMu.Unlock()
	d.mu.Lock()
	sp := d.space
	d.space, d.mcp = nil, nil
	if loseTree {
		d.gen++
	}
	d.mu.Unlock()
	if sp != nil {
		d.closeEngine(sp)
		if loseTree {
			if err := os.RemoveAll(sp.Root); err != nil {
				d.t.Errorf("daemontest: the tree could not be removed: %v", err)
			}
		}
	}
	d.ctl.Restart(!loseTree)
}

// closeEngine ends the engine and, with it, the processes of its commands.
func (d *Daemon) closeEngine(sp *enginetest.Space) {
	if err := sp.Engine.Close(context.Background(), "the stand-in stopped"); err != nil {
		d.t.Logf("daemontest: an engine did not close cleanly: %v", err)
	}
}

// Close stops serving and ends everything the stand-in started: the calls held
// are released and the timers armed fired, the connections closed, the
// listener stopped, then every engine closed, which kills the process groups of
// its commands. The test's end does it, before the temporary directories go;
// a test that calls it itself has the same.
func (d *Daemon) Close() {
	d.mu.Lock()
	if d.released {
		d.mu.Unlock()
		return
	}
	d.released = true
	holds := d.holds
	spaces := append([]*enginetest.Space(nil), d.spaces...)
	d.mu.Unlock()
	close(d.stop)
	for _, h := range holds {
		h.Release()
	}
	d.srv.CloseClientConnections()
	d.timers.close()
	d.srv.Close()
	d.wg.Wait()
	for _, sp := range spaces {
		d.closeEngine(sp)
	}
}

// Tick is the engine's tick, which the daemon makes as it serves: it learns
// the ports its processes listen on and holds the tree to its quota. It is a
// no-op while no call has made the workspace.
func (d *Daemon) Tick(ctx context.Context) error {
	d.mu.Lock()
	sp := d.space
	d.mu.Unlock()
	if sp == nil {
		return nil
	}
	return sp.Engine.Watch(ctx)
}

// watch ticks the engine until the daemon is closed.
func (d *Daemon) watch() {
	defer d.wg.Done()
	t := time.NewTicker(d.cfg.WatchEvery)
	defer t.Stop()
	for {
		select {
		case <-d.stop:
			return
		case <-t.C:
			_ = d.Tick(context.Background())
		}
	}
}

// ToolNames are the tools served, sorted: those of the pinned tool set. It
// makes the workspace if no call has, and fails the test while it is not ready.
func (d *Daemon) ToolNames() []string {
	d.t.Helper()
	if _, _, err := d.workspace(); err != nil {
		d.t.Fatalf("daemontest: %v", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var names []string
	for n := range d.served {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// notModelled is told of a request for what the stand-in does not model: it
// fails the test, unless the test expects it.
func (d *Daemon) notModelled(what string) {
	if !d.cfg.ExpectNotModelled {
		d.t.Errorf("daemontest: %s is not modelled by the stand-in daemon (Config.ExpectNotModelled says a test expects the refusal)", what)
	}
}

// notModelledRefusal is what a request for it is answered with.
func notModelledRefusal(what string) *tool.Refusal {
	return &tool.Refusal{
		Code:   "internal.not_modelled",
		Reason: what + " is not modelled by the stand-in daemon",
		Now:    "nothing was done",
		Next:   "run this against a real daemon, or extend the stand-in to model it",
		Retry:  tool.RetryNo,
	}
}

// guard is the test handle the making of the workspace is given, which a
// handler's goroutine uses: a fatal call is not one the test's goroutine
// makes, so it is turned into an error the request answers.
type guard struct{ testing.TB }

type guardAbort struct{ msg string }

func (g guard) Fatal(a ...any)            { panic(guardAbort{fmt.Sprint(a...)}) }
func (g guard) Fatalf(f string, a ...any) { panic(guardAbort{fmt.Sprintf(f, a...)}) }
func (g guard) FailNow()                  { panic(guardAbort{"the test failed"}) }
func (g guard) Skip(a ...any)             { panic(guardAbort{"skipped: " + fmt.Sprint(a...)}) }
func (g guard) Skipf(f string, a ...any)  { panic(guardAbort{"skipped: " + fmt.Sprintf(f, a...)}) }
func (g guard) SkipNow()                  { panic(guardAbort{"skipped"}) }

// workspace is the engine's space, made on the first call that needs it. It
// holds no lock a request needs while it clones and builds.
func (d *Daemon) workspace() (sp *enginetest.Space, h http.Handler, err error) {
	d.buildMu.Lock()
	defer d.buildMu.Unlock()
	d.mu.Lock()
	if d.mcp != nil {
		sp, h = d.space, d.mcp
		d.mu.Unlock()
		return sp, h, nil
	}
	gen := d.gen
	d.mu.Unlock()
	if d.ctl.State() != "ready" {
		return nil, nil, errors.New("the workspace is not ready")
	}
	defer func() {
		if r := recover(); r != nil {
			a, ok := r.(guardAbort)
			if !ok {
				panic(r)
			}
			sp, h, err = nil, nil, errors.New(a.msg)
		}
	}()
	g := guard{d.t}
	name := fmt.Sprintf("w%d", gen)
	if d.fx == nil {
		d.fx = enginetest.NewFixture(g)
		d.fx.Config.Sandbox = sandbox.NewNode(nil, []string{sandbox.None}, nil)
		d.fx.Policy.Sandbox = sandbox.None
		// the daemon's own globs, and what the setup spec adds to them (never removing one)
		d.fx.Policy.DenyRead = append(append([]string(nil), d.cfg.DenyRead...), specList(d.ctl.Spec(), "deny_read")...)
		if names := specList(d.ctl.Spec(), "protect"); len(names) > 0 {
			d.fx.Config.Protected = map[string]string{}
			for _, n := range names {
				d.fx.Config.Protected[n] = "the owner protects it"
			}
		}
		d.fx.Config.Clock = d.cfg.Clock
		d.fx.Config.Unheld = !d.cfg.HoldCommands
		// snapshots are the daemon's default (daemon/daemon.go, cfg.Snapshots.Off
		// false), and with them the tool set lists file_snapshots and restore_files,
		// which the contract's git_reset names in its `ref` argument (contract/git.go,
		// v0.13.3). They are an option here, on only for the conformance check: they
		// put git work around every command, and the node's tests that start real
		// processes beside an injected clock (a wait's timeout, a held call's) were
		// written against a stand-in without it and lose their race on a loaded
		// machine with it (seatbelt run 50520456493 and 50530649019, integration
		// 50530649019: TestAnExitWaitOnAHostIsAnsweredWhenTheProcessEnds,
		// TestTheFirstCallAfterAnIdleStopWaitsForTheHostAndIsAnswered)
		if d.cfg.Snapshots {
			d.fx.Config.Snapshots = &engine.Snapshots{}
		}
		d.fx.Config.Remote = d.gatedRemote(g, d.ctl.Spec())
		// where the setup names a save ref, a save pushes it and never the branch (Workspace v0.13.4)
		d.fx.Config.SaveBranch = d.ctl.SaveBranch()
	}
	var restored *restoredBranch
	if old := d.fx.Space(name); old != nil {
		sp, err = d.fx.Restart(g, name)
	} else {
		// a setup that says existing_branch open, for a branch the remote has,
		// opens the tree at that branch's head and says it restored it
		if d.ctl.Existing() == "open" {
			// the save ref first, where the setup names one, else the branch
			if sb := d.ctl.SaveBranch(); sb != "" {
				restored = d.remoteBranch(sb)
			}
			if restored == nil {
				restored = d.remoteBranch(d.ctl.Branch())
			}
		}
		d.fx.Config.Restored = nil
		if restored != nil {
			d.fx.Config.Restored = &engine.Restored{From: restored.branch, At: restored.head, SavedAt: restored.at}
		}
		open := enginetest.Open{Branch: d.ctl.Branch()}
		if restored != nil {
			// the branch the remote has, at its head: the placement hands a tree a
			// branch that stands where it would start, once the mirror has it and
			// no tree that is gone holds it
			if err := d.bringBranch(restored); err != nil {
				return nil, nil, fmt.Errorf("the workspace could not be made: %w", err)
			}
			open.Ref = restored.head
			d.ctl.SetOpened(restoredOpenedFrom(restored.branch, d.ctl.SaveBranch()), restored.branch, restored.head)
		}
		sp, err = d.fx.Open(g, name, open)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("the workspace could not be made: %w", err)
	}
	tc := toolset.Config{Engine: sp.Engine, CallBound: d.cfg.CallBound, NoApprover: true, CallEnv: d.cfg.CallerEnv}
	if !d.cfg.RealTimers {
		tc.Timer = d.timers.timer
	}
	inner, err := toolset.New(tc)
	if err != nil {
		return nil, nil, fmt.Errorf("the tools could not be made: %w", err)
	}
	reg, err := d.wrap(inner)
	if err != nil {
		return nil, nil, err
	}
	keep := d.cfg.KeepAlive
	switch {
	case keep == 0:
		keep = mcp.DefaultKeepAlive
	case keep < 0:
		keep = 0
	}
	served := map[string]bool{}
	for _, def := range inner.Defs() {
		if def.Name != "git_fetch" {
			served[def.Name] = true
		}
	}
	d.mu.Lock()
	if d.cfg.WatchEvery > 0 && !d.watching {
		d.watching = true
		d.wg.Add(1)
		go d.watch()
	}
	d.space, d.mcp, d.served = sp, mcp.Handler(reg, mcp.Options{Name: "workspace", Version: "test", KeepAlive: keep}), served
	d.spaces = append(d.spaces, sp)
	h = d.mcp
	d.mu.Unlock()
	// registered after the engine's own, so that it runs before it and before
	// the directories go: the server stops, then the engines close
	d.t.Cleanup(d.Close)
	return sp, h, nil
}

// presented says whether a token the daemon takes came with the request, in
// Authorization or in the configured header. Both are tried whatever the
// first says, as the daemon does.
func (d *Daemon) presented(r *http.Request) (ok bool, token string) {
	bearer, hasScheme := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	viaAuthorization := hasScheme && d.ctl.Authorized(bearer)
	var raw string
	viaHeader := false
	if d.cfg.TokenHeader != "" {
		// the header carries the token alone, with no scheme before it
		raw = r.Header.Get(d.cfg.TokenHeader)
		viaHeader = raw != "" && d.ctl.Authorized(raw)
	}
	switch {
	case viaAuthorization:
		return true, bearer
	case viaHeader:
		return true, raw
	}
	return false, ""
}

// ServeHTTP is the daemon's door (daemon/daemon.go Handler).
func (d *Daemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := Request{Method: r.Method, Path: r.URL.Path}
	d.mu.Lock()
	down := d.down
	d.mu.Unlock()
	if down {
		rec.Dropped = true
		d.record(rec)
		drop(w)
		return
	}
	ok, token := d.presented(r)
	rec.Authorized = ok
	if !ok {
		d.record(rec)
		how := "Authorization: Bearer <token>"
		if d.cfg.TokenHeader != "" {
			how += ", or " + d.cfg.TokenHeader + ": <token>"
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="workspace"`)
		http.Error(w, "unauthorized: this workspace takes calls that carry its token ("+how+")", http.StatusUnauthorized)
		return
	}
	if !loopbackHost(r.Host) {
		// after the token, so that a caller without it learns nothing; the
		// Host is never echoed
		d.record(rec)
		http.Error(w, "forbidden: this request's Host is not the workspace's loopback address", http.StatusForbidden)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/control/") {
		d.record(rec)
		d.control(w, r, token)
		return
	}
	if state := d.ctl.State(); state != "ready" {
		d.record(rec)
		notReady(w, state, d.ctl.Need())
		return
	}
	_, h, err := d.workspace()
	if err != nil {
		d.record(rec)
		http.Error(w, "the stand-in could not make its workspace: "+err.Error(), http.StatusInternalServerError)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	var out http.ResponseWriter = w
	if r.Method == http.MethodPost {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			d.record(rec)
			http.Error(w, "the request is larger than the workspace takes", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var id json.RawMessage
		rec.Tool, rec.CallID, id = inspect(body)
		if rec.Tool != "" && !d.isServed(rec.Tool) && contractTools[rec.Tool] {
			d.record(rec)
			d.notModelled("the tool " + rec.Tool)
			notModelledResult(w, id, "the tool "+rec.Tool)
			return
		}
		if rec.Tool != "" && d.takeCut(rec.Tool) {
			out = &cutWriter{ResponseWriter: w}
		}
	}
	d.record(rec)
	h.ServeHTTP(out, r)
}

func (d *Daemon) record(r Request) {
	d.mu.Lock()
	d.requests = append(d.requests, r)
	d.mu.Unlock()
}

// inspect reads a tools/call's tool and call id from its body, "" for any
// other message.
func inspect(body []byte) (name, call string, id json.RawMessage) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Name string         `json:"name"`
			Meta map[string]any `json:"_meta"`
		} `json:"params"`
	}
	if json.Unmarshal(body, &m) != nil || m.Method != "tools/call" {
		return "", "", nil
	}
	callID, _ := m.Params.Meta[CallKey].(string)
	return m.Params.Name, callID, m.ID
}

// contractTools are the tools workspace/1 names that some version of the
// daemon serves: a call of one the stand-in does not serve is a thing it does
// not model, and any other name is an unknown tool.
var contractTools = map[string]bool{
	"git_fetch": true, "git_push": true, "git_reset": true, "file_snapshots": true,
	"restore_files": true, "upload": true, "download": true,
}

func (d *Daemon) isServed(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.served[name]
}

// notModelledResult answers a tools/call with the refusal as a result marked
// as an error, on an event stream, as the daemon's binding does.
func notModelledResult(w http.ResponseWriter, id json.RawMessage, what string) {
	ref := notModelledRefusal(what)
	structured, _ := json.Marshal(ref)
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
		"content":           []any{map[string]any{"type": "text", "text": ref.Text()}},
		"structuredContent": json.RawMessage(structured),
		"isError":           true,
	}})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", msg)
}

// control serves a control route: the control stand-in's, except what it does
// not really do, which is refused.
func (d *Daemon) control(w http.ResponseWriter, r *http.Request, token string) {
	// the control stand-in reads the token from Authorization
	r.Header.Set("Authorization", "Bearer "+token)
	switch {
	case r.URL.Path == "/control/save" && r.Method == http.MethodPost && d.ctl.State() == "ready":
		d.saveRoute(w, r)
		return
	case r.URL.Path == "/control/setup" && r.Method == http.MethodPut:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			http.Error(w, "the request is larger than the workspace takes", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		// a placement told to refuse (the default) where the remote has the branch fails, as the
		// daemon's does: conflict.branch_exists, in the status the node polls
		var spec struct {
			Branch   string `json:"branch"`
			Existing string `json:"existing_branch"`
		}
		if json.Unmarshal(body, &spec) == nil && spec.Existing != "open" && d.remoteBranch(spec.Branch) != nil && d.ctl.State() != "ready" {
			d.ctl.ServeHTTP(w, r)
			d.ctl.Fail("conflict.branch_exists", "the remote already has a branch of the spec's name, and the spec did not say to open it: existing_branch is refuse")
			return
		}
	}
	d.ctl.ServeHTTP(w, r)
}

// loopbackHost says a request's Host is a loopback address, which is the
// listener's.
func loopbackHost(host string) bool {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		return false
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	return ip != nil && ip.IsLoopback()
}

// notReady answers the MCP route while the workspace is not ready: 503, in
// JSON, with the state, a Retry-After and no tool (daemon/setup.go).
func notReady(w http.ResponseWriter, state, need string) {
	body := controltest.NotReadyRefusal(state, need)
	body["state"] = state
	raw, _ := json.Marshal(body)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "2")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write(raw)
}

// drop closes the connection with nothing said.
func drop(w http.ResponseWriter) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	_ = conn.Close()
}

// specList is a list of the setup spec as the daemon holds it ("deny_read", "protect"): what the spec
// adds to the daemon's own policy.
func specList(spec map[string]any, field string) []string {
	var out []string
	list, _ := spec[field].([]any)
	for _, e := range list {
		if x, ok := e.(string); ok {
			out = append(out, x)
		}
	}
	return out
}
