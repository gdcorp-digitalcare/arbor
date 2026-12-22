package arbor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/catalog"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/module"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/provision"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	codingpg "github.com/loaapp/arbor/module/coding/store/postgres"
	codingsqlite "github.com/loaapp/arbor/module/coding/store/sqlite"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/tools/mcp"
	"github.com/loaapp/arbor/usecase"
	"github.com/loaapp/workspace/egress"
	"github.com/loaapp/workspace/engine/gitws"
	"github.com/loaapp/workspace/engine/proxy"
	"github.com/loaapp/workspace/engine/sandbox"
)

// The coding module (docs/2026-11-09-design-coding-tools.md) is one of the node's
// standard modules: registered on every node, so every app may declare
// uses.coding (an environment refuses it with capability.arbor:coding: false, or narrows its repositories with {hosts}),
// unless the composer registered another module of the name (WithModule).
// Its rows (the workspaces, the approvals, the held waits) live beside the
// kernel's tables (CodingStore); its trees, mirrors and the engines' states
// under --coding-home.

// withCodingModule adds the coding module to mods and returns it (nil when
// a composer registered its own module of the name).
func withCodingModule(ctx context.Context, mods []module.Module, cfg Config, deps Deps, stores Stores, plane *secrets.Plane, clock domain.Clock, ids domain.IDGen, logger *slog.Logger) ([]module.Module, *codingmod.Module, *codingHost, error) {
	for _, m := range mods {
		if m != nil && m.Name() == codingmod.Name {
			return mods, nil, nil, nil
		}
	}
	store := deps.CodingStore
	if store == nil {
		var err error
		if store, err = CodingStore(ctx, stores.Coord); err != nil {
			return nil, nil, nil, err
		}
	}
	g, missing, err := codingGit(cfg, clock)
	if err != nil {
		return nil, nil, nil, err
	}
	sandboxes, err := codingSandboxes(ctx, cfg, logger)
	if err != nil {
		return nil, nil, nil, err
	}
	px, err := codingProxy(cfg, deps)
	if err != nil {
		return nil, nil, nil, err
	}
	home, _ := os.UserHomeDir()
	host := &codingHost{node: cfg.NodeID}
	resolver := deps.Secrets
	hosts, err := newCodingHosts(ctx, cfg, deps, plane, clock, ids, logger)
	if err != nil {
		return nil, nil, nil, err
	}
	reach, err := newRemoteReach(cfg, deps, clock, hosts.signers)
	if err != nil {
		_ = hosts.close()
		return nil, nil, nil, err
	}
	host.closeHosts = hosts.close
	if len(hosts.runtimes) > 0 {
		host.bootstrap = &bootstrapReader{HostBootstrapHash{hosts}}
	}
	// the module's own loop waits on the tests' seam (WithCodingAfter), or the composer's (CodingHosts.After, which wins); the wall's when neither
	tick := deps.CodingAfter
	if hosts.after != nil {
		tick = hosts.after
	}
	cd := codingmod.Deps{Store: store, Clock: clock, IDs: ids, Blobs: stores.Artifacts,
		Roots: cfg.CodingRoots, Quota: cfg.CodingQuota, Git: g, GitMissing: missing, Sandbox: sandboxes,
		Proxy: px, Runtime: CodingRuntime(g), PATH: os.Getenv("PATH"), UserHome: home, Bash: codingBash(), Node: cfg.NodeID,
		MaxTimeout: cfg.CodingMaxTimeout, MaxOutputChars: cfg.CodingMaxOutput, Browser: codingBrowserOf(cfg, deps, home),
		Answer: host, Post: host, Actors: stores.Coord, Config: codingConfig{catalog: stores.Catalog},
		Model: workspaceModel(stores.Coord),
		Fleet: host.fleet, Dial: reach.dial, HostClient: reach.client, Tick: tick,
		Secrets: func(ctx context.Context, in domain.SecretContext, ref string) (string, error) {
			return secrets.ResolveRef(ctx, resolver, in, ref)
		},
		Logger: logger,
		// the remote path: what the flags and the environment's settings turn on
		Provisioners: hosts.provisioners, HostToken: hosts.token, Bootstrap: hosts.bootstrap, ProvisionDeadline: pick(hosts.deadline, cfg.CodingHostDeadline),
		ReconcileEvery: cfg.CodingHostReconcile, ProcessPollEvery: cfg.CodingHostPoll, IdleStop: cfg.CodingHostIdleStop,
		OrphanEvery: cfg.CodingHostOrphanEvery, OrphanGrace: cfg.CodingHostOrphanGrace,
		HostMax:       provision.Size{CPUs: cfg.CodingHostMaxCPUs, MemoryBytes: cfg.CodingHostMaxMemoryMiB << 20, PIDs: cfg.CodingHostMaxPIDs},
		EngineVersion: WorkspaceEngineVersion(), AllowDevBuild: cfg.CodingHostAllowDevBuild}
	m, err := codingmod.New(cd)
	if err != nil {
		_ = hosts.close()
		return nil, nil, nil, err
	}
	hosts.environment.set(m.Environment)
	return append(append([]module.Module{}, mods...), m), m, host, nil
}

