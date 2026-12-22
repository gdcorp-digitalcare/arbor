package arbor

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	schedmod "github.com/loaapp/arbor/module/schedules"
	schedmem "github.com/loaapp/arbor/module/schedules/store/memory"
	schedpg "github.com/loaapp/arbor/module/schedules/store/postgres"
	schedsqlite "github.com/loaapp/arbor/module/schedules/store/sqlite"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// The schedules module (docs/2026-10-04-design-resource.md §6) is one of the node's
// standard modules: the schedules a bundle declares, armed by the
// environment's settings, fired as a post to the partition. Its runs live
// beside the kernel's tables (SchedulesStore); it reads the schedules
// through usecase.ScheduleSource (the latest release's declarations, the
// live settings) and fires through usecase.FireSchedule (PostToPartition
// as the app's service identity), both handed to it here.

// firingRecent is how many firings of each schedule the operator's read
// returns.
const firingRecent = 10

// withSchedulesModule adds the schedules module to mods and returns it
// with the poster its firings go through, bound once the node's use cases
// are (nil, nil when a composer registered its own module of the name).
func withSchedulesModule(ctx context.Context, mods []module.Module, cfg Config, deps Deps, stores Stores, source *usecase.ScheduleSource, clock domain.Clock, tel *telemetry.Telemetry, logger *slog.Logger) ([]module.Module, *schedmod.Module, *schedulePoster, error) {
	for _, m := range mods {
		if m != nil && m.Name() == schedmod.Name {
			return mods, nil, nil, nil
		}
	}
	store := deps.SchedulesStore
	if store == nil {
		var err error
		if store, err = SchedulesStore(ctx, stores.Coord); err != nil {
			return nil, nil, nil, err
		}
	}
	poster := &schedulePoster{}
	m, err := schedmod.New(schedmod.Deps{Store: store, Source: source, Poster: poster, Clock: clock, Logger: logger,
		Tick: deps.ModuleAfter, Node: cfg.NodeID, LeaseTTL: cfg.LeaseTTL, Observer: newSchedulesObserver(tel, cfg.NodeID)})
	if err != nil {
		return nil, nil, nil, err
	}
	return append(append([]module.Module{}, mods...), m), m, poster, nil
}

// SchedulesStore is the schedules module's store for a coordination store:
// its tables in the same database (SQLite through the kernel store's
// handle, Postgres through its pool), each migrated here; in process for
// any other store (the in-memory profile, a test's wrapper).
func SchedulesStore(ctx context.Context, coord domain.CoordinationStore) (schedmod.Store, error) {
	switch c := coord.(type) {
	case *sqlite.Store:
		s, err := schedsqlite.New(c.DB())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "schedules"); err != nil {
			return nil, err
		}
		return s, nil
	case *postgres.CoordinationStore:
		s, err := schedpg.New(ctx, c.Pool())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "schedules"); err != nil {
			return nil, err
		}
		return s, nil
	}
	return schedmem.New(), nil
}

// schedulePoster is the module's way to the node (schedules.Poster):
// FireSchedule, bound once the partition post is built (bind), before the
// node runs its services.
type schedulePoster struct {
	mu   sync.RWMutex
	fire *usecase.FireSchedule
}

func (p *schedulePoster) bind(f usecase.FireSchedule) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fire = &f
}

func (p *schedulePoster) get() (*usecase.FireSchedule, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.fire == nil {
		return nil, domain.Unavailable("schedules: the node is not wired yet", nil)
	}
	return p.fire, nil
}

func (p *schedulePoster) Running(ctx context.Context, s domain.Schedule, last string, tick time.Time) (string, bool, error) {
	f, err := p.get()
	if err != nil {
		return "", false, err
	}
	return f.Running(ctx, s, last, tick)
}

