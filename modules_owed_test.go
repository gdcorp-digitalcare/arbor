package arbor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

// flaky is a module whose close always fails.
type flaky struct{ *moduletest.Counter }

func (flaky) Name() string             { return "flaky" }
func (flaky) Actions() []module.Action { return nil }
func (flaky) Routes() []module.Route   { return nil }
func (flaky) Views() []module.View     { return nil }
func (flaky) SessionClosed(context.Context, module.SessionRef) error {
	return errors.New("flaky: down")
}

// closedUsing creates a session whose app uses mods and closes it (its one
// root killed), so it owes each module its close.
func closedUsing(t *testing.T, s *memory.CoordinationStore, id string, now time.Time, mods ...string) {
	t.Helper()
	ctx := context.Background()
	uses := map[string]any{}
	for _, m := range mods {
		uses[m] = map[string]any{}
	}
	params, _ := json.Marshal(map[string]any{"uses": uses})
	root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "care:root:1", Status: domain.AgentInitializing,
		State: json.RawMessage(`{}`), MaxLifetimeAt: now.Add(time.Hour), CreatedAt: now}
	ses := domain.Session{ID: id, Definition: domain.Definition{App: "care", Release: "1.0.0", Build: "d1",
		Manifest: json.RawMessage(`{"app":"care","roots":["root"], "session": {"exposed": ["root"]},"agents":{"root":{"modules":{}}}}`), Params: params},
		Status: domain.SessionRunning, EntryAgent: root.ID, CreatedAt: now}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	_, err := s.KillSubtree(ctx, root.ID, now)
	require.NoError(t, err)
}

// A module that keeps failing starves no other: 300 owed closes of a module
// that fails, more than one sweep takes, and then one of a module that
// works. The first sweep makes the oldest 256 and each fails; they go to
// the back of the line (DeferLifecycleCall), so the next sweep reaches the
// working module's close and makes it.
func TestAFailingModuleStarvesNoNewerCall(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	clock := memory.NewClock(now)
	store := memory.NewCoordinationStore()
	works := moduletest.NewCounter()
	reg, err := module.NewRegistry(works, flaky{moduletest.NewCounter()})
	require.NoError(t, err)
	h := newModuleHost(reg, store, clock, slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewTracerProvider().Tracer(""))

	for i := range 300 {
		closedUsing(t, store, fmt.Sprintf("f%03d", i), now, "flaky")
	}
	closedUsing(t, store, "w", now, "counter")
	owed, err := store.OwedLifecycleCalls(ctx, "", 0)
	require.NoError(t, err)
	require.Len(t, owed, 301)
	require.Greater(t, len(owed), lifecycleBatch, "more failing calls than one sweep takes")

	h.Retry(ctx)
	assert.Empty(t, works.Calls("w"), "the first sweep took the oldest, all failing")
	clock.Advance(time.Second)
	h.Retry(ctx)
	assert.Equal(t, []string{"closed"}, works.Calls("w"), "the next sweep reaches the working module's call")
	left, err := store.OwedLifecycleCalls(ctx, "", 0)
	require.NoError(t, err)
	assert.Len(t, left, 300, "the failing calls stay owed")
	for _, c := range left {
		assert.Equal(t, "flaky", c.Module)
		assert.NotNil(t, c.AttemptedAt, "each was attempted")
	}
}

// A deferral that fails leaves the call owed where it was, never attempted
// as far as the list says, and the sweep goes on to the next call.
func TestAFailedDeferralLeavesTheCallOwed(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	store := memory.NewCoordinationStore()
	works := moduletest.NewCounter()
	reg, err := module.NewRegistry(works, flaky{moduletest.NewCounter()})
	require.NoError(t, err)
	h := newModuleHost(reg, store, memory.NewClock(now), slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewTracerProvider().Tracer(""))
	closedUsing(t, store, "f", now, "flaky")
	closedUsing(t, store, "w", now, "counter")

	store.FailNext("DeferLifecycleCall", nil)
	h.Retry(ctx)
	assert.Equal(t, []string{"closed"}, works.Calls("w"), "the sweep went on")
	left, err := store.OwedLifecycleCalls(ctx, "", 0)
	require.NoError(t, err)
	require.Len(t, left, 1)
	assert.Equal(t, "flaky", left[0].Module)
	assert.Nil(t, left[0].AttemptedAt, "not moved: the deferral failed")
}