// HoldCodingHome takes the coding module's lock on its coding home
// (docs/2026-11-09-design-coding-tools.md, "A node owns its coding home") for a node
// about to run: conflict.coding_home when another running node holds it.
// release lets go of it once the node has stopped (a repeat does nothing);
// the operating system lets go of it when the process dies. A node with no
// coding module, or one with no coding home, holds nothing.
func (a *App) HoldCodingHome(ctx context.Context) (release func(), err error) {
	if a.Coding == nil {
		return func() {}, nil
	}
	if err := a.Coding.Hold(ctx); err != nil {
		return func() {}, err
	}
	return a.Coding.Release, nil
}

// workspaceModel is an agent's model configuration as its session pins it
// (domain.SessionParams.Models, by definition name, its provider resolved
// at creation): what the coding module offers ws_patch by.
func workspaceModel(coord interface {
	GetSession(ctx context.Context, id string) (domain.Session, error)
}) func(ctx context.Context, s module.SessionRef, definition string) (domain.ModelConfig, bool, error) {
	return func(ctx context.Context, s module.SessionRef, definition string) (domain.ModelConfig, bool, error) {
		sess, err := coord.GetSession(ctx, s.ID)
		if err != nil {
			return domain.ModelConfig{}, false, err
		}
		cfg, ok := domain.ParamsOf(sess).Models[definition]
		return cfg, ok, nil
	}
}

// codingProxy is the node's egress proxy for the workspaces' processes,
// over the node's address guard (--http-allow; the node's own address
// always refused) and its resolver.
func codingProxy(cfg Config, deps Deps) (*proxy.Proxy, error) {
	var self []string
	if cfg.Listen != "" {
		self = append(self, cfg.Listen)
	}
	guard, err := egress.New(cfg.HTTPAllow, self)
	if err != nil {
		return nil, domain.Invalid("--http-allow takes CIDRs and host:port pairs", domain.FieldDetail("http_allow", "format", err.Error()))
	}
	o := proxy.Options{Guard: guard}
	if deps.HTTPResolver != nil {
		o.Resolver = deps.HTTPResolver
	}
	return proxy.New(o), nil
}

// codingBrowserOf is the workspaces' browser runtime: a composer's
// (WithCodingBrowser), else the command --coding-browser names, else none.
func codingBrowserOf(cfg Config, deps Deps, home string) codingmod.Browser {
	if deps.CodingBrowser != nil {
		return deps.CodingBrowser
	}
	argv := strings.Fields(cfg.CodingBrowser)
	if len(argv) == 0 {
		return nil
	}
	browsers := os.Getenv("PLAYWRIGHT_BROWSERS_PATH")
	if browsers == "" && home != "" {
		browsers = filepath.Join(home, ".cache", "ms-playwright")
		if goruntime.GOOS == "darwin" {
			browsers = filepath.Join(home, "Library", "Caches", "ms-playwright")
		}
	}
	b := &mcpBrowser{argv: argv, env: map[string]string{}}
	if goruntime.GOOS == "darwin" {
		// its process singleton's socket
		b.writable = append(b.writable, "/private/tmp/.org.chromium.Chromium*", "/private/tmp/.com.google.Chrome*")
		// Chromium writes beside its profile under the user's Darwin temp
		if out, err := exec.Command("/usr/bin/getconf", "DARWIN_USER_TEMP_DIR").Output(); err == nil {
			if dt, err := filepath.EvalSymlinks(strings.TrimSpace(string(out))); err == nil {
				b.writable = append(b.writable, filepath.Join(dt, "com.google.chrome.for.testing*"), filepath.Join(dt, "org.chromium.Chromium*"),
					filepath.Join(dt, ".org.chromium.Chromium*"), filepath.Join(dt, ".com.google.Chrome*"))
			}
		}
	}
	if browsers != "" {
		b.env["PLAYWRIGHT_BROWSERS_PATH"], b.browsers = browsers, browsers
		b.readable = append(b.readable, browsers)
	}
	for _, a := range argv {
		if !filepath.IsAbs(a) {
			continue
		}
		dir := filepath.Dir(a)
		// a package's cli.js reads its whole node_modules tree
		if i := strings.LastIndex(dir, string(filepath.Separator)+"node_modules"+string(filepath.Separator)); i >= 0 {
			dir = dir[:i]
		} else if strings.HasSuffix(dir, string(filepath.Separator)+"bin") {
			dir = filepath.Dir(dir)
		}
		b.readable = append(b.readable, dir)
	}
	return b
}

