package arbor

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/store/memory"
)

// grader is a stub of a module that keeps a grade per session though no
// bundle declares it (the quality module's on-demand grades): it implements
// module.SessionPurger and drops them at a purge only. failing makes its
// purge fail.
type grader struct {
	*moduletest.Counter
	mu      sync.Mutex
	grades  map[string]string
	failing bool
	label   string // the module's name, "grades" when empty
	calls   int    // how many times SessionPurged was called
}

func newGrader() *grader {
	return &grader{Counter: moduletest.NewCounter(), grades: map[string]string{}}
}

func (g *grader) Name() string {
	if g.label != "" {
		return g.label
	}
	return "grades"
}
func (g *grader) Actions() []module.Action { return nil }
func (g *grader) Routes() []module.Route   { return nil }
func (g *grader) Views() []module.View     { return nil }

// grade is an on-demand grade of a session: no declaration involved.
func (g *grader) grade(session string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.grades[session] = "pass"
}

func (g *grader) has(session string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.grades[session]
	return ok
}

func (g *grader) SessionPurged(_ context.Context, s module.SessionRef) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls++
	if g.failing {
		return errors.New("grades: store down")
	}
	delete(g.grades, s.ID)
	return nil
}

func purgedFixture(t *testing.T) (*memory.CoordinationStore, *moduleHost, *grader, time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	store := memory.NewCoordinationStore()
	g := newGrader()
	reg, err := module.NewRegistry(moduletest.NewCounter(), g)
	require.NoError(t, err)
	h := newModuleHost(reg, store, memory.NewClock(now), slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewTracerProvider().Tracer(""))
	return store, h, g, now
}

// A session graded on demand, which never declared the grading module, then
// purged, leaves no grade: the purge-only call reaches every module that
// implements module.SessionPurger.
func TestAPurgedSessionGradedOnDemandLeavesNoGrade(t *testing.T) {
	ctx := context.Background()
	store, h, g, now := purgedFixture(t)
	closedUsing(t, store, "s1", now, "counter") // declares counter, never grades
	g.grade("s1")
	require.True(t, g.has("s1"))

	deleted, err := store.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	require.True(t, deleted)
	out := h.Purged(ctx, domain.Session{ID: "s1", Definition: domain.Definition{App: "care"}})
	assert.False(t, g.has("s1"), "the grade went with the session")
	assert.Equal(t, []domain.ModuleOutcome{{Module: "grades", OK: true}}, out)
	left, err := store.OwedLifecycleCalls(ctx, "s1", 0)
	require.NoError(t, err)
	assert.Empty(t, left, "every owed call was made and acknowledged")
}

// A module that fails its purge leaves the call owed, says so in the
// outcome, and is told again by the next sweep.
func TestAFailedPurgeCallStaysOwedAndIsRetried(t *testing.T) {
	ctx := context.Background()
	store, h, g, now := purgedFixture(t)
	closedUsing(t, store, "s1", now, "counter")
	g.grade("s1")
	g.failing = true

	_, err := store.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	s := domain.Session{ID: "s1", Definition: domain.Definition{App: "care"}}
	out := h.Purged(ctx, s)
	require.Len(t, out, 1)
	assert.False(t, out[0].OK)
	assert.Contains(t, out[0].Error, "store down")
	assert.True(t, g.has("s1"))
	left, err := store.OwedLifecycleCalls(ctx, "s1", 0)
	require.NoError(t, err)
	require.Len(t, left, 1)
	assert.Equal(t, domain.ModuleSessionPurged, left[0].Call)

	g.failing = false
	h.Retry(ctx)
	assert.False(t, g.has("s1"), "the sweep told it again")
	left, err = store.OwedLifecycleCalls(ctx, "s1", 0)
	require.NoError(t, err)
	assert.Empty(t, left)
}

// An archive does not tell the purger: its data may still be wanted.
func TestAnArchiveDoesNotCallThePurger(t *testing.T) {
	ctx := context.Background()
	store, h, g, now := purgedFixture(t)
	closedUsing(t, store, "s1", now, "counter")
	g.grade("s1")
	rec := domain.SessionArchive{Ref: "a", At: now}
	head, err := store.LedgerSince(ctx, "s1", 0, 0)
	require.NoError(t, err)
	rec.Head = head[len(head)-1].Pos
	require.NoError(t, store.ArchiveSession(ctx, "s1", rec))
	h.Retry(ctx)
	assert.True(t, g.has("s1"), "SessionDeleted at an archive; SessionPurged only at a purge")
}

