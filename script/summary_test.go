package script_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
)

// ctx.summary (S8): a step's own one-line summary, through the real SDK.
// An actor's receive and an agent's hook write it as the step's
// arbor.summary note; an agent's tool records it on its call's handle, so
// it commits with the checkpoint that journals the call's result (a fact
// of the summary kind, which the loop's entries make the note).

const summaryApp = `import { actor, agent, bundle } from '@arbor/sdk';

const counter = actor('counter', { state: { n: 0 } }).receive((ctx, batch) => {
  ctx.state.n += batch.length;
  ctx.summary('first');
  ctx.summary('counted ' + ctx.state.n + ' messages');
});

const desk = agent('desk', { instructions: 'help' })
  .tool({
    name: 'lookup', description: 'Looks an order up.', params: { type: 'object', properties: { id: { type: 'string' } } },
    handler: (args, ctx) => { ctx.summary('looked up order ' + args.id); return { ok: true }; },
  })
  .hooks({ afterTurn: (ctx) => { ctx.summary('answered the customer'); } });

export default bundle({ app: 'sums', roots: [counter, desk], session: { exposed: [counter, desk] } });
`

func buildSummaryApp(t *testing.T, loop *fakeLoop) *script.App {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(summaryApp), 0o644))
	sdk := buildtest.SDK(t)
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: loop})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err, "%v", res.Diagnostics)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "sums", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	return app
}

func TestAnActorsSummaryIsItsStepsNote(t *testing.T) {
	app := buildSummaryApp(t, &fakeLoop{result: script.LoopResult{Reply: "ok"}})
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "sums", Release: "1.0.0"}, Status: domain.SessionRunning}
	row := domain.Agent{ID: "counter-1", SessionID: "s1", DefinitionURN: "sums:counter:1", Status: domain.AgentRunning, State: json.RawMessage(`{"n":0}`), Epoch: 1}
	turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{say(1, "a"), say(2, "b")}})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, "counted 2 messages", domain.SummaryOf(out.Notes), "the last written")
	for _, s := range out.Send {
		assert.NotEqual(t, domain.NoteSummary, s.Type, "a summary is never emitted")
	}
}

func TestAnAgentsToolAndHookWriteTheirSummaries(t *testing.T) {
	var events []domain.LedgerEventInput
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		require.Len(t, req.Tools, 1)
		call := domain.NewToolCallRecorder("call-1")
		_, err := req.Tools[0].Call(ctx, call, json.RawMessage(`{"id":"o-7"}`))
		require.NoError(t, err)
		events = call.Events()
	}
	app := buildSummaryApp(t, loop)
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "sums", Release: "1.0.0"}, Status: domain.SessionRunning}
	row := domain.Agent{ID: "desk-1", SessionID: "s1", DefinitionURN: "sums:desk:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`), Epoch: 1}
	turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{say(1, "where is o-7")}})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)

	notes, sends := domain.LoopEntries(events)
	assert.Empty(t, sends)
	assert.Equal(t, "looked up order o-7", domain.SummaryOf(notes), "the tool's, on its call: the checkpoint that journals the result")
	assert.Equal(t, "answered the customer", domain.SummaryOf(out.Notes), "the hook's, on the step")
}