// mcpBrowser is the browser runtime over tools/mcp: playwright-mcp the
// module started, spoken to over stdio.
type mcpBrowser struct {
	argv, readable, writable []string
	env                      map[string]string
	// browsers is where its browsers are installed ("": unknown, not checked)
	browsers string
}

func (b *mcpBrowser) Argv() []string         { return append([]string{}, b.argv...) }
func (b *mcpBrowser) Readable() []string     { return append([]string{}, b.readable...) }
func (b *mcpBrowser) Writable() []string     { return append([]string{}, b.writable...) }
func (b *mcpBrowser) Env() map[string]string { return b.env }

func (b *mcpBrowser) Connect(ctx context.Context, cmd *exec.Cmd) (codingmod.BrowserSession, error) {
	if b.browsers != "" && !chromiumInstalled(b.browsers) {
		return nil, domain.New(codingmod.CodeBrowsersMissing, "the browsers directory holds no Chromium").WithRetryable(false)
	}
	s, err := mcp.Command(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return mcpBrowserSession{s}, nil
}

// chromiumInstalled says Playwright's browsers directory holds a Chromium
// (its entries are named chromium-<revision>, chromium_headless_shell-<revision>):
// read before the server starts, never from what the server says.
func chromiumInstalled(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "chromium") {
			return true
		}
	}
	return false
}

type mcpBrowserSession struct{ s *mcp.Session }

func (s mcpBrowserSession) Call(ctx context.Context, tool string, args json.RawMessage) (codingmod.BrowserResult, error) {
	r, err := s.s.Call(ctx, tool, args)
	if err != nil {
		return codingmod.BrowserResult{}, err
	}
	out := codingmod.BrowserResult{Text: r.Text, IsError: r.IsError}
	for _, img := range r.Images {
		out.Images = append(out.Images, codingmod.BrowserImage{MIME: img.MIME, Data: img.Data})
	}
	return out, nil
}

func (s mcpBrowserSession) Close() error { return s.s.Close() }

// codingBash is the node's bash, found on its PATH at boot ("": /bin/bash).
func codingBash() string {
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	return ""
}

// CodingRuntime is where the workspaces' Unix sockets live: a short path
// under the system's temporary directory, one per coding home (a socket's
// path is at most 104 bytes on macOS).
func CodingRuntime(g *gitws.Git) string {
	if g == nil {
		return ""
	}
	sum := sha256.Sum256([]byte(g.Home()))
	base := os.TempDir()
	if fi, err := os.Stat("/tmp"); err == nil && fi.IsDir() {
		base = "/tmp" // shorter than macOS's per-user temporary directory
	}
	return filepath.Join(base, "arbor-cw-"+hex.EncodeToString(sum[:4]))
}

// codingSandboxes are the node's sandboxes: each OS strategy looked for at
// boot (its binary on the PATH, a probe), the operator's --coding-sandbox
// (an unknown strategy refuses the boot).
func codingSandboxes(ctx context.Context, cfg Config, logger *slog.Logger) (*sandbox.Node, error) {
	allowed, err := sandbox.ParseAllowed(strings.Join(cfg.CodingSandbox, ","))
	if err != nil {
		return nil, domain.Invalid(err.Error())
	}
	probes := sandbox.Detect(ctx, sandbox.DetectOptions{GOOS: goruntime.GOOS, LookPath: exec.LookPath, Temp: os.TempDir(), Helper: cfg.CodingHelper})
	node := sandbox.NewNode(probes, allowed, cfg.CodingHelper)
	if auto := node.Auto(); auto == "" {
		logger.InfoContext(ctx, "coding: no sandbox this node allows can run here: every workspace command is refused", slog.Any("allowed", allowed))
	} else {
		logger.InfoContext(ctx, "coding: workspace commands run sandboxed", slog.String("auto", auto), slog.Any("allowed", allowed))
	}
	return node, nil
}

