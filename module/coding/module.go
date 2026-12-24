// Package coding is the coding module (docs/2026-11-09-design-coding-tools.md): a
// workspace is a work tree of a repository on the node, worked on by an
// actor (the SDK's workspace behavior) through the module's methods, one per
// operation (read, write, edit, list, glob, grep, status, diff, log,
// commit, checkout, push), each a recorded host call of the workspace's
// step. An agent whose definition lists the workspace among its subagents
// gets one typed tool per operation (ws_<op>); a call stages a send of the
// operation to the workspace and holds itself (domain.ToolCall.Pending,
// correlated by the workspace's id), and the workspace answers it through
// the module's host, which answers as the coding service only for the
// workspace the hold names (no completion token travels). Nothing in the
// kernel, the runtime or the loop knows of it.
//
// The workspace engine (github.com/loaapp/workspace/engine) is one
// workspace's and keeps no record of any: the module keeps a row per
// workspace actor in its own store (Store: where the tree lives on the
// node, the mirror, the branch, the engine's state directory, the policy it
// opened under), places and removes the trees (gitws.Place, PlaceAt,
// Remove), and holds an engine for each workspace in use (live.go). A
// screenshot is kept in the node's ArtifactStore under Home(app). It
// imports domain and module only, and its own packages; the root wires the
// store, the settings read, the git runner and the host.
package coding

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding/host"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/files"
	"github.com/loaapp/workspace/engine/gitws"
	"github.com/loaapp/workspace/engine/proxy"
	"github.com/loaapp/workspace/engine/sandbox"
)

// Name is the module's name.
const Name = "coding"

// The module's actions: reading a workspace (its listing, its status, its
// log and diff), writing to it (the file operations, commit, checkout,
// push) and running in it (the shell and processes, W2).
const (
	ActionRead  = "coding.read"
	ActionWrite = "coding.write"
	ActionRun   = "coding.run"
)

// Definition is the SDK's workspace definition's name: an agent that lists
// it among its subagents gets the module's tools.
const Definition = "workspace"

// Home is the module's home in the node's ArtifactStore for app: a
// browser's screenshot is kept there, named by its digest.
func Home(app string) string { return "coding~" + url.PathEscape(app) + "~outputs" }

// DefaultPruneEvery is how often Run looks for closed workspaces past their
// keep; DefaultWatchEvery is the tick of the live engines' watch (their
// ports, their quota, their owed wakes) and of the held waits' deadlines.
const (
	DefaultPruneEvery = 10 * time.Minute
	DefaultWatchEvery = engine.DefaultWatchEvery
)

// LostReason is why a process an engine finds running in its state at its
// construction is lost: the node that ran it stopped.
const LostReason = "the node restarted while it ran"

// Configuration is an app's effective configuration as it stands now (the
// live documents merged): a workspace reads the module's section of it
// (ConfigOf) once, at its open, and keeps it as its policy.
type Configuration interface {
	Configuration(ctx context.Context, app string) (domain.AppSettings, error)
}

