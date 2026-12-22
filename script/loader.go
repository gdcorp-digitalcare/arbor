package script

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/grafana/sobek"

	"github.com/loaapp/arbor/domain"
)

// KV is the per-agent ephemeral cache hooks reach through ctx.kv. The
// EphemeralStore's hash operations satisfy it; keys are domain.KVKey.
type KV interface {
	HashSet(ctx context.Context, key domain.Key, field, value string, ttl time.Duration, now time.Time) error
	HashGet(ctx context.Context, key domain.Key, field string, now time.Time) (string, bool, error)
	HashDel(ctx context.Context, key domain.Key, field string, now time.Time) error
}

// LLM answers ctx.llm.text(prompt): one model call made outside the loop
// (model.md §10.5, §3.2). It returns the text with what served it, what it
// cost and the ref of its recorded exchange, and the host records the call
// on the hook's step as a host entry (hostcall.go: module arbor:llm, key
// text) carrying its cost record, exactly like the loop's own calls; a
// resumed turn gets the recorded text back and calls no model. The default
// returns "[llm unavailable]" and costs nothing.
type LLM func(ctx context.Context, call LLMTextCall) (LLMTextResult, error)

// LLMTextCall is one ctx.llm.text call: the prompt, the agent it is made
// for, and its occurrence in the turn (from 1).
type LLMTextCall struct {
	Prompt string
	Agent  domain.Agent
	Call   int
	// Active tells the turn it is busy while the call is in flight.
	Active func()
}

// LLMTextResult is what one ctx.llm.text call answered: the text, the
// provider and model that served it, its usage, its cost and its
// exchange's ref. A result with neither a model nor a cost source is no
// model call: it records nothing.
type LLMTextResult struct {
	Text     string
	Provider string
	Model    string
	Usage    domain.Usage
	Cost     domain.Cost
	Exchange string
}

// Options configure a Loader. Clock and IDs are required; everything else
// has a default.
type Options struct {
	Clock domain.Clock
	IDs   domain.IDGen
	KV    KV         // default: an in-process map (fine for one node, tests)
	LLM   LLM        // default: stub
	Loop  LoopRunner // default: none; agents with instructions journal a note
	Log   *slog.Logger
	// HookTimeout bounds every hook and tool call; the VM is interrupted
	// when it elapses. Default 30s.
	HookTimeout time.Duration
	// WithTimeout derives the deadline of a hook, a tool call and a run
	// tool program (the run's timeout). Nil is context.WithTimeout, the wall
	// clock; the root hands the node's timers (arbor.WithTimers), so a test
	// with fake timers moves it.
	WithTimeout func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc)
	// KVTTL is the ttl for kv.set calls that name none. Default 1h.
	KVTTL time.Duration
	// Modules are the host modules bundles import from arbor:* (modules.go).
	// Default: NewModules(), the built-ins.
	Modules *Modules
	// Agents reads the session's agent rows, so ctx.spawn names a child
	// uniquely among its parent's children (model.md §7.3a). Default: none;
	// names are then unique among this step's spawns only.
	Agents Agents
	// Random is what Math.random draws from in the sandbox, so a script
	// tool rolling dice is deterministic under a seeded source. Default:
	// none, and Sobek's own generator.
	Random domain.Random
	// Resources is ctx.use('<module>'): the node's resource modules
	// (resources.go). Default: none; every call rejects.
	Resources Resources
	// Credentials is the credential seam (the connections module's,
	// docs/2026-11-10-design-connections.md §6): ctx.needConnection and
	// ctx.connections.status ask it (connections.go). Default: none; both
	// reject.
	Credentials domain.Credentials
}

// Agents is what ctx.spawn reads to name a child: the session's rows.
type Agents interface {
	ListAgents(ctx context.Context, sessionID string) ([]domain.Agent, error)
}

// Loader compiles bundles once per artifact hash and hands out Apps.
type Loader struct {
	opts  Options
	mu    sync.Mutex
	cache map[string]*sobek.Program
	maps  map[string]*sourceMap // by hash, for bundles loaded with a source map
	// allowCheck is checkModules compiled once: every activation runs it
	// over its bundle's app object (checkAllowList).
	allowCheck *sobek.Program
}

