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

// A value an author hands Arbor to encode is JsonResult: the host encodes it
// as JSON, which leaves an undefined object value out at any depth. This is
// the encoding the types rest on for a tool's `after` and an actor's
// `receive` (the relay's summary is proved in the root package,
// TestARelaysSummaryDropsUndefinedKeys; the handler's is
// TestAHandlerResultDropsUndefinedKeys).
const returnsApp = `import { actor, agent, bundle } from '@arbor/sdk';

const shower = actor('shower', {
  receive(_ctx, batch) {
    for (const m of batch) {
      if (m.type !== 'user_msg') continue;
      switch ((m.body as { text: string }).text) {
        case 'flat': return { a: 1, b: undefined } as any;
        case 'nested': return { a: { b: undefined, c: 2 } } as any;
      }
    }
  },
});

const desk = agent('desk', { instructions: 'help' })
  .tool({
    name: 'shape', description: 'Shapes by its argument.', params: { type: 'object' },
    handler: () => ({}),
    after: (_result, args: any) => (args.which === 'flat' ? { a: 1, b: undefined } : { a: { b: undefined, c: 2 } }) as any,
  });

export default bundle({ app: 'returns', roots: [shower, desk], session: { exposed: [desk] } });
`

func loadReturnsApp(t *testing.T, loop *fakeLoop) *script.App {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(returnsApp), 0o644))
	l, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: loop})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), l, build.Options{Dir: dir, SDK: buildtest.SDK(t)})
	require.NoError(t, err)
	app, err := l.LoadCode(context.Background(), domain.Code{App: "returns", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	return app
}

func TestAnAfterHooksResultDropsUndefinedKeys(t *testing.T) {
	shown := map[string]json.RawMessage{}
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		require.Len(t, req.Tools, 1)
		for _, which := range []string{"flat", "nested"} {
			out, err := req.Tools[0].After(ctx, domain.NewToolCallRecorder(which), json.RawMessage(`{}`), json.RawMessage(`{"which":"`+which+`"}`))
			require.NoError(t, err)
			shown[which] = out
		}
	}
	app := loadReturnsApp(t, loop)
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "returns", Release: "1.0.0"}, Status: domain.SessionRunning}
	row := domain.Agent{ID: "desk-1", SessionID: "s1", DefinitionURN: "returns:desk:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`), Epoch: 1}
	turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"go"}`)}})
	require.NoError(t, err)
	_, err = turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":1}`, string(shown["flat"]), "an undefined key is dropped")
	assert.JSONEq(t, `{"a":{"c":2}}`, string(shown["nested"]), "and at any depth")
}

func TestAnActorsReceiveReturnDropsUndefinedKeys(t *testing.T) {
	app := loadReturnsApp(t, &fakeLoop{result: script.LoopResult{Reply: "ok"}})
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "returns", Release: "1.0.0"}, Status: domain.SessionRunning}
	for text, want := range map[string]string{"flat": `{"a":1}`, "nested": `{"a":{"c":2}}`} {
		row := domain.Agent{ID: "shower-1", SessionID: "s1", DefinitionURN: "returns:shower:1", Status: domain.AgentRunning,
			Modules: app.Manifest.Agents["shower"].Modules, State: json.RawMessage(`{}`), Epoch: 1}
		turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{say(1, text)}})
		require.NoError(t, err)
		out, err := turn.Step(context.Background(), nil)
		require.NoError(t, err)
		assert.JSONEq(t, want, string(out.Projection), "the projection receive returned, %s", text)
	}
}