// Deps are what the module is built over.
type Deps struct {
	// Store keeps the workspaces' rows, the session's approvals and the
	// agents' held waits on the processes.
	Store Store
	Clock domain.Clock
	IDs   domain.IDGen
	// Blobs is the node's ArtifactStore (Home(app)): the browser's
	// screenshots; nil keeps none.
	Blobs  domain.ArtifactStore
	Config Configuration
	// Roots are what a local workspace may name (--coding-roots; none:
	// refused); Quota the bytes a tree may hold (--coding-quota; 0:
	// engine.DefaultQuota).
	Roots []string
	Quota int64
	// PurgeGrace is how young an unreachable object the prune of a purge
	// keeps (0: DefaultPurgeGrace).
	PurgeGrace time.Duration
	// BeforePrune is a test seam: called before each removal of a purge's refs
	// and prune, with no lock of the purge records held; nil in a node.
	BeforePrune func(ctx context.Context, mirror string)
	// Git is the module's git over the coding home (--coding-home), where
	// the mirrors, the trees and the engines' states live; nil refuses
	// every workspace with GitMissing as the reason (git not on the node's
	// PATH, no --coding-home).
	Git        *gitws.Git
	GitMissing string
	// Sandbox is the node's sandboxes (sandbox.Detect at boot, the
	// operator's --coding-sandbox): every command of a workspace runs under
	// the strategy it chooses for the workspace's coding.sandbox. Nil
	// refuses every command (unavailable.sandbox).
	Sandbox *sandbox.Node
	// Proxy is the node's egress proxy (the workspace module's
	// engine/proxy): each workspace gets an endpoint of it, its processes'
	// only route out. Nil: no network at all.
	Proxy *proxy.Proxy
	// Runtime is a short directory under which each workspace has its own
	// for its Unix sockets (the proxy's, bubblewrap's published ports) and
	// its commands' temporary files: a socket's path is at most 104 bytes,
	// and the engine refuses a workspace whose directory leaves a socket no
	// room (engine.SocketRoom), saying so. "": under the coding home, which
	// fits only a short home; the node always gives one (arbor.CodingRuntime).
	Runtime string
	// PATH is the children's PATH (the node's own); UserHome the node
	// user's home, hidden from every sandboxed process.
	PATH     string
	UserHome string
	// Bash is the node's bash (never a login shell; "": /bin/bash).
	Bash string
	// MaxTimeout and MaxOutputChars are the node's ceilings over
	// coding.shell.max_timeout and output_chars (--coding-max-timeout,
	// --coding-max-output; 0: none past the defaults); MaxOutputBytes is
	// what a command may print before it is killed (0:
	// DefaultMaxOutputBytes).
	MaxTimeout     time.Duration
	MaxOutputChars int
	MaxOutputBytes int64
	// Browser is the node's browser runtime (--coding-browser); nil: every
	// browser operation is unavailable.browser.
	Browser Browser
	// Node is this node's id, on every row whose tree it holds (its start
	// brings their engines back by it); WatchEvery the watch's tick (0:
	// DefaultWatchEvery).
	Node       string
	WatchEvery time.Duration
	// Check runs a coding.check.<language> command on an edited file; nil:
	// the engine's own, through the shell.
	Check files.CheckRunner
	// Fleet is how many other live nodes share this node's fleet: a
	// workspace is refused when there are any (nil: none). Output takes a
	// running command's output as it comes, by the workspace and the asking
	// call (nil: none).
	Fleet  func(ctx context.Context) (int, error)
	Output func(actor, call string, chunk []byte)
	// Model is the asking agent's resolved model configuration, as its
	// session pins it (the definition's, domain.SessionParams.Models): the
	// tools offer ws_patch to the GPT family by it. Nil, or ok false: the
	// model is unknown and the replace tools are offered.
	Model func(ctx context.Context, s module.SessionRef, definition string) (cfg domain.ModelConfig, ok bool, err error)
	// Answer answers the agent's held call when the workspace is done; Actors
	// is the kernel's read of the session's actors, where the agent's tools
	// find its workspaces.
	Answer Answerer
	Actors Actors
	// Post posts an operator's operation to a workspace (the opRoute), and
	// a process notice.
	Post Poster
	// Secrets resolves a repository's auth (a secret: reference) at the
	// git call that needs it, in the workspace's session's context (its
	// app and partition: the node's chain finds the most specific record).
	Secrets func(ctx context.Context, in domain.SecretContext, ref string) (string, error)
	// PruneEvery is how often Run looks for trees to prune (0:
	// DefaultPruneEvery); After the timer it waits on (nil: time.After).
	PruneEvery time.Duration
	After      func(time.Duration) <-chan time.Time
	// Tick is the timer Run's own loop waits on (its watch, its prune, its host sweep and orphan look): nil is After. A test that makes each
	// pass itself gives one that never fires; After stays the engine's (its commands' deadlines).
	Tick func(time.Duration) <-chan time.Time
	// Dial reaches a Workspace daemon (see Daemon); nil: none can be, which
	// nothing asks until a workspace is placed on a host. The root wires it.
	Dial func(ctx context.Context, to DaemonAddress) (Daemon, error)
	// HostClient is the HTTP client of a host's control routes, made for the
	// address the module is about to call: the root's, behind the node's
	// address guard and the host's signer, as Dial is. Nil: ControlHTTP, which
	// only a host that needs neither (a test's, on the loopback) may be
	// reached with.
	HostClient func(ctx context.Context, to DaemonAddress) (*http.Client, error)
	// Provisioners are the backends that make a remote workspace's host, by
	// the name a row keeps (Workspace.Host.Backend). HostToken derives the
	// bearer token of a workspace's host at a generation, with its SHA-256
	// (hex): the node holds the token only in memory and the row only the
	// hash, so every node derives the same token and none stores it. A nil
	// HostToken, like a nil Dial, is a node on which no workspace can be
	// placed on a host (unavailable.workspace_remote). ProvisionDeadline is
	// how long a host may take to become ready (0: DefaultProvisionDeadline);
	// ReconcileEvery how often Run looks for hosts to move on (0:
	// DefaultReconcileEvery); ControlHTTP the transport of the control
	// routes (nil: the control client's own, which follows no redirect and
	// reads no proxy variable). None of this selects a remote workspace: no
	// configuration does yet.
	Provisioners map[string]provision.Provisioner
	HostToken    func(ctx context.Context, workspaceID string, generation int) (token, tokenSHA256 string, err error)
	// Bootstrap is the secret a fresh daemon of a host takes before it has been given its host's token, for a backend
	// whose hosts start from one shared environment (a runtime has one for all its sessions): ok false for a host
	// whose daemon starts holding its own token's hash (Docker's). The first request to such a host's daemon carries
	// it with the setup, whose token_sha256 is the host's own hash, and the daemon takes only that from then on
	// (remote_bootstrap.go). Never stored, never logged.
	Bootstrap         func(ctx context.Context, ref provision.HostRef) (token string, ok bool, err error)
	ProvisionDeadline time.Duration
	ReconcileEvery    time.Duration
	// OrphanEvery is how often Run looks for hosts no workspace claims (0:
	// DefaultOrphanEvery); OrphanGrace how long a host must have been there
	// before it is destroyed as one (0: DefaultOrphanGrace).
	OrphanEvery time.Duration
	OrphanGrace time.Duration
	// HostMax are the node's ceilings over the size of a host (a zero field:
	// none): --coding-host-max-cpus, -memory-mib and -pids. A workspace whose
	// environment asks for more is refused at its open (conflict.coding_host_size).
	HostMax provision.Size
	// EngineVersion is the version of the Workspace module this node links
	// (the engine its translation and judgement are written against): a host
	// whose daemon reports another is not opened, and lost (internal.workspace_host).
	// "": no check, which only a test's node says. AllowDevBuild lets a
	// daemon of a build that has no release version (dev, dryrun-<commit>)
	// open, which only a development node does (--coding-host-allow-dev-build).
	EngineVersion string
	AllowDevBuild bool
	// IdleStop is how long a workspace's host runs with nobody using it
	// before it is saved and stopped (0: DefaultIdleStop; negative: never).
	IdleStop    time.Duration
	ControlHTTP *http.Client
	// ProcessPollEvery is how often the node reads the processes of a
	// workspace on a host that has a held wait or a running process (0:
	// DefaultProcessPollEvery), a node flag and not a setting.
	ProcessPollEvery time.Duration
	// Logger is the module's log; nil discards.
	Logger *slog.Logger
}

