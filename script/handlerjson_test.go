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

// What a tool handler returns becomes the call's result through the VM's
// JSON.stringify: an undefined object value is dropped, at any depth. The
// SDK's JsonResult type allows one (a handler with two differently shaped
// returns), so this is the encoding it rests on.
const handlerJSONApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'help' })
  .tool({
    name: 'shape', description: 'Returns by its argument.', params: { type: 'object' },
    handler: (args: any, ctx) => {
      switch (args.which) {
        case 'flat': return { a: 1, b: undefined } as any;
        case 'nested': return { a: { b: undefined, c: 2 } } as any;
        case 'none': return undefined as any;
        case 'bare': return;
        case 'gated':
          if (!ctx.approved) return ctx.needsApproval('over $100');
          return { refunded: true, note: undefined } as any;
      }
      return {};
    },
  });

export default bundle({ app: 'desk', roots: [desk], session: { exposed: [desk] } });
`

func TestAHandlerResultDropsUndefinedKeys(t *testing.T) {
	var results = map[string]string{}
	var errs = map[string]error{}
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		require.Len(t, req.Tools, 1)
		call := func(id string, approved bool, which string) {
			rec := domain.NewToolCallRecorder(id)
			if approved {
				rec.Approval = &domain.CallApproval{By: "op-1"}
			}
			out, err := req.Tools[0].Call(ctx, rec, json.RawMessage(`{"which":"`+which+`"}`))
			results[id], errs[id] = string(out), err
		}
		call("flat", false, "flat")
		call("nested", false, "nested")
		call("none", false, "none")
		call("bare", false, "bare")
		call("held", false, "gated")
		call("approved", true, "gated")
	}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(handlerJSONApp), 0o644))
	l, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: loop})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), l, build.Options{Dir: dir, SDK: buildtest.SDK(t)})
	require.NoError(t, err)
	app, err := l.LoadCode(context.Background(), domain.Code{App: "desk", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "desk", Release: "1.0.0"}, Status: domain.SessionRunning}
	row := domain.Agent{ID: "desk-1", SessionID: "s1", DefinitionURN: "desk:desk:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`), Epoch: 1}
	turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"go"}`)}})
	require.NoError(t, err)
	_, err = turn.Step(context.Background(), nil)
	require.NoError(t, err)

	require.NoError(t, errs["flat"])
	assert.JSONEq(t, `{"a":1}`, results["flat"], "an undefined key is dropped")
	require.NoError(t, errs["nested"])
	assert.JSONEq(t, `{"a":{"c":2}}`, results["nested"], "and at any depth")
	// today's behaviour, unchanged: a handler that returns undefined (or
	// returns nothing) has the result null
	require.NoError(t, errs["none"])
	assert.Equal(t, `null`, results["none"], "today's behaviour, unchanged: return undefined is null")
	require.NoError(t, errs["bare"])
	assert.Equal(t, `null`, results["bare"], "today's behaviour, unchanged: no return is null")
	// the hold carries nothing of the handler's JSON (its wire is the SDK's
	// own); the run an approval brings back is the result path again
	h, ok := domain.AsHold(errs["held"])
	require.True(t, ok, "%v", errs["held"])
	assert.Equal(t, domain.Hold{Reason: domain.HoldApproval, Prompt: "over $100"}, *h)
	require.NoError(t, errs["approved"])
	assert.JSONEq(t, `{"refunded":true}`, results["approved"], "the approved run drops an undefined key too")
}
