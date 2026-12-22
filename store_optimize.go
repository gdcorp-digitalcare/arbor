package arbor

import (
	"context"
	"log/slog"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/telemetry"
)

// optimizeEvery is how often the node asks the SQLite store to refresh its
// statistics (PRAGMA optimize, which analyzes only what has changed enough
// to matter): by the node's clock, on its timers.
const optimizeEvery = 6 * time.Hour

// optimizeTimeout bounds one run. The store has one connection, so a run
// holds every call behind it; it is milliseconds (6 ms at 100,000 rows,
// 55 ms at a million), so ten seconds is a database in trouble.
const optimizeTimeout = 10 * time.Second

// optimizer is a store that keeps its own statistics: *sqlite.Store (a
// method of that store alone, never of a domain interface). A node on
// Postgres or the memory store has none.
type optimizer interface {
	Optimize(ctx context.Context) (time.Duration, error)
	OpenOptimize() sqlite.OptimizeRun
}

var _ optimizer = (*sqlite.Store)(nil)

// storeOptimize is the node's service that keeps the SQLite store's
// statistics: it records the run the open made (the store imports no
// telemetry, so it kept the run's duration and outcome; the boot reads
// nothing of the store) and then asks for a run every optimizeEvery on the
// node's timers, one at a time, never from the boot or from any commit,
// claim or kernel path. A run that fails is logged and recorded as failed,
// and the interval is kept.
type storeOptimize struct {
	src    optimizer
	timers runtime.TimerSource
	log    *slog.Logger
	record func(ctx context.Context, trigger, outcome string, took time.Duration)
}

// newStoreOptimize is the service over coord when it keeps its own
// statistics; nil for any other store. record is where a run's duration
// and outcome go (telemetry.Metrics.StoreOptimized).
func newStoreOptimize(coord domain.CoordinationStore, timers runtime.TimerSource, log *slog.Logger,
	record func(ctx context.Context, trigger, outcome string, took time.Duration)) *storeOptimize {
	src, ok := coord.(optimizer)
	if !ok {
		return nil
	}
	return &storeOptimize{src: src, timers: timers, log: log, record: record}
}

// run records the open's run, then optimizes every optimizeEvery until the
// node stops.
func (o *storeOptimize) run(ctx context.Context) {
	if r := o.src.OpenOptimize(); r.Ran {
		o.note(ctx, telemetry.OptimizeOpen, r.Took, r.Err)
	}
	for {
		select {
		case <-o.timers.After(optimizeEvery):
		case <-ctx.Done():
			return
		}
		o.once(ctx)
	}
}

// once is one periodic run, bounded by optimizeTimeout.
func (o *storeOptimize) once(ctx context.Context) {
	rctx, cancel := context.WithTimeout(ctx, optimizeTimeout)
	took, err := o.src.Optimize(rctx)
	cancel()
	if ctx.Err() != nil {
		return // the node is stopping
	}
	o.note(ctx, telemetry.OptimizePeriodic, took, err)
}

func (o *storeOptimize) note(ctx context.Context, trigger string, took time.Duration, err error) {
	outcome := telemetry.OptimizeOK
	if err != nil {
		outcome = telemetry.OptimizeFailed
		o.log.WarnContext(ctx, "the SQLite store's statistics could not be refreshed; plans keep the last ones", slog.String("trigger", trigger), slog.String("error", domain.CodeOf(err)))
	}
	o.record(ctx, trigger, outcome, took)
}