// Module is the coding module on one node: the workspaces' rows, an engine
// (the workspace module's engine) for each workspace in use, and beside them
// what is Arbor's, the workspace as an actor, the agent's tools and the
// browser. Safe for concurrent use.
type Module struct {
	// purgeMu orders the purge records' reads and writes.
	purgeMu sync.Mutex
	// purgeRun serializes the purgers, which run git (see purge.go).
	purgeRun sync.Mutex
	d        Deps
	// w holds the agents' waits on the processes of the workspaces on this
	// node: the engine holds nobody's call.
	w *host.Waits
	// limiter is the node's count of background processes, shared by every
	// engine.
	limiter *engine.Limiter

	mu sync.Mutex
	// live are the engines of the workspaces in use, by actor (live.go).
	live map[string]*slot
	// side is what the module holds of a workspace beside the engine: its
	// browser.
	side map[string]*side
	// lock is the module's hold on its coding home (homelock.go).
	lock homeLock
	// use, when set, replaces the local place for every workspace: the
	// tests' seam (place.go), guarded by useMu.
	useMu sync.RWMutex
	use   place
	// remoteOn is the backend a workspace is opened on, "" for this node's
	// own engines: set only by the tests' seam, never by a configuration.
	remoteOn string
	// daemons are the callers of the hosts' daemons by actor (remote_place.go).
	rmu     sync.Mutex
	daemons map[string]*dialed
	// emptied is, by actor, the generation of a host whose machine the backend ended and a request made
	// again, empty (remote_wake.go): a save that meets it has nothing to save and says so.
	emu     sync.Mutex
	emptied map[string]int
	// sweeping says a pass of Reconcile is running on Run's behalf, sweeps
	// waits for it at Run's end.
	sweeping atomic.Bool
	sweeps   sync.WaitGroup
	// orphaning says a pass of SweepOrphans is running on Run's behalf;
	// orphans is when each host no workspace claimed was first seen so (for a
	// host whose backend does not say when it was made), by omu.
	orphaning atomic.Bool
	omu       sync.Mutex
	orphans   map[provision.HostRef]time.Time
	env       string
	foreign   map[provision.HostRef]bool
	// active is when each workspace on a host was last written to its row as
	// in use (touch), by amu.
	amu sync.Mutex
	// retryAt is when a failed save-and-end of a host that keeps no disk may be tried again, by actor, by amu.
	retryAt map[string]time.Time
	// flight is how many calls run on this node against each actor's host (remote_calls.go), by amu.
	flight map[string]int
	active map[string]time.Time
	// why is the last thing that went wrong with a host that is being made, by actor, in this
	// process (remote_advance.go): what the host's loss says when its deadline passes.
	whyMu sync.Mutex
	why   map[string]string
	// procs is what the node keeps in memory of the processes of the
	// workspaces on hosts (remote_process.go).
	procs *processKeep
}

var (
	_ module.Module        = (*Module)(nil)
	_ module.ActorForker   = (*Module)(nil)
	_ module.SessionPurger = (*Module)(nil)
)

