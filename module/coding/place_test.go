package coding_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/workspace/engine"
)

// recordingPlace records every call made through the seam and answers a
// fixed, empty reply.
type recordingPlace struct {
	mu    sync.Mutex
	calls []string
	// table answers ProcessTable; nil: an empty table
	table func() ([]engine.ProcessView, error)
}

func (p *recordingPlace) note(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, s)
}

func (p *recordingPlace) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

func (p *recordingPlace) Admit(context.Context) error { p.note("admit"); return nil }

func (p *recordingPlace) Open(_ context.Context, o coding.Opening) (coding.Workspace, error) {
	p.note("open")
	return o.W, nil
}

func (p *recordingPlace) Reach(context.Context, coding.Workspace) error { return nil }

func (p *recordingPlace) Operate(_ context.Context, _ coding.Workspace, _ engine.Call, op string, _ json.RawMessage, _ *coding.GitCredential) (engine.Reply, error) {
	p.note("operate:" + op)
	return engine.Reply{Result: json.RawMessage(`{}`)}, nil
}

func (p *recordingPlace) Standing(context.Context, coding.Workspace) (engine.Standing, error) {
	p.note("standing")
	return engine.Standing{}, nil
}

func (p *recordingPlace) Events(context.Context, coding.Workspace, engine.Cursor, int) (engine.EventRead, error) {
	p.note("events")
	return engine.EventRead{}, nil
}

func (p *recordingPlace) Checkpoint(context.Context, coding.Workspace, string) (json.RawMessage, error) {
	p.note("checkpoint")
	return json.RawMessage(`{"result":{}}`), nil
}

func (p *recordingPlace) FinalCheckpoint(context.Context, coding.Workspace, string) (*coding.Checkpointed, error) {
	p.note("final_checkpoint")
	return nil, nil
}

func (p *recordingPlace) ProcessTable(context.Context, coding.Workspace) ([]engine.ProcessView, error) {
	p.note("process_table")
	if p.table != nil {
		return p.table()
	}
	return nil, nil
}

func (p *recordingPlace) Processes(context.Context, coding.Workspace) ([]engine.ProcessView, error) {
	p.note("processes")
	return nil, nil
}

func (p *recordingPlace) Kept(context.Context, coding.Workspace) ([]engine.ProcessView, error) {
	p.note("kept")
	return nil, nil
}

func (p *recordingPlace) PushPlan(context.Context, coding.Workspace) (engine.PushPlan, error) {
	p.note("push_plan")
	return engine.PushPlan{}, nil
}

func (p *recordingPlace) End(context.Context, coding.Workspace, string) error {
	p.note("end")
	return nil
}

func (p *recordingPlace) Remove(context.Context, coding.Workspace) error {
	p.note("remove")
	return nil
}

func (p *recordingPlace) Watch(context.Context) error  { p.note("watch"); return nil }
func (p *recordingPlace) Recover(context.Context)      { p.note("recover") }
func (p *recordingPlace) Stop(context.Context, string) { p.note("stop") }

func placeFixture(t *testing.T) (*fixture, *recordingPlace, map[string]module.Method) {
	t.Helper()
	f := newFixture(t)
	p := &recordingPlace{}
	f.m.UsePlace(p)
	_, _, err := f.store.Create(context.Background(), storetest.Sample("s1.ws", "s1"))
	require.NoError(t, err)
	methods := f.m.For(module.ActorScope{Actor: "s1.ws", Definition: coding.Definition}, nil).Methods()
	require.NotNil(t, methods)
	return f, p, methods
}

// Every operation of the workspace actor is performed by its place: a
// recording place is asked for each one, and nothing else answers.
func TestEveryOperationIsPerformedByThePlace(t *testing.T) {
	_, p, methods := placeFixture(t)
	call := module.CallInfo{Actor: "s1.ws", Session: module.SessionRef{ID: "s1", App: "fixer"}}
	for _, op := range coding.Operations() {
		fn, ok := methods[op]
		require.True(t, ok, op)
		before := len(p.seen())
		_, err := fn(context.Background(), call, json.RawMessage(`{}`))
		require.NoError(t, err, op)
		assert.Equal(t, append(p.seen()[:before:before], "operate:"+op), p.seen(), "%s reaches the place once", op)
	}
}

// The lifecycle's methods go through the place as well: open's reply,
// checkpoint, close (its final checkpoint, its end, the held calls' kept
// processes), and the node's watch, recovery and stop.
func TestTheLifecycleIsPerformedByThePlace(t *testing.T) {
	ctx := context.Background()
	f, p, methods := placeFixture(t)
	call := module.CallInfo{Actor: "s1.ws", Session: module.SessionRef{ID: "s1", App: "fixer"}}

	require.NoError(t, f.store.AddWait(ctx, storetest.SampleWait("w1", "s1.ws", "s1")))
	_, err := methods[coding.MethodOpen](ctx, call, json.RawMessage(`{}`))
	require.NoError(t, err)
	_, err = methods[coding.MethodCheckpoint](ctx, call, json.RawMessage(`{}`))
	require.NoError(t, err)
	require.NoError(t, f.m.Watch(ctx))
	f.m.Stop(ctx)
	f.m.Recover(ctx)
	_, err = f.m.ListedProcesses(ctx, "s1.ws")
	require.NoError(t, err)
	_, _, err = f.m.PushPrompt(ctx, domain.Agent{ID: "s1.ws"})
	require.NoError(t, err)
	_, err = methods[coding.MethodClose](ctx, call, json.RawMessage(`{}`))
	require.NoError(t, err)
	require.NoError(t, f.m.SessionDeleted(ctx, module.SessionRef{ID: "s1", App: "fixer"}))

	seen := p.seen()
	for _, want := range []string{"standing", "checkpoint", "watch", "stop", "final_checkpoint", "end", "kept", "remove", "push_plan", "processes", "recover"} {
		assert.Contains(t, seen, want)
	}
	assert.False(t, f.m.Live("s1.ws"), "no engine was built: the place answered everything")
}

// A notice that meets a closed place never answers a held wait as "no such
// process": the table is the strict read, so a closed place is an error and
// the wait stays held. An open place with no such process does answer it.
func TestANoticeOnAClosedPlaceLeavesTheHeldWaits(t *testing.T) {
	ctx := context.Background()
	notice := json.RawMessage(`{"action":"notice"}`)
	call := module.CallInfo{Actor: "s1.ws", Session: module.SessionRef{ID: "s1", App: "fixer"}}

	for _, tc := range []struct {
		name     string
		table    func() ([]engine.ProcessView, error)
		answered bool
	}{
		{"closed", func() ([]engine.ProcessView, error) {
			return nil, domain.Conflict(engine.CodeClosed, "the workspace is closed")
		}, false},
		{"no such process", func() ([]engine.ProcessView, error) { return nil, nil }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, p, methods := placeFixture(t)
			p.table = tc.table
			require.NoError(t, f.store.AddWait(ctx, storetest.SampleWait("w1", "s1.ws", "s1")))
			_, err := methods[engine.OpProcess](ctx, call, notice)
			require.NoError(t, err)
			left, err := f.store.ListWaits(ctx, "s1.ws")
			require.NoError(t, err)
			if tc.answered {
				assert.Empty(t, left)
			} else {
				assert.Len(t, left, 1, "the wait stays held")
			}
		})
	}
}