// codingFacts is the coding module's line of the node's reflection, and
// the warning a node allowing none carries.
func codingFacts(m *codingmod.Module) (*domain.NodeCoding, []domain.NodeWarning) {
	if m == nil || m.Sandboxes() == nil {
		return nil, nil
	}
	n := m.Sandboxes()
	out := &domain.NodeCoding{Allowed: n.Allowed(), Auto: n.Auto(), Sandboxes: []domain.NodeSandbox{}}
	if b := m.Browser(); b != nil {
		out.Browser = strings.Join(b.Argv(), " ")
	}
	for _, p := range n.Probes() {
		out.Sandboxes = append(out.Sandboxes, domain.NodeSandbox{Name: p.Name, Available: p.Available, Reason: p.Reason})
	}
	var warnings []domain.NodeWarning
	for _, a := range out.Allowed {
		if a == sandbox.None {
			warnings = append(warnings, domain.NodeWarning{Code: domain.WarningCodingSandboxNone,
				Reason: "--coding-sandbox lists none: an environment's coding.sandbox none runs a workspace's commands with no OS isolation (a dev box's choice): a command there can write the repository's git configuration, so a repository's auth is refused with it (at the settings' write, at a workspace's open and at its push): it could redirect the push or the mirror's fetch and obtain the token"})
		}
	}
	return out, warnings
}

// CodingIdentity is who the module answers a held call as: the coding
// service, the platform's machinery, privileged to answer an external hold
// (domain.Caller.MayAnswer); no completion token travels.
func CodingIdentity() domain.Identity { return domain.ServiceIdentity(codingmod.Name) }

// codingHost is the module's way to the node (codingmod.Answerer): the
// post use case, read when a call runs (bind, once the App's use cases are
// built).
var _ codingmod.IdentifiedPoster = (*codingHost)(nil)

type codingHost struct {
	mu   sync.RWMutex
	a    *App
	node string
	// closeHosts lets go of what the remote path holds (the Docker client);
	// never nil once built.
	closeHosts func() error
	// bootstrap is the operator's read of a runtime's bootstrap hash; nil without the AgentCore backend
	bootstrap *bootstrapReader
}

// pick is the first duration that is set.
func pick(ds ...time.Duration) time.Duration {
	for _, d := range ds {
		if d != 0 {
			return d
		}
	}
	return 0
}

func (h *codingHost) bind(a *App) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.a = a
}

// Answer posts the workspace's answer to the agent's held call: a
// client_event of subtype call_answer, as the coding service (the module
// checked first that the call was sent to the answering workspace), which
// the post checks as any answer (domain.CheckCallAnswer).
func (h *codingHost) Answer(ctx context.Context, s module.SessionRef, agent string, in domain.AnswerInput) error {
	h.mu.RLock()
	a := h.a
	h.mu.RUnlock()
	if a == nil {
		return domain.Unavailable("coding: the node is not wired yet", nil)
	}
	ctx = domain.WithIdentity(ctx, CodingIdentity())
	c, err := a.Callers.Session(ctx, s.ID)
	if err != nil {
		return err
	}
	payload := map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": in.CallID}
	if in.Error != nil {
		payload["error"] = *in.Error
	} else {
		payload["result"] = in.Result
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return domain.Internal("coding: encode the answer", err)
	}
	_, err = a.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: agent, Kind: domain.KindClientEvent, Payload: raw})
	return err
}

