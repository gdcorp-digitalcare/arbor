// Package schedules is the schedules module (docs/2026-10-04-design-resource.md §6):
// the schedules a bundle declares (bundle({ schedules }),
// domain.Manifest.Schedules), armed by the environment's setting
// (schedule.<name>: the spec, the partition, the overlap rule, paused),
// fired as a post to the partition, or to the app when it has none. A
// schedule is the app's and its environment's, never a session's: no
// session pins it, and the module keeps nothing per session. Its own store
// keeps a run per (app, schedule): the tick due next, the latest firing,
// and a lease, so one node of many fires a tick.
//
//   - Pass reads every app's schedules (Source: the latest release's
//     declarations against the live settings), arms the run of each armed
//     one (its next tick from the spec, in UTC), disarms the rest, and
//     fires every tick that is due: it claims the tick (Store.Claim), asks
//     the overlap question when the rule is skip (Poster.Running: a running
//     session in the partition drops the firing, recorded as skipped),
//     posts (Poster.Post, as the app's own service identity) and records
//     the firing, moving the run to the spec's next tick after now.
//   - A missed tick (the node was down, or the pass came late) fires once,
//     on the next pass; the ticks missed in between are not made up.
//   - A paused schedule's tick passes without firing: the run moves on, so
//     the next run is always shown, and nothing is logged.
//   - A failed post is recorded and retried on the same tick with a
//     bounded exponential backoff, while the retry comes before the next
//     tick and the failure is one a retry may cure; otherwise the tick is
//     given up and the run waits for the next. Never a tight loop.
//   - A node that dies between its post and its record leaves the tick
//     claimed until the lease runs out; another node then fires it again:
//     a firing is at least once in that window.
//
// It imports domain and module only; the root wires the source, the post,
// the store and the telemetry.
package schedules

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// Name is the module's name.
const Name = domain.SchedulesModule

// Defaults.
const (
	DefaultLeaseTTL    = 30 * time.Second
	DefaultPoll        = 30 * time.Second
	DefaultBackoffBase = 5 * time.Second
	DefaultBackoffMax  = 5 * time.Minute
	// DefaultKeep is how many firings a schedule's log keeps.
	DefaultKeep = 50
	// minWait is the shortest the loop waits between passes without a
	// Kick: a tick is minute-grained, and a pass that finds a tick due
	// that it could not fire never spins.
	minWait = time.Second
)

// Source is every app's schedules, armed or not (domain.SchedulesOf: the
// latest release's declarations against the live settings).
type Source interface {
	Schedules(ctx context.Context) ([]domain.Schedule, error)
}

// Posted is what a firing's post reached: the session, and whether the
// post opened it.
type Posted struct {
	Session string
	Opened  bool
}

// Poster is how a schedule reaches its app: Running is the running
// session a firing under skip would overlap ("" none: in the partition,
// or for an app with no partition the session the schedule last reached,
// last), and whether it is this tick's own (own: the post of this very
// tick opened it, so a firing made again after a node's death fired and
// does not overlap); Post is the post itself, a post to the partition (or an open of
// a session of the app and a post to it), as the app's own identity.
type Poster interface {
	Running(ctx context.Context, s domain.Schedule, last string, tick time.Time) (session string, own bool, err error)
	Post(ctx context.Context, s domain.Schedule, tick time.Time) (Posted, error)
}

// Observer is the telemetry of a firing: Fire starts its span
// (arbor.schedules.fire) and returns the context the post carries and the
// function that ends it, counting the outcome.
type Observer interface {
	Fire(ctx context.Context, s domain.Schedule, tick time.Time) (context.Context, func(outcome, session string, err error))
}

// Deps are what the module is built over.
type Deps struct {
	Store  Store
	Source Source
	Poster Poster
	Clock  domain.Clock
	// After is the timer the loop waits on (Run); nil is time.After. A
	// tick is due by Clock, never by the timer.
	After func(d time.Duration) <-chan time.Time
	// Tick is the timer the loop's own wait arms (its poll, its retry's wake): nil is After. A test that makes each pass itself gives one
	// that never fires; After stays the deadlines' (a bound a call or a run must keep).
	Tick     func(d time.Duration) <-chan time.Time
	Observer Observer
	Logger   *slog.Logger
	// Node is this node's id (the ticks' lease) and LeaseTTL how long a
	// lease runs.
	Node     string
	LeaseTTL time.Duration
	// BackoffBase and BackoffMax bound a failed tick's retry:
	// base·2^(n-1) after the nth failure, never above max.
	BackoffBase, BackoffMax time.Duration
	// Poll is the longest the loop waits without a wake: how soon a
	// changed setting or release is seen (Kick sooner).
	Poll time.Duration
	// Keep is how many firings a schedule's log keeps.
	Keep int
}