// New builds the module over d.
func New(d Deps) (*Module, error) {
	if d.Store == nil || d.Clock == nil || d.IDs == nil {
		return nil, domain.Internal("coding: a store, a clock and ids are required", nil)
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.PruneEvery <= 0 {
		d.PruneEvery = DefaultPruneEvery
	}
	if d.WatchEvery <= 0 {
		d.WatchEvery = DefaultWatchEvery
	}
	if d.After == nil {
		d.After = time.After
	}
	if d.Tick == nil {
		d.Tick = d.After
	}
	if d.ProvisionDeadline <= 0 {
		d.ProvisionDeadline = DefaultProvisionDeadline
	}
	if d.ReconcileEvery <= 0 {
		d.ReconcileEvery = DefaultReconcileEvery
	}
	if d.IdleStop == 0 {
		d.IdleStop = DefaultIdleStop
	}
	if d.OrphanEvery <= 0 {
		d.OrphanEvery = DefaultOrphanEvery
	}
	if d.OrphanGrace <= 0 {
		d.OrphanGrace = DefaultOrphanGrace
	}
	if d.ProcessPollEvery <= 0 {
		d.ProcessPollEvery = DefaultProcessPollEvery
	}
	if err := checkBackends(d); err != nil {
		return nil, err
	}
	m := &Module{d: d, limiter: engine.NewLimiter(engine.MaxNodeProcesses), live: map[string]*slot{}, side: map[string]*side{}, daemons: map[string]*dialed{}, procs: newProcessKeep(), active: map[string]time.Time{}, retryAt: map[string]time.Time{}, flight: map[string]int{}, why: map[string]string{}}
	w, err := host.New(host.Deps{Store: d.Store, Clock: d.Clock, IDs: d.IDs, MaxTimeout: d.MaxTimeout, Logger: d.Logger, Session: m.sessionOfActor})
	if err != nil {
		return nil, err
	}
	m.w = w
	return m, nil
}

// Backends are the names of the host backends this node was given, sorted:
// what coding.workspace.provisioner may name besides local. None: every
// workspace of this node is local.
func (m *Module) Backends() []string {
	names := make([]string, 0, len(m.d.Provisioners))
	for n := range m.d.Provisioners {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// engineDeps is what every engine of a module built over d is built over:
// the node's part of the engine's configuration, and the hooks the node
// has, each made for one workspace by engineConfig.
func engineDeps(m *Module, d Deps) engine.Config {
	c := engine.Config{Clock: d.Clock, IDs: d.IDs, Git: d.Git, GitMissing: d.GitMissing, Quota: d.Quota, Limiter: m.limiter,
		Sandbox: d.Sandbox, Proxy: d.Proxy, UserHome: d.UserHome, PATH: d.PATH, Bash: d.Bash,
		MaxTimeout: d.MaxTimeout, MaxOutputChars: d.MaxOutputChars, MaxOutputBytes: d.MaxOutputBytes,
		LostReason: LostReason, Check: d.Check, After: d.After, Logger: d.Logger, IsSecretRef: domain.IsSecretRef,
		SecretLabel: secretLabel, Protected: protectedNames()}
	if g := d.Git; g != nil {
		// no command reads the other workspaces' trees, the mirrors or the
		// engines' states
		c.Hidden = append(c.Hidden, g.Home())
	}
	if rt := m.runtimeBase(); rt != "" {
		c.Hidden = append(c.Hidden, rt)
	}
	return c
}

// secretLabel is what stands in a command's output and a page's text for
// the value of a secret: the setting that named it, coding.env.<name>.
func secretLabel(name string) string { return "[coding.env." + name + "]" }

// protectedNames are Arbor's own files no operation writes and no confined
// command can, at any depth, each with why (the engine protects its own
// list beside them and knows nothing of these).
func protectedNames() map[string]string {
	return map[string]string{
		".arbor":     "it configures an agent (it can run commands or grant tools)",
		"arbor.yaml": "it holds the project's secrets block, so the whole file is refused",
	}
}

// sessionOfActor is a workspace actor's session as its row names it.
func (m *Module) sessionOfActor(ctx context.Context, actor string) (host.SessionRef, error) {
	w, err := m.d.Store.Get(ctx, actor)
	if err != nil {
		return host.SessionRef{}, err
	}
	return hostRef(w), nil
}

func hostRef(w Workspace) host.SessionRef {
	return host.SessionRef{ID: w.Session, App: w.App, Partition: w.Partition}
}

func refOf(w Workspace) module.SessionRef {
	return module.SessionRef{ID: w.Session, App: w.App, Partition: w.Partition}
}

// post posts the workspace actor a process notice.
func (m *Module) post(ctx context.Context, s host.SessionRef, actor string) error {
	_, _, err := m.d.Post.Post(ctx, module.SessionRef{ID: s.ID, App: s.App, Partition: s.Partition}, actor, mustJSON(map[string]any{"kind": host.NoticeKind}))
	return err
}

// Run is the module's node service: at its start the runtime root's path
// written in the coding home (RuntimeDirFile) and logged, the runtime
// directories no workspace needs swept (sweepRuntime), the work trees no row
// names swept while the coding home's lock is held (sweepTrees), and the engines of the
// workspaces this node holds that need one (a running process in their
// state, a held wait) brought back; then, until ctx is done, every
// WatchEvery each live engine's watch (in the order of its actor) and the
// held waits' deadlines, and every PruneEvery the prune of the trees of the
// workspaces closed longer ago than their keep; then every engine is closed
// (its processes killed, the rows left open) and every browser closed, and
// the runtime root removed when it holds no key (dropEmptyRuntimeRoot).
func (m *Module) Run(ctx context.Context) {
	m.announceRuntime(ctx)
	m.sweepRuntime(ctx)
	m.sweepTrees(ctx)
	m.recoverPlaces(ctx)
	m.sweepPurges(ctx) // a purge a stop left owed is told again at the start (purge.go)
	defer func() {
		m.sweeps.Wait()
		stopping := context.WithoutCancel(ctx)
		m.stop(stopping, "the node stopped")
		m.dropEmptyRuntimeRoot(stopping)
	}()
	watch, prune := m.d.Tick(m.d.WatchEvery), m.d.Tick(m.d.PruneEvery)
	// the hosts' sweep runs only on a node that was given provisioners, so
	// a node without any arms no timer for it
	var reconcile, orphans <-chan time.Time
	if len(m.d.Provisioners) > 0 {
		reconcile = m.d.Tick(m.d.ReconcileEvery)
		orphans = m.d.Tick(m.d.OrphanEvery)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-reconcile:
			m.sweepAsync(ctx)
			reconcile = m.d.Tick(m.d.ReconcileEvery)
		case <-orphans:
			m.orphansAsync(ctx)
			orphans = m.d.Tick(m.d.OrphanEvery)
		case <-watch:
			if err := m.Watch(ctx); err != nil {
				m.d.Logger.WarnContext(ctx, "coding: the watcher's pass failed", slog.Any("error", err))
			}
			m.pollTick(ctx)
			watch = m.d.Tick(m.d.WatchEvery)
		case <-prune:
			if n, err := m.Prune(ctx); err != nil {
				m.d.Logger.WarnContext(ctx, "coding: the prune pass failed", slog.Any("error", err))
			} else if n > 0 {
				m.d.Logger.InfoContext(ctx, "coding: pruned closed workspaces", slog.Int("workspaces", n))
			}
			m.sweepPurges(ctx)
			prune = m.d.Tick(m.d.PruneEvery)
		}
	}
}

// Watch is one pass of the watcher: each live engine's watch (its ports,
// its quota, the wake it owes), in the order of its actor, then each
// workspace with a wait past its deadline (or a notice owed) told.
func (m *Module) Watch(ctx context.Context) error {
	var first error
	for _, p := range m.places() {
		// a failed pass is logged by its place (the local one, per
		// workspace) and by Run, which logs the error Watch answers
		if err := p.Watch(ctx); err != nil && first == nil {
			first = err
		}
	}
	if m.d.Post != nil {
		if err := m.w.Tick(ctx, m.postDue); err != nil {
			m.d.Logger.WarnContext(ctx, "coding: the waits' deadlines could not be read", slog.Any("error", err))
		}
	}
	return first
}

// Prune removes the trees and the engines' states of the workspaces closed
// longer ago than their keep, and marks them pruned; the branches stay in
// the mirror, and a runtime directory a close left is removed under the
// guard. It answers how many it pruned.
func (m *Module) Prune(ctx context.Context) (int, error) {
	g := m.d.Git
	if g == nil && len(m.d.Provisioners) == 0 {
		return 0, nil
	}
	m.forgetCalls(ctx)
	now := m.d.Clock.Now()
	ws, err := m.d.Store.Closed(ctx, now, 100)
	if err != nil {
		return 0, err
	}
	n := 0
	var failed error
	for _, w := range ws {
		if w.ClosedAt.Add(PolicyOf(w).keepFor()).After(now) {
			continue
		}
		if g == nil && !w.Host.Remote() {
			continue // a tree of this node's, which a node with no git cannot remove
		}
		if w.Host.Remote() {
			// a host that cannot be destroyed (an unreachable backend) is
			// recorded and the pass goes on to the rows behind it, each under
			// a bound of its own
			step, cancel := context.WithTimeout(ctx, hostStepTimeout)
			err := m.removeTree(step, w)
			cancel()
			if err != nil {
				m.d.Logger.WarnContext(ctx, "coding: a closed workspace's host could not be destroyed; the prune goes on", slog.String("workspace", w.Actor), slog.Any("error", err))
				if failed == nil {
					failed = err
				}
				continue
			}
		} else if err := m.removeTree(ctx, w); err != nil {
			return n, err
		}
		// a close that left its runtime directory (its engine answered
		// Unfinished) is let go here under the guard, the sweep's rule
		m.removeRuntimeOf(ctx, w.Session, []Workspace{w})
		if err := m.d.Store.Prune(ctx, w.Actor); err != nil {
			return n, err
		}
		n++
	}
	return n, failed
}

// removeTree removes a workspace's work tree (its branch stays in the
// repository) and its engine's state.
//
// The tree goes at once, with no guard, unlike the runtime directory
// (keyGuard), and on purpose: a purge is explicit and final and must leave
// no tree behind; a tree held back here has nothing that comes for it
// later; and an age walk over a tree of thousands of files on every removal
// is not worth it. What a detached writer does after the tree is gone is
// recreate a few files under a path an open already treats as an orphan
// (place, open.go: removed and placed again, never adopted). The detached
// process itself is the engine's to cure, in its sweep by marker (its next
// version), not here. The runtime directory keeps its guard even after a
// clean close.
func (m *Module) removeTree(ctx context.Context, w Workspace) error {
	return m.placeOf(w).Remove(ctx, w)
}

// Store is the module's store (for tests and the composition root).
func (m *Module) Store() Store { return m.d.Store }

// WaitStore is the module's store of the agents' held waits.
func (m *Module) WaitStore() host.Store { return m.d.Store }

// Approvals is the module's store of the session's approvals.
func (m *Module) Approvals() ApprovalStore { return m.d.Store }

// Git is the module's git, nil on a node without one.
func (m *Module) Git() *gitws.Git { return m.d.Git }

// Browser is the node's browser runtime, nil when it has none.
func (m *Module) Browser() Browser { return m.d.Browser }

// Sandboxes is the node's sandboxes, nil on a node built without them.
func (m *Module) Sandboxes() *sandbox.Node { return m.d.Sandbox }

// side is what the module holds of a workspace beside the engine.
type side struct {
	mu      sync.Mutex
	browser BrowserSession
}

func (m *Module) sideOf(actor string) *side {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.side[actor]
	if !ok {
		l = &side{}
		m.side[actor] = l
	}
	return l
}

// dropSide ends what the module holds of a workspace beside the engine:
// its browser closed.
func (m *Module) dropSide(actor string) {
	m.mu.Lock()
	l, ok := m.side[actor]
	delete(m.side, actor)
	m.mu.Unlock()
	if !ok {
		return
	}
	l.mu.Lock()
	browser := l.browser
	l.browser = nil
	l.mu.Unlock()
	if browser != nil {
		_ = browser.Close()
	}
}

// dropLive ends what the node holds of a workspace: the module's side of
// it, then its engine (its processes killed, its endpoint closed, its
// state let go).
func (m *Module) dropLive(ctx context.Context, w Workspace, reason string) {
	m.dropSide(w.Actor)
	if err := m.placeOf(w).End(ctx, w, reason); err != nil {
		m.d.Logger.WarnContext(ctx, "coding: a workspace's place could not be let go", slog.String("workspace", w.Actor), slog.Any("error", err))
	}
}

// stop ends what the node holds of every workspace, the rows left as they
// are: a node that starts again brings back the engines it needs.
func (m *Module) stop(ctx context.Context, reason string) {
	m.mu.Lock()
	actors := make([]string, 0, len(m.side))
	for a := range m.side {
		actors = append(actors, a)
	}
	m.mu.Unlock()
	for _, a := range actors {
		m.dropSide(a)
	}
	for _, p := range m.places() {
		p.Stop(ctx, reason)
	}
}

// ---- the catalog ----------------------------------------------------------------------------

// Name is "coding".
func (m *Module) Name() string { return Name }

// Declare takes uses.coding as null or {}: what a workspace may do is the
// environment's (the coding.* settings), never the bundle's.
func (m *Module) Declare(decl json.RawMessage) (module.Declared, error) {
	t := strings.TrimSpace(string(decl))
	if t == "" || t == "null" {
		return json.RawMessage(`{}`), nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(decl, &obj); err != nil {
		return nil, domain.Invalid("uses.coding is {} (or null): the repositories and the policy are the environment's coding.* settings",
			domain.FieldDetail("", "format.object", err.Error()))
	}
	for k := range obj {
		return nil, domain.Invalid("uses.coding takes no configuration: the repositories and the policy are the environment's coding.* settings",
			domain.FieldDetail(k, "unknown", "set coding.* in the environment's settings instead"))
	}
	return json.RawMessage(`{}`), nil
}

// Actions: read, write and run.
func (m *Module) Actions() []module.Action {
	return []module.Action{
		{Name: ActionRead, Description: "read a session's workspaces: the listing, status, log and diff"},
		{Name: ActionWrite, Description: "change a session's workspaces: the file operations, commit, checkout and push"},
		{Name: ActionRun, Description: "run commands in a session's workspaces"},
	}
}

// Views: none yet (the console's handoff names the workspace card).
// Settings is the module's section of the configuration, coding.*
// (SettingsFace).
func (m *Module) Settings() *module.Settings { return SettingsFace() }

func (m *Module) Views() []module.View { return nil }

// ---- the kernel's lifecycle -----------------------------------------------------------------

// SessionClosed ends every workspace of the session still open: a dirty
// tree is committed as the final checkpoint, and the tree is kept for
// coding.keep.
func (m *Module) SessionClosed(ctx context.Context, s module.SessionRef) error {
	ws, err := m.rowsOf(ctx, s.ID)
	if err != nil {
		return err
	}
	for _, w := range ws {
		if w.State != StateOpen && w.State != StateForked {
			continue
		}
		keep := false
		if w.State == StateOpen {
			cp, err := m.finalCheckpointOf(ctx, w, "the session closed")
			switch {
			case err == nil && cp != nil:
				keep = cp.Save.Kept()
			case err != nil && w.Host.Remote():
				// the session's close cannot be refused: a host whose work
				// could not be saved is stopped and its disk kept
				m.d.Logger.WarnContext(ctx, "coding: a workspace's work could not be saved when its session closed; its host is stopped and its disk kept",
					slog.String("workspace", w.Actor), slog.Any("error", err))
				keep = true
			case err != nil:
				return err
			}
		}
		// the session is closed: nobody waits on its agents' calls
		if _, err := m.closeWorkspace(ctx, w, keep); err != nil {
			return err
		}
	}
	return nil
}

// closeWorkspace ends one workspace: its engine closed (its processes
// killed), its row closed now, and the agents' calls held on its processes
// answered from what its engine's end left (host.Waits.Ended), for the
// caller to deliver.
//
// keep (a host that holds work no save carried) stops the host and keeps its
// disk, to be destroyed by the prune when the workspace's keep is out, in
// place of destroying it now.
func (m *Module) closeWorkspace(ctx context.Context, w Workspace, keep bool) ([]host.PendingAnswer, error) {
	m.dropSide(w.Actor)
	// a host already stopped holds its disk for a reason: it is destroyed
	// now only when what it holds was saved after the last work on it
	if w.Host.State == HostStopped && (w.Host.SavedAt.IsZero() || w.Host.SavedAt.Before(w.Host.ActiveAt)) && m.capsOf(w.Host.Backend).KeepsDisk {
		keep = true
	}
	if keep && w.Host.Remote() && !m.capsOf(w.Host.Backend).KeepsDisk {
		// a backend that keeps no disk keeps nothing: a host holding work no save carried is left
		// running, and the sweep tries the save again (advanceOpen) until it is whole or the
		// backend ends the host; a delete or a purge destroys it, saying what it held
		m.d.Logger.WarnContext(ctx, "coding: a workspace's work could not be saved when it ended, and its host's disk is not kept: the host is left running and its save tried again until it is whole or the backend ends the host",
			slog.String("workspace", w.Actor))
		m.finalTable(ctx, remotePlace{m: m}, w)
		m.gateUntil(w.Actor, m.d.Clock.Now().Add(unkeptRetry))
		m.noteUnsaved(ctx, w, "the save when the workspace ended was not whole", m.d.Clock.Now())
		if cur, gerr := m.d.Store.Get(ctx, w.Actor); gerr == nil && cur.Host.State == HostOpen {
			at := m.d.Clock.Now().Add(unkeptRetry)
			_, _, _ = m.setHost(ctx, cur, func(h *HostPlacement) { h.NextAt = at })
		}
	} else if keep && w.Host.Remote() {
		p := remotePlace{m: m}
		m.finalTable(ctx, p, w)
		if err := m.keepHost(ctx, w, "the workspace ended with work on it that was not saved"); err != nil {
			return nil, err
		}
	} else if err := m.placeOf(w).End(ctx, w, "the workspace ended"); err != nil {
		return nil, err
	}
	if err := m.d.Store.Close(ctx, w.Actor, m.d.Clock.Now()); err != nil {
		return nil, err
	}
	return m.w.Ended(ctx, w.Actor, func(ctx context.Context) ([]engine.ProcessView, error) {
		// under the lock the listing reads the state under too
		return m.placeOf(w).Kept(ctx, w)
	})
}

// SessionDeleted removes the session's work trees, engines' states and
// runtime directories (those keyGuard lets go) and then its rows, its approvals and its waits (a removal made again finds no
// rows). The branches stay in the mirror; a pushed branch is the person's.
func (m *Module) SessionDeleted(ctx context.Context, s module.SessionRef) error {
	ws, err := m.rowsOf(ctx, s.ID)
	if err != nil {
		return err
	}
	// what the purge will need to erase the branches, before the rows go
	// (a workspace on a host has no mirror here and notes nothing)
	if err := m.notePurge(s.ID, ws); err != nil {
		return err
	}
	had := backendsOf(ws)
	for _, w := range ws {
		m.dropLive(ctx, w, "the session was deleted")
	}
	for _, w := range ws {
		if w.State == StatePruned {
			continue
		}
		if err := m.removeTree(ctx, w); err != nil {
			return err
		}
	}
	// each workspace's runtime directory, under the guard (runtimedir.go):
	// one the guard keeps is left for the next start's sweep
	m.removeRuntimeOf(ctx, s.ID, ws)
	// a host made after its row was read, or whose handle the row never held,
	// is found by its label: asked only of the backends of the rows this
	// session had, and before the rows go, so a failure is tried again
	if err := m.destroyLabelled(ctx, s.ID, had); err != nil {
		return err
	}
	if _, err := m.d.Store.DeleteSession(ctx, s.ID); err != nil {
		return err
	}
	for _, w := range ws {
		m.w.Forget(w.Actor)
	}
	return nil
}

// SessionPurged makes sure no host of the session outlives its purge: every
// remote row it still has has its host destroyed and its row removed, and any
// host of its sessions a provisioner still lists (made after the rows went, or
// whose row was removed before its destroy) is destroyed by the label it was
// made with. A failure is the error, so the purge reports it and is tried
// again. Local rows are SessionDeleted's, as before.
func (m *Module) SessionPurged(ctx context.Context, s module.SessionRef) error {
	// two independent erasures, each idempotent and owed when it fails: a
	// workspace's host (a remote one's, destroyed with its disk) and its
	// branch in the mirror (the purge record, purge.go). Both run; the first
	// failure is the call's, so it stays owed and is told again.
	errHosts := m.purgeHosts(ctx, s)
	errMirror := m.purgeMirror(ctx, s)
	if errHosts != nil {
		return errHosts
	}
	return errMirror
}

// purgeHosts is what SessionPurged does for workspaces on a host: ends each
// host and deletes its row, then destroys what its backends still list under
// the session's label.
func (m *Module) purgeHosts(ctx context.Context, s module.SessionRef) error {
	if len(m.d.Provisioners) == 0 {
		return nil
	}
	ws, err := m.rowsOf(ctx, s.ID)
	if err != nil {
		return err
	}
	had := backendsOf(ws)
	for _, w := range ws {
		if !w.Host.Remote() {
			continue
		}
		if err := m.endHost(ctx, w); err != nil {
			return err
		}
		if _, _, err := m.d.Store.Delete(ctx, w.Actor); err != nil {
			return err
		}
	}
	// a session that never had a workspace on a host asks no provisioner
	// anything; one that did has what its backends still list under its label
	// destroyed (the rows are normally gone by now, a session's delete having
	// removed them: its own call asks the same of its backends, and the orphan
	// sweep is the net for the rest)
	return m.destroyLabelled(ctx, s.ID, had)
}

// SessionForked without the fork's actor ids copies nothing: a workspace
// is an actor's, and an actor the fork does not name has no copy.
func (m *Module) SessionForked(ctx context.Context, from, to module.SessionRef, at int64, asOf time.Time) error {
	return m.SessionForkedAs(ctx, from, to, at, asOf, nil)
}

// SessionForkedAs gives each copied workspace actor a forked row: its
// origin, the origin's mirror and policy, no tree yet. The fork's actor
// makes its tree at its first operation, at the head its own state records
// (the head at the fork's position), on a branch of its own
// (docs/2026-11-09-design-coding-tools.md §4). A workspace opened after the fork's
// position (asOf) is not copied; a repeat changes nothing.
func (m *Module) SessionForkedAs(ctx context.Context, from, to module.SessionRef, _ int64, asOf time.Time, actors map[string]string) error {
	ws, err := m.rowsOf(ctx, from.ID)
	if err != nil {
		return err
	}
	for _, w := range ws {
		id, ok := actors[w.Actor]
		if !ok || (!asOf.IsZero() && w.OpenedAt.After(asOf)) {
			continue
		}
		// the fork's own branch is made now, at the origin's recorded head, so
		// that a purge of the origin's branch leaves the fork's commits
		// reachable by the fork's ref (a workspace on a host has no mirror
		// here, and one with no head has no commit to hold)
		if g := m.d.Git; g != nil && w.Mirror != "" && w.Head != "" {
			if err := g.CreateBranch(ctx, w.Mirror, BranchOf(to.ID, w.Name), w.Head); err != nil {
				return err
			}
		}
		f := Workspace{Actor: id, Session: to.ID, App: to.App, Partition: to.Partition, Name: w.Name, Alias: w.Alias, Local: w.Local, Remote: w.Remote,
			Mirror: w.Mirror, Base: w.Head, Head: w.Head, State: StateForked, Origin: w.Actor, Policy: w.Policy, OpenedAt: m.d.Clock.Now(), LeftOut: inheritedLeftOut(w.LeftOut)}
		if _, _, err := m.d.Store.Create(ctx, f); err != nil {
			return err
		}
	}
	return nil
}

// ExportedWorkspace is one workspace as a session's archive keeps it: what
// it was a clone of and where its branch stood, never the node's paths.
type ExportedWorkspace struct {
	Actor  string `json:"actor"`
	Name   string `json:"name"`
	Alias  string `json:"alias,omitempty"`
	Remote string `json:"remote,omitempty"`
	Branch string `json:"branch,omitempty"`
	Base   string `json:"base,omitempty"`
	Head   string `json:"head,omitempty"`
	State  string `json:"state"`
	Origin string `json:"origin,omitempty"`
}

// SessionExport is the session's workspaces, in the store's order:
// {"workspaces": [ExportedWorkspace]}.
func (m *Module) SessionExport(ctx context.Context, s module.SessionRef) (json.RawMessage, error) {
	ws, err := m.rowsOf(ctx, s.ID)
	if err != nil {
		return nil, err
	}
	out := make([]ExportedWorkspace, 0, len(ws))
	for _, w := range ws {
		out = append(out, ExportedWorkspace{Actor: w.Actor, Name: w.Name, Alias: w.Alias, Remote: w.Remote, Branch: w.Branch,
			Base: w.Base, Head: w.Head, State: w.State, Origin: w.Origin})
	}
	return json.Marshal(struct {
		Workspaces []ExportedWorkspace `json:"workspaces"`
	}{out})
}

// rowOf is actor's row; not_found.workspace when it has none.
func (m *Module) rowOf(ctx context.Context, actor string) (Workspace, error) {
	return m.d.Store.Get(ctx, actor)
}

// rowsOf are the session's rows, by the time they opened, then by actor.
func (m *Module) rowsOf(ctx context.Context, session string) ([]Workspace, error) {
	return m.d.Store.List(ctx, session)
}

// ---- behaviors ------------------------------------------------------------------------------

// For is the module as one actor sees it.
func (m *Module) For(a module.ActorScope, _ module.Declared) module.Capability {
	return capability{m: m, a: a}
}

type capability struct {
	m *Module
	a module.ActorScope
}

// agent says the actor is an agent that may spawn workspaces: it gets the
// tools and the window text.
func (c capability) agent() bool {
	return c.a.Kind == domain.DefinitionAgent && listsWorkspace(c.a.Modules)
}

// Tools are the ws_ tools, for an agent that lists the workspace among its
// subagents.
func (c capability) Tools() []module.Tool {
	if !c.agent() {
		return nil
	}
	return c.m.tools(c.a)
}

// Methods are the workspace's, for the workspace actor alone: another
// actor reaches a workspace by a message to it.
func (c capability) Methods() map[string]module.Method {
	if c.a.Definition != Definition {
		return nil
	}
	return c.m.methods()
}

// Context names the repositories the agent may open.
func (c capability) Context(ctx context.Context) (string, error) {
	if !c.agent() {
		return module.NoContext(ctx)
	}
	return c.m.context(ctx, c.a)
}

// sweepPurges is SweepPurges for the node service: a failure is logged there
// and the sweep tries again at the next tick.
func (m *Module) sweepPurges(ctx context.Context) { _ = m.SweepPurges(ctx) }