func (p *schedulePoster) Post(ctx context.Context, s domain.Schedule, tick time.Time) (schedmod.Posted, error) {
	f, err := p.get()
	if err != nil {
		return schedmod.Posted{}, err
	}
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	res, err := f.Do(ctx, s, tick, carrier["traceparent"])
	if err != nil {
		return schedmod.Posted{}, err
	}
	return schedmod.Posted{Session: res.Session.ID, Opened: res.Opened}, nil
}

// schedulesObserver is the module's telemetry: a span per firing
// (arbor.schedules.fire) and the firings by outcome.
type schedulesObserver struct {
	tracer  trace.Tracer
	firings metric.Int64Counter
	node    string
}

func newSchedulesObserver(tel *telemetry.Telemetry, node string) schedulesObserver {
	firings, _ := tel.Meter("arbor.schedules").Int64Counter(telemetry.MetricSchedulesFirings, metric.WithDescription("schedule firings by outcome"))
	return schedulesObserver{tracer: tel.Tracer("arbor.schedules"), firings: firings, node: node}
}

func (o schedulesObserver) Fire(ctx context.Context, s domain.Schedule, tick time.Time) (context.Context, func(string, string, error)) {
	f := telemetry.Facets{BundleApp: s.App, NodeID: o.node}
	ctx, span := o.tracer.Start(ctx, telemetry.SpanSchedulesFire, trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(append(f.Attributes(), telemetry.KeyModule.String(schedmod.Name), telemetry.KeyScheduleName.String(s.Name))...))
	return ctx, func(outcome, session string, err error) {
		o.firings.Add(ctx, 1, metric.WithAttributes(telemetry.KeyScheduleOutcome.String(outcome), telemetry.KeyScheduleName.String(s.Name),
			telemetry.KeyBundleApp.String(s.App), telemetry.KeyModule.String(schedmod.Name)))
		span.SetAttributes(telemetry.KeyScheduleOutcome.String(outcome))
		if session != "" {
			span.SetAttributes(telemetry.KeySessionID.String(session))
		}
		if err != nil {
			span.RecordError(err)
			span.SetAttributes(telemetry.KeyErrorType.String(domain.CodeOf(err)))
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}
}

// scheduleRuns is the module as the operator's read sees it
// (usecase.ScheduleRuns).
type scheduleRuns struct{ m *schedmod.Module }

func (r scheduleRuns) Runs(ctx context.Context, app string) (map[string]usecase.ScheduleRun, error) {
	st, err := r.m.Status(ctx, app, firingRecent)
	if err != nil {
		return nil, err
	}
	out := make(map[string]usecase.ScheduleRun, len(st))
	for name, s := range st {
		run := usecase.ScheduleRun{NextRun: schedmod.NextRun(s.Run), Attempts: s.Run.Attempts, PausedReason: s.Run.PausedReason, Firings: make([]usecase.ScheduleFiring, 0, len(s.Firings))}
		for _, f := range s.Firings {
			run.Firings = append(run.Firings, usecase.ScheduleFiring{Tick: f.Tick, At: f.At, Outcome: f.Outcome, Session: f.Session, Opened: f.Opened, Error: f.Error})
		}
		out[name] = run
	}
	return out, nil
}

// schedulePauses is the module as a partition's erase and an operator's
// resume reach it (usecase.SchedulePauses).
type schedulePauses struct{ m *schedmod.Module }

func (p schedulePauses) PausePartition(ctx context.Context, app, partition string) (paused, already []usecase.PausedSchedule, err error) {
	ps, as, err := p.m.PausePartition(ctx, app, partition)
	conv := func(in []schedmod.Paused) []usecase.PausedSchedule {
		var out []usecase.PausedSchedule
		for _, s := range in {
			out = append(out, usecase.PausedSchedule{App: s.App, Name: s.Name})
		}
		return out
	}
	return conv(ps), conv(as), err
}

func (p schedulePauses) Resume(ctx context.Context, app, name string) (bool, error) {
	return p.m.Resume(ctx, app, name)
}