// Module is the schedules module on one node.
type Module struct {
	d    Deps
	wake chan struct{}

	passMu sync.Mutex // one pass at a time on a node
	mu     sync.Mutex
	hold   time.Time // a store failure holds the passes back until then
}

var _ module.Module = (*Module)(nil)

// New checks d and applies its defaults.
func New(d Deps) (*Module, error) {
	if d.Store == nil || d.Source == nil || d.Poster == nil || d.Clock == nil {
		return nil, domain.Internal("schedules: a store, a source, a poster and a clock are required", nil)
	}
	if d.After == nil {
		d.After = time.After
	}
	if d.Tick == nil {
		d.Tick = d.After
	}
	if d.Observer == nil {
		d.Observer = noObserver{}
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Node == "" {
		d.Node = "node"
	}
	if d.LeaseTTL <= 0 {
		d.LeaseTTL = DefaultLeaseTTL
	}
	if d.BackoffBase <= 0 {
		d.BackoffBase = DefaultBackoffBase
	}
	if d.BackoffMax <= 0 {
		d.BackoffMax = DefaultBackoffMax
	}
	if d.Poll <= 0 {
		d.Poll = DefaultPoll
	}
	if d.Keep <= 0 {
		d.Keep = DefaultKeep
	}
	return &Module{d: d, wake: make(chan struct{}, 1)}, nil
}

type noObserver struct{}

func (noObserver) Fire(ctx context.Context, _ domain.Schedule, _ time.Time) (context.Context, func(string, string, error)) {
	return ctx, func(string, string, error) {}
}

// ---- the module's faces ---------------------------------------------------------------------

// Name is "schedules".
func (m *Module) Name() string { return Name }

// Declare takes nothing: a bundle declares its schedules at
// bundle({ schedules }) (domain.Manifest.Schedules), never under uses, and
// no session pins them. null is accepted (and pins nothing), anything else
// refused.
func (m *Module) Declare(decl json.RawMessage) (module.Declared, error) {
	if len(decl) == 0 || string(decl) == "null" {
		return json.RawMessage(`null`), nil
	}
	return nil, domain.Invalid("a bundle declares its schedules at bundle({ schedules }), not under uses: a schedule is the app's, no session pins it")
}

// SessionClosed, SessionDeleted and SessionForked do nothing: the module
// keeps nothing per session.
func (m *Module) SessionClosed(context.Context, module.SessionRef) error  { return nil }
func (m *Module) SessionDeleted(context.Context, module.SessionRef) error { return nil }
func (m *Module) SessionForked(context.Context, module.SessionRef, module.SessionRef, int64, time.Time) error {
	return nil
}

// SessionExport is the empty object: nothing is the session's.
func (m *Module) SessionExport(context.Context, module.SessionRef) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

// For is nothing an actor may call: a schedule posts, it is not called.
func (m *Module) For(module.ActorScope, module.Declared) module.Capability { return noCapability{} }

type noCapability struct{}

func (noCapability) Tools() []module.Tool                        { return nil }
func (noCapability) Methods() map[string]module.Method           { return nil }
func (noCapability) Context(ctx context.Context) (string, error) { return module.NoContext(ctx) }

// Routes, Actions and Views: none. The operator reads and pauses a
// schedule through the node's own routes (GET /v1/admin/apps/{app}/schedules,
// POST …/schedules/{name}/pause and /resume), Status.
func (m *Module) Routes() []module.Route   { return nil }
func (m *Module) Actions() []module.Action { return nil }

// Settings is nil: the module has no section of the configuration of its own.
func (m *Module) Settings() *module.Settings { return nil }

func (m *Module) Views() []module.View { return nil }

// Status is one schedule's run and its latest firings, newest first.
type Status struct {
	Run     Run
	Firings []Firing
}

// Status is an app's runs by name with their latest firings (at most
// limit each; 0: the whole log), what an operator reads.
func (m *Module) Status(ctx context.Context, app string, limit int) (map[string]Status, error) {
	runs, err := m.d.Store.Runs(ctx, app)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Status, len(runs))
	for _, r := range runs {
		fs, err := m.d.Store.Firings(ctx, app, r.Name, limit)
		if err != nil {
			return nil, err
		}
		out[r.Name] = Status{Run: r, Firings: fs}
	}
	return out, nil
}

// NextRun is when an armed schedule fires next as the run stands: its
// retry when one is pending, else its tick; zero when the run is not armed.
func NextRun(r Run) time.Time {
	if r.Spec == "" {
		return time.Time{}
	}
	return r.DueAt()
}

// Kick wakes the loop (Run) at once: a setting changed, a schedule was
// paused or resumed.
func (m *Module) Kick() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// backoff is the wait after the nth failure: base·2^(n-1), at most max.
func (m *Module) backoff(n int) time.Duration {
	d := m.d.BackoffBase
	for i := 1; i < n && d < m.d.BackoffMax; i++ {
		d *= 2
	}
	return min(d, m.d.BackoffMax)
}