// NewLoader validates opts and applies defaults.
func NewLoader(opts Options) (*Loader, error) {
	if opts.Clock == nil || opts.IDs == nil {
		return nil, fmt.Errorf("script: Loader needs Clock and IDs")
	}
	if opts.KV == nil {
		opts.KV = newMapKV()
	}
	if opts.LLM == nil {
		opts.LLM = func(context.Context, LLMTextCall) (LLMTextResult, error) {
			return LLMTextResult{Text: "[llm unavailable]"}, nil
		}
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opts.HookTimeout <= 0 {
		opts.HookTimeout = 30 * time.Second
	}
	if opts.WithTimeout == nil {
		opts.WithTimeout = context.WithTimeout
	}
	if opts.KVTTL <= 0 {
		opts.KVTTL = time.Hour
	}
	if opts.Modules == nil {
		opts.Modules = NewModules()
	}
	allowCheck, err := sobek.Compile("allow.js", checkModules, true)
	if err != nil {
		return nil, fmt.Errorf("script: compile the allow-list check: %w", err)
	}
	return &Loader{opts: opts, cache: map[string]*sobek.Program{}, maps: map[string]*sourceMap{}, allowCheck: allowCheck}, nil
}

// App is a loaded bundle: the parsed manifest and the compiled program. It
// implements domain.Behavior for agents of that bundle.
type App struct {
	loader   *Loader
	Manifest domain.Manifest
	Hash     string // domain.BundleHash(manifest, artifact)
	program  *sobek.Program
	// sourceMap maps the bundle's stack positions back to the sources when
	// the version was stored with a map (LoadBundle); nil otherwise.
	sourceMap *sourceMap
}

var _ domain.Behavior = (*App)(nil)

// Load parses the manifest and compiles the artifact (cached by hash). A
// bundle published without an artifact runs the plain program: no hooks, no
// tools, every turn is the loop (plain.go).
func (l *Loader) Load(manifest json.RawMessage, artifact []byte) (*App, error) {
	return l.load(context.Background(), manifest, artifact, nil) // no source map: load logs nothing
}

func (l *Loader) load(ctx context.Context, manifest json.RawMessage, artifact, srcMap []byte) (*App, error) {
	m, err := domain.ParseManifest(manifest)
	if err != nil {
		return nil, err
	}
	hash := domain.BundleHash(manifest, artifact)
	l.mu.Lock()
	prg, ok := l.cache[hash]
	l.mu.Unlock()
	if !ok {
		src := string(artifact)
		if len(artifact) == 0 {
			src = plainProgram(manifest)
		}
		prg, err = sobek.Compile("bundle.js", src, true)
		if err != nil {
			return nil, domain.Invalid("bundle does not compile", domain.FieldDetail("artifact", "compile", err.Error()))
		}
		l.mu.Lock()
		l.cache[hash] = prg
		l.mu.Unlock()
	}
	app := &App{loader: l, Manifest: m, Hash: hash, program: prg}
	if len(srcMap) > 0 {
		l.mu.Lock()
		sm, ok := l.maps[hash]
		l.mu.Unlock()
		if !ok {
			// A map that does not parse costs the mapping, never the turn:
			// the stack then reads in bundle.js positions as before.
			if sm, err = parseSourceMap(srcMap); err != nil {
				l.opts.Log.WarnContext(ctx, "bundle source map unreadable; stacks stay in bundle.js positions", slog.String("bundle.hash", hash), slog.String("error", err.Error()))
				sm = nil
			}
			l.mu.Lock()
			l.maps[hash] = sm
			l.mu.Unlock()
		}
		app.sourceMap = sm
	}
	return app, nil
}

// LoadCode is Load over a stored build, with its source map: a hook's
// error then names the source file and line (app.ts:31:5) beside the
// bundle's position.
func (l *Loader) LoadCode(ctx context.Context, c domain.Code) (*App, error) {
	return l.load(ctx, c.Manifest, c.Artifact, c.SourceMap)
}

// Behavior returns a domain.Behavior that runs each turn on the code its
// session pinned: the build's digest (domain.Definition.Build), resolved
// through code, the one read of the catalog the engine makes. A build is
// immutable and content-addressed, so each is read once per node and kept
// (at most codeCacheSize builds; compiled programs are shared through the
// loader cache by hash). Nothing here asks which release is the latest.
func (l *Loader) Behavior(code domain.CodeSource) domain.Behavior {
	return &behavior{loader: l, code: code, apps: map[string]*App{}}
}

// codeCacheSize bounds the builds a node keeps loaded; past it the oldest
// loaded is dropped and read again when a session needs it.
const codeCacheSize = 64

type behavior struct {
	loader *Loader
	code   domain.CodeSource
	mu     sync.Mutex
	apps   map[string]*App // by app + "/" + digest
	order  []string        // load order, for eviction
}

func (b *behavior) Receive(ctx context.Context, tc domain.Activation) (domain.Turn, error) {
	app, err := b.app(ctx, tc.Session)
	if err != nil {
		return nil, err
	}
	return app.Receive(ctx, tc)
}

// app is the session's pinned build, loaded.
func (b *behavior) app(ctx context.Context, s domain.Session) (*App, error) {
	if s.Build == "" {
		return nil, domain.NotFound("build", s.App+" (session "+s.ID+" pinned no build)")
	}
	key := s.App + "/" + s.Build
	b.mu.Lock()
	app, ok := b.apps[key]
	b.mu.Unlock()
	if ok {
		return app, nil
	}
	code, err := b.code.Code(ctx, s.App, s.Build)
	if err != nil {
		return nil, fmt.Errorf("script: resolve build %s@%s: %w", s.App, s.Build, err)
	}
	if app, err = b.loader.LoadCode(ctx, code); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.apps[key]; !ok {
		if len(b.order) >= codeCacheSize {
			delete(b.apps, b.order[0])
			b.order = b.order[1:]
		}
		b.apps[key] = app
		b.order = append(b.order, key)
	}
	return b.apps[key], nil
}

// mapKV is the default KV: one process, no expiry. Good enough for a
// single node and for tests; production wires the EphemeralStore.
type mapKV struct {
	mu sync.Mutex
	m  map[domain.Key]map[string]string
}

func newMapKV() *mapKV { return &mapKV{m: map[domain.Key]map[string]string{}} }

func (k *mapKV) HashSet(_ context.Context, key domain.Key, field, value string, _ time.Duration, _ time.Time) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m[key] == nil {
		k.m[key] = map[string]string{}
	}
	k.m[key][field] = value
	return nil
}

func (k *mapKV) HashGet(_ context.Context, key domain.Key, field string, _ time.Time) (string, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.m[key][field]
	return v, ok, nil
}

func (k *mapKV) HashDel(_ context.Context, key domain.Key, field string, _ time.Time) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.m[key], field)
	return nil
}
