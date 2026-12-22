package arbor

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// The node keeps the SQLite store's statistics (store_optimize.go): the
// run the open made is recorded when the node runs, then one run every six
// hours of the node's clock on its timers, none before. These tests drive
// the service on fake timers, so none waits on the wall clock.

type optimizeRecord struct {
	trigger, outcome string
	took             time.Duration
}

type scriptedOptimizer struct {
	*memory.CoordinationStore
	mu    sync.Mutex
	open  sqlite.OptimizeRun
	runs  int
	err   error
	took  time.Duration
	recs  []optimizeRecord
	timer *runtime.FakeTimers
}

func (s *scriptedOptimizer) Optimize(context.Context) (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs++
	return s.took, s.err
}

func (s *scriptedOptimizer) OpenOptimize() sqlite.OptimizeRun { return s.open }

func (s *scriptedOptimizer) record(_ context.Context, trigger, outcome string, took time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recs = append(s.recs, optimizeRecord{trigger, outcome, took})
}

func (s *scriptedOptimizer) snapshot() (int, []optimizeRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs, append([]optimizeRecord(nil), s.recs...)
}

func startOptimize(t *testing.T, s *scriptedOptimizer, clock *memory.Clock) {
	t.Helper()
	s.timer = runtime.NewFakeTimers(clock)
	svc := newStoreOptimize(s, s.timer, slog.New(slog.NewTextHandler(io.Discard, nil)), s.record)
	require.NotNil(t, svc)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	require.True(t, s.timer.Await(1, 20*time.Second), "the service waits on the node's timers")
}

// The service records the open's run once, runs nothing before the first
// interval is out, and runs once for each interval advanced.
func TestStoreOptimizeRunsOncePerIntervalAndNotBefore(t *testing.T) {
	clock := memory.NewClock(time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC))
	s := &scriptedOptimizer{CoordinationStore: memory.NewCoordinationStore(), took: 3 * time.Millisecond,
		open: sqlite.OptimizeRun{Ran: true, Took: 2 * time.Millisecond}}
	startOptimize(t, s, clock)

	runs, recs := s.snapshot()
	assert.Zero(t, runs, "no periodic run at the start")
	assert.Equal(t, []optimizeRecord{{"open", "ok", 2 * time.Millisecond}}, recs, "the open's run, recorded once")

	clock.Advance(optimizeEvery - time.Second)
	assert.Zero(t, s.timer.Fire(), "not before the interval is out")
	runs, _ = s.snapshot()
	assert.Zero(t, runs)

	for i := 1; i <= 3; i++ {
		clock.Advance(optimizeEvery)
		require.Equal(t, 1, s.timer.Fire())
		require.True(t, s.timer.Await(1, 20*time.Second), "the next interval is armed once the run is done")
		runs, recs = s.snapshot()
		assert.Equal(t, i, runs, "one run for each interval")
		assert.Equal(t, optimizeRecord{"periodic", "ok", 3 * time.Millisecond}, recs[len(recs)-1])
	}
}

// A store whose open made no run (an in-process database) records no open.
func TestStoreOptimizeRecordsNoOpenRunWhenThereWasNone(t *testing.T) {
	s := &scriptedOptimizer{CoordinationStore: memory.NewCoordinationStore()}
	startOptimize(t, s, memory.NewClock(time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)))
	_, recs := s.snapshot()
	assert.Empty(t, recs)
}

// A run that fails is logged, recorded as failed, and the interval is kept.
func TestStoreOptimizeFailureIsRecordedAndKeepsItsInterval(t *testing.T) {
	clock := memory.NewClock(time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC))
	s := &scriptedOptimizer{CoordinationStore: memory.NewCoordinationStore(), err: errors.New("disk I/O"),
		open: sqlite.OptimizeRun{Ran: true, Err: errors.New("busy")}}
	startOptimize(t, s, clock)
	_, recs := s.snapshot()
	assert.Equal(t, []optimizeRecord{{"open", "failed", 0}}, recs)

	for i := 1; i <= 2; i++ {
		clock.Advance(optimizeEvery)
		require.Equal(t, 1, s.timer.Fire())
		require.True(t, s.timer.Await(1, 20*time.Second), "the interval is armed again after a failure")
		runs, recs := s.snapshot()
		assert.Equal(t, i, runs)
		assert.Equal(t, "failed", recs[len(recs)-1].outcome)
	}
}

// Only a store that keeps its own statistics gets the service.
func TestStoreOptimizeAttachesOnlyToTheSQLiteStore(t *testing.T) {
	timers := runtime.NewFakeTimers(memory.NewClock(time.Time{}))
	assert.Nil(t, newStoreOptimize(memory.NewCoordinationStore(), timers, slog.Default(), nil))

	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	assert.NotNil(t, newStoreOptimize(s, timers, slog.Default(), nil))

	// a run against a closed database fails and says so
	require.NoError(t, s.Close())
	var got []optimizeRecord
	svc := newStoreOptimize(s, timers, slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(_ context.Context, trigger, outcome string, took time.Duration) {
			got = append(got, optimizeRecord{trigger, outcome, took})
		})
	svc.once(context.Background())
	require.Len(t, got, 1)
	assert.Equal(t, optimizeRecord{"periodic", "failed", 0}, got[0])
}
