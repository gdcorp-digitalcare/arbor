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

// A tool's output schema, its hooks and the mock tool (docs/2026-10-21-design-eval.md
// §5.6), through the real SDK: the build records them in the manifest, the
// host hands them to the loop as the tool's Output, Before, After and
// Mock, and the hooks run in the sandbox apart from the handler, so the
// loop can run them around an answer in the handler's place.

const toolsApp = `import { agent, bundle } from '@arbor/sdk';

const order = { type: 'object', properties: { id: { type: 'string' }, status: { enum: ['open', 'shipped'] } }, required: ['id', 'status'] };

const desk = agent('desk', { instructions: 'help' })
  .tool({
    name: 'lookup_order', description: 'Looks an order up.', params: { type: 'object', properties: { id: { type: 'string' } } }, output: order,
    before: (args) => ({ ...args, region: 'eu' }),
    handler: (args, ctx) => { ctx.cost(7); return { id: args.id, status: 'open' }; },
    after: (result, args, ctx) => {
      ctx.setState({ ...ctx.agent.state, last: result.id });
      ctx.event('desk.looked_up', { id: result.id });
      ctx.cost(3);
      return { order: result, region: args.region };
    },
  })
  .tool({ name: 'ship_order', description: 'Ships an order.', params: { type: 'object' }, output: order });

export default bundle({ app: 'desk', roots: [desk], session: { exposed: [desk] } });
`

func buildToolsApp(t *testing.T, loop *fakeLoop) (*script.App, domain.Manifest) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(toolsApp), 0o644))
	sdk := buildtest.SDK(t)
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: loop})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "desk", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	m, err := domain.ParseManifest(res.Manifest)
	require.NoError(t, err)
	return app, m
}

func TestAToolsOutputHooksAndMockReachTheLoop(t *testing.T) {
	type ran struct {
		args, result, shown json.RawMessage
		beforeErr, afterErr error
		callErr             error
		cost                domain.Cost
		events              []domain.LedgerEventInput
	}
	var got ran
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		require.Len(t, req.Tools, 2)
		var lookup, ship domain.LoopTool
		for _, tl := range req.Tools {
			if tl.Name == "lookup_order" {
				lookup = tl
			} else {
				ship = tl
			}
		}
		assert.JSONEq(t, `{"type":"object","properties":{"id":{"type":"string"},"status":{"enum":["open","shipped"]}},"required":["id","status"]}`, string(lookup.Output))
		assert.False(t, lookup.Mock)
		require.NotNil(t, lookup.Before)
		require.NotNil(t, lookup.After)
		require.NotNil(t, lookup.Call)
		assert.True(t, ship.Mock, "no handler: a mock")
		assert.Nil(t, ship.Call)
		assert.Nil(t, ship.Before)
		assert.Nil(t, ship.After)
		assert.NotEmpty(t, ship.Output)

		call := domain.NewToolCallRecorder("call-1")
		got.args, got.beforeErr = lookup.Before(ctx, call, json.RawMessage(`{"id":"o-1"}`))
		got.result, got.callErr = lookup.Call(ctx, call, got.args)
		// the loop hands after an answer in the handler's place as it would the handler's
		got.shown, got.afterErr = lookup.After(ctx, call, json.RawMessage(`{"id":"o-9","status":"shipped"}`), got.args)
		got.cost, _ = call.Cost()
		got.events = call.Events()
	}
	app, m := buildToolsApp(t, loop)
	assert.Equal(t, []string{"ship_order"}, m.Agents["desk"].MockTools)
	assert.Len(t, m.Agents["desk"].ToolOutput, 2, "the build records every output schema")

	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "desk", Release: "1.0.0"}, Status: domain.SessionRunning}
	row := domain.Agent{ID: "desk-1", SessionID: "s1", DefinitionURN: "desk:desk:1", Status: domain.AgentRunning, State: json.RawMessage(`{"n":1}`), Epoch: 2}
	turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"where is o-1"}`)}})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)

	require.NoError(t, got.beforeErr)
	require.NoError(t, got.callErr)
	require.NoError(t, got.afterErr)
	assert.JSONEq(t, `{"id":"o-1","region":"eu"}`, string(got.args), "before's arguments")
	assert.JSONEq(t, `{"id":"o-1","status":"open"}`, string(got.result), "the handler's result")
	assert.JSONEq(t, `{"order":{"id":"o-9","status":"shipped"},"region":"eu"}`, string(got.shown), "after shaped the answer it was handed")
	assert.Equal(t, int64(10), got.cost.Total, "the handler's and after's ctx.cost, on the call")
	require.Len(t, got.events, 1)
	assert.Equal(t, "desk.looked_up", got.events[0].Kind, "after's ctx.event is the call's")
	var state map[string]any
	require.NoError(t, json.Unmarshal(out.State, &state))
	assert.Equal(t, "o-9", state["last"], "after's ctx.setState is the step's: the state is derived from the answer")
}