// One row covers every purger, so a failure in one has the retry reach all:
// the one that succeeded is told again and answers nil, and each attempt's
// outcome names each module.
func TestAFailingPurgerHasTheRetryReachBoth(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	store := memory.NewCoordinationStore()
	a, b := newGrader(), newGrader()
	a.label, b.label = "alpha", "beta"
	b.failing = true
	reg, err := module.NewRegistry(moduletest.NewCounter(), a, b)
	require.NoError(t, err)
	h := newModuleHost(reg, store, memory.NewClock(now), slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewTracerProvider().Tracer(""))
	closedUsing(t, store, "s1", now, "counter")
	a.grade("s1")
	b.grade("s1")
	_, err = store.DeleteSession(ctx, "s1")
	require.NoError(t, err)

	first := h.Purged(ctx, domain.Session{ID: "s1", Definition: domain.Definition{App: "care"}})
	require.Len(t, first, 2)
	assert.Equal(t, domain.ModuleOutcome{Module: "alpha", OK: true}, first[0])
	assert.False(t, first[1].OK)
	assert.Equal(t, "beta", first[1].Module)
	left, err := store.OwedLifecycleCalls(ctx, "s1", 0)
	require.NoError(t, err)
	require.Len(t, left, 1, "the row stays owed")

	b.mu.Lock()
	b.failing = false
	b.mu.Unlock()
	second := h.Purged(ctx, domain.Session{ID: "s1", Definition: domain.Definition{App: "care"}})
	assert.Equal(t, []domain.ModuleOutcome{{Module: "alpha", OK: true}, {Module: "beta", OK: true}}, second, "both told again; the one that succeeded answers nil")
	assert.Equal(t, 2, a.calls)
	assert.Equal(t, 2, b.calls)
	left, err = store.OwedLifecycleCalls(ctx, "s1", 0)
	require.NoError(t, err)
	assert.Empty(t, left)
}

// keeper is a grader that keeps, by design, a copy of what it graded past
// the purge (the quality module's cases), and names it when asked.
type keeper struct {
	*grader
}

func (k keeper) KeptAfterPurge(_ context.Context, s module.SessionRef) (*domain.PurgedKept, error) {
	if s.ID != "s1" {
		return nil, nil
	}
	return &domain.PurgedKept{What: "copies", Count: 1, IDs: []string{"copy-1"}, Remove: "delete it"}, nil
}

// A purge's outcome names the copies a module keeps of the purged session
// by design (module.PurgeKeeper), so an operator who purged to remove
// content sees that copies remain and where; a module that keeps none, or
// whose purge failed, names nothing.
func TestAPurgeNamesTheCopiesAModuleKeeps(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	store := memory.NewCoordinationStore()
	a, b := newGrader(), newGrader()
	a.label, b.label = "alpha", "beta"
	reg, err := module.NewRegistry(moduletest.NewCounter(), keeper{a}, b)
	require.NoError(t, err)
	h := newModuleHost(reg, store, memory.NewClock(now), slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewTracerProvider().Tracer(""))
	closedUsing(t, store, "s1", now, "counter")
	_, err = store.DeleteSession(ctx, "s1")
	require.NoError(t, err)

	got := h.Purged(ctx, domain.Session{ID: "s1", Definition: domain.Definition{App: "care"}})
	assert.Equal(t, []domain.ModuleOutcome{
		{Module: "alpha", OK: true, Kept: &domain.PurgedKept{What: "copies", Count: 1, IDs: []string{"copy-1"}, Remove: "delete it"}},
		{Module: "beta", OK: true},
	}, got)
}

// A purge whose owed calls cannot be read is not a purge that told every
// module: the answer names the purge-only call as owed and not confirmed
// (the sweep makes it), never silence.
func TestAPurgeWhoseOwedCallsAreUnreadableIsNotConfirmed(t *testing.T) {
	ctx := context.Background()
	store, h, g, now := purgedFixture(t)
	closedUsing(t, store, "s1", now, "counter")
	g.grade("s1")
	_, err := store.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	store.FailNext("OwedLifecycleCalls", nil)

	out := h.Purged(ctx, domain.Session{ID: "s1", Definition: domain.Definition{App: "care"}})
	require.Len(t, out, 1, "one failure, not none")
	assert.False(t, out[0].OK)
	assert.Contains(t, out[0].Error, "owed, not confirmed")
	assert.True(t, g.has("s1"), "nothing was told")
	left, err := store.OwedLifecycleCalls(ctx, "s1", 0)
	require.NoError(t, err)
	require.NotEmpty(t, left, "the purge-only call is still owed")

	h.Retry(ctx)
	assert.False(t, g.has("s1"), "the sweep made it")
}
