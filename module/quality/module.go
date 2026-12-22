// Package quality is the quality module (docs/2026-10-04-design-resource.md §7,
// docs/2026-11-08-design-eval-v2.md): an app's evals and their grades, and the
// offline work beside them (cases, benchmarks, experiments with their
// candidates, runs with their replays, probes, and the console's views),
// with the prefixes the cases start from. It is the operator's, not the app's: always on, never
// declared under uses (a bundle that declares it is refused), its routes
// are operator routes (domain.ModuleNeedsOperator), and it keeps nothing
// per session but the follow of a live session its monitors read (a prefix
// is a file, not a session: an archive of the session a case was cut from
// leaves the case whole; its purge and the erase of its partition do not,
// SessionPurged and DeletePartition).
//
//   - An eval is a matcher, its judgements and a grade rule, versioned; a
//     grade its verdict on one moment of one ledger (eval.go, grade.go).
//   - A case is immutable. Its origin is a fresh start or a prefix: an
//     archive file of a session up to a position, captured when the case
//     is made (Archiver, the root's hook over the node's archive file),
//     held in the node's ArtifactStore under the module's home for the app
//     (Home) and named by its content digest (the SHA-256 of its bytes).
//     Two cases cut at one session and position share one file, as do two
//     cases whose files are the same bytes; the file goes with the last
//     case that holds it (the count is derived from the cases,
//     Store.CasesWithPrefix). A case has exactly one owner, an experiment
//     or a benchmark; keeping it into another copies the row (the prefix
//     shared); its marks (holdout, regression) are the fields it changes.
//   - A benchmark is the standing owner of cases, named, with its bands,
//     scored per revision (benchmark.go).
//   - An experiment is a base revision, numbered immutable candidates
//     (overlays on it), its gather, its cases (tuning or held out), the
//     evals it decides by and its objective, its runs and its conclusion
//     (experiment.go).
//   - A run is one row for every owner (a probe, an experiment, a
//     benchmark): its cases under arms, a replay per case × arm graded by
//     the app's evals (run.go); a probe's run is of one inline case
//     (probe.go).
//   - The views are the console's projections under view/, each a
//     composition of the module's queries (view.go).
//
// It imports domain, module and its check and match packages; the root
// wires the store, the blob store, the archiver and the host.
package quality

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/url"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// Name is the module's name.
const Name = "quality"

// The module's actions, each an operator's (the routes need the app scope
// with no participant, so only an operator or the service audience holds
// them).
const (
	ActionRead  = "quality.read"
	ActionWrite = "quality.write"
	ActionRun   = "quality.run"
)

// Captured is a session's archive file up to a position: the session's
// app, the position it was cut at (the session's head when none was
// asked), and the bytes.
type Captured struct {
	App string
	// OriginApp and OriginPartition are where the session's ledger first
	// came from (domain.ImportOriginOf: the session's own app and partition,
	// or the origin of the import it is; "" for a session outside any
	// partition): the case records them as its origin's.
	OriginApp       string
	OriginPartition string
	Head            int64
	Data            []byte
}

// Archiver is how the module captures a prefix: the archive file of a
// session up to at (0: its head), as the operator's download writes it
// (usecase.ArchiveFile). not_found.session for a session the node does
// not have; req.invalid for a position that ends no write.
type Archiver interface {
	Archive(ctx context.Context, session string, at int64) (Captured, error)
}

// Deps are what the module is built over: Host is how its runs drive the
// node (nil: a run is planned and never started, unavailable.quality_run),
// Node the node's id (written on a run it starts, so it resumes its own
// runs when it boots again), After the timer a wait is on (a probe's
// deadline; nil is time.After).
type Deps struct {
	Store    Store
	Blobs    domain.ArtifactStore
	Archiver Archiver
	Host     Host
	Node     string
	// Env is the environment's name the module's views carry (env), as
	// the console's other views do ("": none).
	Env    string
	Clock  domain.Clock
	IDs    domain.IDGen
	Logger *slog.Logger
	After  func(time.Duration) <-chan time.Time
	// Tick is the timer the loop's own wait arms (its poll, its retry's wake): nil is After. A test that makes each pass itself gives one
	// that never fires; After stays the deadlines' (a bound a call or a run must keep).
	Tick func(d time.Duration) <-chan time.Time
	// Sessions is how the monitors read the live sessions they follow and
	// finding matches prefilters (nil: no monitor follows anything, and
	// finding matches is unavailable); Poll how often the monitors' service
	// passes without a wake (0: DefaultMonitorPoll), LeaseTTL how long a
	// node holds a follow or a due grade it leased (0: DefaultLeaseTTL).
	Sessions Sessions
	Poll     time.Duration
	LeaseTTL time.Duration
}

