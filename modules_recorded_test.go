package arbor

import (
	"context"
	"encoding/json"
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

// recordingCounter is the reference module with its counter_add tool
// declared recorded, as the coding module's ws_ tools are.
type recordingCounter struct{ *moduletest.Counter }

func (r recordingCounter) For(a module.ActorScope, d module.Declared) module.Capability {
	return recordingCap{r.Counter.For(a, d)}
}

type recordingCap struct{ module.Capability }

func (c recordingCap) Tools() []module.Tool {
	tools := c.Capability.Tools()
	for i := range tools {
		tools[i].Recorded = tools[i].Name == "counter_add"
	}
	return tools
}

// The node's module host hands the loop a module tool's Recorded as it is
// declared, so the loop can answer it from a fork's record.
func TestTheModuleHostCarriesAToolsRecordedFlag(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	store := memory.NewCoordinationStore()
	reg, err := module.NewRegistry(recordingCounter{moduletest.NewCounter()})
	require.NoError(t, err)
	h := newModuleHost(reg, store, memory.NewClock(now), slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewTracerProvider().Tracer(""))

	params, _ := json.Marshal(map[string]any{"uses": map[string]any{"counter": map[string]any{}}})
	root := domain.Agent{ID: "s1-root", SessionID: "s1", DefinitionURN: "care:root:1", Status: domain.AgentInitializing,
		State: json.RawMessage(`{}`), MaxLifetimeAt: now.Add(time.Hour), CreatedAt: now}
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0", Build: "d1",
		Manifest: json.RawMessage(`{"app":"care","roots":["root"], "session": {"exposed": ["root"]},"agents":{"root":{"modules":{}}}}`), Params: params},
		Status: domain.SessionRunning, EntryAgent: root.ID, CreatedAt: now}
	require.NoError(t, store.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))

	tools, err := h.Tools(ctx, root, nil)
	require.NoError(t, err)
	got := map[string]bool{}
	for _, tl := range tools {
		got[tl.Name] = tl.Recorded
	}
	assert.Equal(t, map[string]bool{"counter_add": true, "counter_get": false}, got)
}