// fleet is how many other live nodes share this node's fleet (the fleet
// hash every node reflects into): a local workspace is refused when there
// are any.
func (h *codingHost) fleet(ctx context.Context) (int, error) {
	h.mu.RLock()
	a := h.a
	h.mu.RUnlock()
	if a == nil || a.ListNodes.Store == nil {
		return 0, nil
	}
	nodes, err := a.ListNodes.Do(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, x := range nodes {
		if !x.Stale && x.ID != h.node {
			n++
		}
	}
	return n, nil
}

// Post posts an operator's operation to a workspace as the coding service.
func (h *codingHost) Post(ctx context.Context, s module.SessionRef, actor string, payload json.RawMessage) (int64, string, error) {
	h.mu.RLock()
	a := h.a
	h.mu.RUnlock()
	if a == nil {
		return 0, "", domain.Unavailable("coding: the node is not wired yet", nil)
	}
	ctx = domain.WithIdentity(ctx, CodingIdentity())
	c, err := a.Callers.Session(ctx, s.ID)
	if err != nil {
		return 0, "", err
	}
	res, err := a.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: actor, Kind: domain.KindUserMsg, Payload: payload})
	return res.Seq, res.MessageID, err
}

// PostAs is Post under the id the module names: a post made again under it
// lands nothing new (usecase.PostMessageCmd.MessageID), so a host's notice
// told twice is one message.
func (h *codingHost) PostAs(ctx context.Context, s module.SessionRef, actor, messageID string, payload json.RawMessage) (int64, string, error) {
	h.mu.RLock()
	a := h.a
	h.mu.RUnlock()
	if a == nil {
		return 0, "", domain.Unavailable("coding: the node is not wired yet", nil)
	}
	ctx = domain.WithIdentity(ctx, CodingIdentity())
	c, err := a.Callers.Session(ctx, s.ID)
	if err != nil {
		return 0, "", err
	}
	res, err := a.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: actor, Kind: domain.KindUserMsg, Payload: payload, MessageID: messageID})
	return res.Seq, res.MessageID, err
}

// codingConfig is the app's live configuration (codingmod.Configuration),
// whose coding section the module reads; an app with none has an empty one.
type codingConfig struct{ catalog catalog.Store }

func (s codingConfig) Configuration(ctx context.Context, app string) (domain.AppSettings, error) {
	set, err := s.catalog.GetAppSettings(ctx, app)
	if domain.HasCode(err, "not_found") {
		return domain.AppSettings{App: app}, nil
	}
	return set, err
}

// codingGit is the module's git: the binary found on the node's PATH at
// boot, over --coding-home (default <data dir>/coding). Without either, every workspace is refused with
// the reason (the node runs; only the capability is missing).
func codingGit(cfg Config, clock domain.Clock) (*gitws.Git, string, error) {
	if cfg.CodingHome == "" && cfg.DataDir != "" {
		cfg.CodingHome = filepath.Join(cfg.DataDir, "coding")
	}
	if cfg.CodingHome == "" {
		return nil, "this node has no --coding-home: workspaces need a directory for their clones", nil
	}
	bin, err := exec.LookPath("git")
	if err != nil {
		return nil, "git is not on this node's PATH: workspaces need git", nil
	}
	home, err := filepath.Abs(cfg.CodingHome)
	if err != nil {
		return nil, "", domain.Internal("coding: --coding-home", err)
	}
	g, err := gitws.New(gitws.Options{Runner: gitws.Exec{Path: bin}, Home: home, Clock: clock, PATH: os.Getenv("PATH"),
		CheckpointPrefix: codingmod.CheckpointPrefix, SavedRefs: codingmod.SavedRefs})
	if err != nil {
		return nil, "", err
	}
	return g, "", nil
}

// CodingStore is the coding module's store for a coordination store (the
// workspaces' rows, the session's approvals, the held waits): its tables in
// the same database (SQLite through the kernel store's handle, Postgres
// through its pool), each migrated here; in process for any other store
// (the in-memory profile, a test's wrapper).
func CodingStore(ctx context.Context, coord domain.CoordinationStore) (codingmod.Store, error) {
	switch c := coord.(type) {
	case *sqlite.Store:
		s, err := codingsqlite.New(c.DB())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "coding"); err != nil {
			return nil, err
		}
		return s, nil
	case *postgres.CoordinationStore:
		s, err := codingpg.New(ctx, c.Pool())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "coding"); err != nil {
			return nil, err
		}
		return s, nil
	}
	return codingmem.New(), nil
}

// bootstrapReader is HostBootstrapHash as the edge's interface (its view type is the edge's).
type bootstrapReader struct{ HostBootstrapHash }

func (b *bootstrapReader) Hash(ctx context.Context, runtime string) (httpapi.HostBootstrapView, error) {
	v, err := b.HostBootstrapHash.Hash(ctx, runtime)
	return httpapi.HostBootstrapView(v), err
}