// Module is the quality module on one node.
type Module struct {
	d Deps

	// the runs executing on this node (run.go): Run's context, the runs
	// started before it, each run's execution and when it settles
	mu      sync.Mutex
	base    context.Context
	pending []Run
	active  map[string]*execution
	settled map[string]chan struct{}
	spawned uint64 // the executions spawned so far, so a launch knows its read of a run is current
	wg      sync.WaitGroup

	ready     chan struct{}
	readyOnce sync.Once

	// the live reading (live.go): this node's matchers, one monitors' pass
	// at a time, and the wake of its service
	live   liveState
	passMu sync.Mutex
	wake   chan struct{}
}

var _ module.Module = (*Module)(nil)

// New checks d and applies its defaults.
func New(d Deps) (*Module, error) {
	if d.Store == nil || d.Blobs == nil || d.Archiver == nil || d.Clock == nil || d.IDs == nil {
		return nil, domain.Internal("quality: a store, a blob store, an archiver, a clock and ids are required", nil)
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.After == nil {
		d.After = time.After
	}
	if d.Tick == nil {
		d.Tick = d.After
	}
	if d.Poll <= 0 {
		d.Poll = DefaultMonitorPoll
	}
	if d.LeaseTTL <= 0 {
		d.LeaseTTL = DefaultLeaseTTL
	}
	if d.Node == "" {
		d.Node = "node"
	}
	return &Module{d: d, active: map[string]*execution{}, settled: map[string]chan struct{}{}, ready: make(chan struct{}), wake: make(chan struct{}, 1)}, nil
}

// Store is the module's store.
func (m *Module) Store() Store { return m.d.Store }

// Home is where an app's prefixes live in the blob store
// (domain.ArtifactStore keys blobs by a home): a home of the module's own
// that no session id can be (a session id never holds "~"), so no
// session's deletion takes it.
func Home(app string) string { return "quality~" + url.PathEscape(app) + "~prefixes" }

// Digest is a prefix file's name: the SHA-256 of its bytes, hex.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// blobRef is the blob store's ref of a prefix (domain.ArtifactRef of the
// same bytes).
func blobRef(digest string) string { return "art_" + digest }

// ---- the module's faces ---------------------------------------------------------------------

// Name is "quality".
func (m *Module) Name() string { return Name }

// Declare takes nothing: quality is the operator's, not the app's, and the
// module is always on. null is accepted (and pins nothing), anything else
// refused.
func (m *Module) Declare(decl json.RawMessage) (module.Declared, error) {
	if len(decl) == 0 || string(decl) == "null" {
		return json.RawMessage(`null`), nil
	}
	return nil, domain.Invalid("quality is the operator's, not the app's: the module is always on and takes no declaration")
}

// SessionForked does nothing: a fork is never followed (a replay is not a
// live session), whatever its params carry; the module's records of a
// session are its own (live.go).
func (m *Module) SessionForked(context.Context, module.SessionRef, module.SessionRef, int64, time.Time) error {
	return nil
}

// SessionExport is the empty object: the follow of a session ends with it
// and its matches and grades are the module's, not the session's.
func (m *Module) SessionExport(context.Context, module.SessionRef) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

// For is nothing an actor may call: quality is the operator's.
func (m *Module) For(module.ActorScope, module.Declared) module.Capability { return noCapability{} }

type noCapability struct{}

func (noCapability) Tools() []module.Tool                        { return nil }
func (noCapability) Methods() map[string]module.Method           { return nil }
func (noCapability) Context(ctx context.Context) (string, error) { return module.NoContext(ctx) }

// Actions are the module's three, each an operator's.
func (m *Module) Actions() []module.Action {
	return []module.Action{
		{Name: ActionRead, Description: "read the app's evals and their grades, its cases, benchmarks, experiments, runs, replays, probes and views (operators)"},
		{Name: ActionWrite, Description: "write and delete evals, cases, benchmarks and experiments, propose and drop candidates, conclude an experiment (operators)"},
		{Name: ActionRun, Description: "grade a session by an eval, run a benchmark, an experiment or its holdout, cancel and drop runs, probe (operators)"},
	}
}

// Views: the experiments per app with their status.
// Settings is nil: the module has no section of the configuration of its own.
func (m *Module) Settings() *module.Settings { return nil }

func (m *Module) Views() []module.View {
	return []module.View{{Name: "experiments", Title: "Experiments", Kind: domain.ModuleViewList, Route: "/experiments",
		Columns: []string{"id", "question", "status", "created_at"}}}
}
