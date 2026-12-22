package sqlite

import (
	"context"
	"log/slog"
	"time"
)

// The store keeps its statistics (the planner's sqlite_stat1) with PRAGMA
// optimize, which analyzes only the tables whose indexes the planner has
// used and whose rows have changed enough to matter. analysis_limit bounds
// what one analysis reads, so a run is milliseconds on a large file (about
// 6 ms at 100,000 sessions and as many actors, 55 ms at a million rows, the
// worst case: measure_optimize_test.go). The store has one connection, so
// a run holds every other call behind it; that is why it runs at the open,
// before a call can be made, and then only when the root asks (Optimize,
// every six hours by the node's timers), never on a commit, claim or any
// kernel path.
const analysisLimitStmt = "PRAGMA analysis_limit=400"

// analysisLimitOff puts the limit back to none: it is a setting of the
// connection, which the pool keeps, and an ANALYZE a person runs later
// (or a test) reads every row.
const analysisLimitOff = "PRAGMA analysis_limit=0"

// optimizeAtOpen is SQLite's documented at-open form: 0x10002 considers
// every table, so a database never analyzed gets statistics.
const optimizeAtOpen = "PRAGMA optimize=0x10002"

// OptimizeRun is one run of PRAGMA optimize as the store measured it: how
// long the connection was held (by the store's clock; zero without one) and
// what it ended with. Ran is false for a run the store did not make.
type OptimizeRun struct {
	Ran  bool
	Took time.Duration
	Err  error
}

// OpenOptimize is the run the open made, for the root to record once the
// node's telemetry exists (the store imports no telemetry). It did not run
// for an in-process (":memory:") database: that one opens empty, so there
// is nothing to analyze, and tests open a great many.
func (s *Store) OpenOptimize() OptimizeRun { return s.openOptimize }

// Optimize runs PRAGMA optimize on the store's connection with
// analysis_limit in effect, and returns how long the connection was held
// (by the store's clock). A method of this store alone, called by the
// node's service on its timers; never by a commit, claim or boot path.
func (s *Store) Optimize(ctx context.Context) (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.optimizeLocked(ctx, "PRAGMA optimize")
}

// optimizeLocked runs stmt after analysis_limit on one connection, under
// the store's lock (or before the store is shared), and counts the run.
func (s *Store) optimizeLocked(ctx context.Context, stmt string) (time.Duration, error) {
	s.optimizeRuns.Add(1)
	at := s.calls.now()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return 0, fail(ctx, "sqlite: optimize", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), analysisLimitOff)
		_ = conn.Close()
	}()
	// the limit is a setting of the connection; set it on the one the run uses
	if _, err := conn.ExecContext(ctx, analysisLimitStmt); err != nil {
		return s.calls.now().Sub(at), fail(ctx, "sqlite: optimize", err)
	}
	_, err = conn.ExecContext(ctx, stmt)
	took := s.calls.now().Sub(at)
	if err != nil {
		return took, fail(ctx, "sqlite: optimize", err)
	}
	return took, nil
}

// optimizeOpen is the open's run: statistics for a database never analyzed.
// A failure is logged and kept, never the open's: statistics are an
// optimization.
func (s *Store) optimizeOpen() {
	if s.path == ":memory:" {
		return
	}
	ctx := context.Background()
	took, err := s.optimizeLocked(ctx, optimizeAtOpen)
	s.openOptimize = OptimizeRun{Ran: true, Took: took, Err: err}
	if err != nil {
		slog.WarnContext(ctx, "the store's statistics could not be refreshed at open; plans may lack them until the next run", slog.String("path", s.path), slog.Any("error", err))
	}
}
