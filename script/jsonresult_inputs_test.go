package script_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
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
// the encoding the types rest on for the payloads of ctx.emit, ctx.send and
// ctx.event, ctx.answer, a recorded call's result, a module call's args and a
// tool's `before` (the returns are in jsonresult_returns_test.go, a relay's
// presented body in the root package, and setState's patch below).
const inputsApp = `import { actor, agent, bundle } from '@arbor/sdk';

const flat = () => ({ a: 1, b: undefined });
const nested = () => ({ a: { b: undefined, c: 2 } });

const worker = agent('worker', { instructions: 'work' });
const kid = actor('kid', { receive() {} });

const desk = agent('desk', { instructions: 'help' })
  .subagents(worker)
  .tool({
    name: 'shape', description: 'Shapes its arguments.', params: { type: 'object' },
    before: (args) => ({ ...args, gone: undefined, nested: { x: undefined, y: 2 } }),
    handler: (args) => ({ keys: Object.keys(args), nestedKeys: Object.keys(args['nested'] as object) }),
  })
  .hooks({
    beforeTurn: (ctx) => {
      switch (ctx.messages[0]?.payload?.text) {
        case 'emit': ctx.emit('shown', flat()); ctx.emit('shown', nested()); break;
        case 'send': ctx.send('parent', 'note', flat()); ctx.send('parent', 'note', nested()); break;
        case 'event': ctx.event('ext.shown', flat()); ctx.event('ext.shown', nested()); break;
        case 'spawn': ctx.spawn('worker', flat()); ctx.spawn('worker', nested()); break;
        case 'wake': ctx.wake({ in: '5m', payload: flat() }); ctx.wake({ in: '6m', payload: nested() }); break;
      }
    },
  });

const typed = agent('typed', { instructions: 'type' }).reply({ type: 'object' }).hooks({
  beforeTurn: (ctx) => ctx.answer({ a: 1, b: undefined, n: { x: undefined, y: 2 } }),
});

const stater = agent('stater', { instructions: 'state' }).hooks({
  beforeTurn: (ctx) => {
    switch (ctx.messages[0]?.payload?.text) {
      case 'undefined': ctx.setState({ a: undefined }); break;
      case 'null': ctx.setState({ a: null }); break;
      case 'nested': ctx.setState({ n: { x: undefined, y: null } }); break;
      case 'function': ctx.setState((s) => ({ ...s, a: undefined })); break;
      case 'only undefined': ctx.setState({ a: undefined, b: undefined, n: undefined }); break;
    }
  },
});

const shower = actor('shower', {
  async receive(ctx, batch) {
    for (const m of batch) {
      if (m.type !== 'user_msg') continue;
      switch ((m.body as { text: string }).text) {
        case 'emit': ctx.emit('shown', flat()); ctx.emit('shown', nested()); break;
        case 'send': ctx.send(ctx.self, 'tick', flat()); ctx.send(ctx.self, 'tick', nested()); break;
        case 'call': {
          const f = await ctx.call('flat', () => flat());
          const n = await ctx.call('nested', () => nested());
          ctx.emit('called', { f, n });
          break;
        }
        case 'spawn': ctx.spawn(kid, flat()); ctx.spawn(kid, nested()); break;
        case 'module':
          await ctx.use('probe').call('run', flat());
          await ctx.use('probe').call('run', nested());
          break;
      }
    }
  },
}).subagents(kid);

export default bundle({ app: 'inputs', roots: [desk, typed, stater, shower], session: { exposed: [desk, typed, stater, shower] }, uses: { probe: {} } });
`

// probeModule keeps the arguments of the calls it is handed.
type probeModule struct {
	mu   sync.Mutex
	args []string
}

func (p *probeModule) Call(_ context.Context, c script.ResourceCall) (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.args = append(p.args, string(c.Args))
	return json.RawMessage(`{}`), nil
}

func loadInputsApp(t *testing.T, loop *fakeLoop) (*script.App, *probeModule) {
	t.Helper()
	pm := &probeModule{}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(inputsApp), 0o644))
	l, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: loop, Resources: pm})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), l, build.Options{Dir: dir, SDK: buildtest.SDK(t)})
	require.NoError(t, err, "%v", res.Diagnostics)
	app, err := l.LoadCode(context.Background(), domain.Code{App: "inputs", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	return app, pm
}

func inputsTurn(t *testing.T, app *script.App, def, parent, text string, checkpoints *[]domain.Step) domain.Step {
	t.Helper()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "inputs", Release: "1.0.0"}, Status: domain.SessionRunning}
	row := domain.Agent{ID: def + "-1", SessionID: "s1", ParentID: parent, DefinitionURN: "inputs:" + def + ":1", Status: domain.AgentRunning,
		Modules: app.Manifest.Agents[def].Modules, State: json.RawMessage(`{}`), Epoch: 1}
	act := domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"`+text+`"}`)}}
	if checkpoints != nil {
		act.Checkpoint = func(_ context.Context, s domain.Step, _ ...domain.CheckpointOpts) error {
			*checkpoints = append(*checkpoints, s)
			return nil
		}
	}
	turn, err := app.Receive(context.Background(), act)
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	return out
}

const (
	flatWant   = `{"a":1}`
	nestedWant = `{"a":{"c":2}}`
)

func sentBodies(out domain.Step, typ string) []string {
	var bodies []string
	for _, s := range out.Send {
		if s.Type == typ {
			bodies = append(bodies, string(s.Body))
		}
	}
	return bodies
}

func TestAnAgentsEmitSendAndEventDropUndefinedKeys(t *testing.T) {
	app, _ := loadInputsApp(t, &fakeLoop{result: script.LoopResult{Reply: "ok"}})
	out := inputsTurn(t, app, "desk", "", "emit", nil)
	shown := outboxOf(out)
	require.Len(t, shown, 3, "two emits and the loop's reply")
	assert.JSONEq(t, flatWant, string(shown[0].Payload), "emit: an undefined key is dropped")
	assert.JSONEq(t, nestedWant, string(shown[1].Payload), "and at any depth")

	out = inputsTurn(t, app, "desk", "p-1", "send", nil)
	require.Len(t, sentBodies(out, "note"), 2)
	assert.JSONEq(t, flatWant, sentBodies(out, "note")[0], "send")
	assert.JSONEq(t, nestedWant, sentBodies(out, "note")[1])

	out = inputsTurn(t, app, "desk", "", "event", nil)
	events := eventsOf(out)
	require.Len(t, events, 2)
	assert.Equal(t, "ext.shown", events[0].Kind)
	assert.JSONEq(t, flatWant, string(events[0].Payload), "event")
	assert.JSONEq(t, nestedWant, string(events[1].Payload))
}

func TestATypedAnswerDropsUndefinedKeys(t *testing.T) {
	app, _ := loadInputsApp(t, &fakeLoop{result: script.LoopResult{Reply: "ok"}})
	out := inputsTurn(t, app, "typed", "", "go", nil)
	require.Len(t, outboxOf(out), 1)
	assert.JSONEq(t, `{"text":"{\"a\":1,\"n\":{\"y\":2}}","value":{"a":1,"n":{"y":2}}}`, string(outboxOf(out)[0].Payload), "the answer's text and its value")
}

func TestAToolsBeforeHookDropsUndefinedKeysBeforeTheHandlerSeesThem(t *testing.T) {
	var before, result json.RawMessage
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		require.Len(t, req.Tools, 1)
		call := domain.NewToolCallRecorder("c1")
		var err error
		before, err = req.Tools[0].Before(ctx, call, json.RawMessage(`{"id":"o-1"}`))
		require.NoError(t, err)
		result, err = req.Tools[0].Call(ctx, call, before)
		require.NoError(t, err)
	}
	app, _ := loadInputsApp(t, loop)
	inputsTurn(t, app, "desk", "", "go", nil)
	assert.JSONEq(t, `{"id":"o-1","nested":{"y":2}}`, string(before), "before's arguments, undefined dropped at any depth")
	assert.JSONEq(t, `{"keys":["id","nested"],"nestedKeys":["y"]}`, string(result), "the handler read no undefined key")
}

func TestAnActorsEmitAndSendDropUndefinedKeys(t *testing.T) {
	app, _ := loadInputsApp(t, &fakeLoop{result: script.LoopResult{Reply: "ok"}})
	out := inputsTurn(t, app, "shower", "", "emit", nil)
	require.Len(t, outboxOf(out), 2)
	assert.JSONEq(t, flatWant, string(outboxOf(out)[0].Payload))
	assert.JSONEq(t, nestedWant, string(outboxOf(out)[1].Payload))
	out = inputsTurn(t, app, "shower", "", "send", nil)
	require.Len(t, sentBodies(out, "tick"), 2)
	assert.JSONEq(t, flatWant, sentBodies(out, "tick")[0])
	assert.JSONEq(t, nestedWant, sentBodies(out, "tick")[1])
}

func TestARecordedCallsResultDropsUndefinedKeys(t *testing.T) {
	app, _ := loadInputsApp(t, &fakeLoop{result: script.LoopResult{Reply: "ok"}})
	var checkpoints []domain.Step
	out := inputsTurn(t, app, "shower", "", "call", &checkpoints)
	require.Len(t, checkpoints, 2)
	for i, want := range []string{flatWant, nestedWant} {
		var rec []struct {
			Result json.RawMessage `json:"result"`
		}
		require.NoError(t, json.Unmarshal(checkpoints[i].Recorded, &rec), string(checkpoints[i].Recorded))
		require.Len(t, rec, 1)
		assert.JSONEq(t, want, string(rec[0].Result), "the recorded result")
	}
	require.NotEmpty(t, outboxOf(out))
	assert.Equal(t, "called", outboxOf(out)[0].Kind)
	assert.JSONEq(t, `{"f":{"a":1},"n":{"a":{"c":2}}}`, string(outboxOf(out)[0].Payload), "what the call returned is what was recorded")
}

func TestAModuleCallsArgsDropUndefinedKeys(t *testing.T) {
	app, pm := loadInputsApp(t, &fakeLoop{result: script.LoopResult{Reply: "ok"}})
	inputsTurn(t, app, "shower", "", "module", nil)
	require.Len(t, pm.args, 2)
	assert.JSONEq(t, flatWant, pm.args[0])
	assert.JSONEq(t, nestedWant, pm.args[1])
}

// A patch is a shallow merge: an undefined key leaves that key as it is, null
// is a value, and a nested object replaces the old one whole (the encoding
// drops the undefined key inside it). The function form returns the whole
// state, so an undefined key it returns is dropped from the state.
func TestSetStateLeavesAnUndefinedKeyAndStoresNull(t *testing.T) {
	app, _ := loadInputsApp(t, &fakeLoop{result: script.LoopResult{Reply: "ok"}})
	for _, c := range []struct{ text, want string }{
		{"undefined", `{"a":1,"b":2,"n":{"x":1,"y":2,"z":3}}`},
		{"null", `{"a":null,"b":2,"n":{"x":1,"y":2,"z":3}}`},
		{"nested", `{"a":1,"b":2,"n":{"y":null}}`},
		// today's behaviour, unchanged: the function's return is the whole state
		{"function", `{"b":2,"n":{"x":1,"y":2,"z":3}}`},
		{"only undefined", `{"a":1,"b":2,"n":{"x":1,"y":2,"z":3}}`},
	} {
		t.Run(c.text, func(t *testing.T) {
			ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "inputs", Release: "1.0.0"}, Status: domain.SessionRunning}
			row := domain.Agent{ID: "stater-1", SessionID: "s1", DefinitionURN: "inputs:stater:1", Status: domain.AgentRunning,
				Modules: app.Manifest.Agents["stater"].Modules, State: json.RawMessage(`{"a":1,"b":2,"n":{"x":1,"y":2,"z":3}}`), Epoch: 1}
			turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"`+c.text+`"}`)}})
			require.NoError(t, err)
			out, err := turn.Step(context.Background(), nil)
			require.NoError(t, err)
			assert.JSONEq(t, c.want, string(out.State))
		})
	}
}

func TestASpawnsArgsAndAWakesPayloadDropUndefinedKeys(t *testing.T) {
	app, _ := loadInputsApp(t, &fakeLoop{result: script.LoopResult{Reply: "ok"}})
	for _, who := range []string{"desk", "shower"} {
		out := inputsTurn(t, app, who, "", "spawn", nil)
		spawns := spawnsOf(out)
		require.Len(t, spawns, 2, who)
		assert.JSONEq(t, flatWant, string(spawns[0].Body), who+": the child's args")
		assert.JSONEq(t, nestedWant, string(spawns[1].Body))
	}
	out := inputsTurn(t, app, "desk", "", "wake", nil)
	wakes := sentBodies(out, "wake")
	require.Len(t, wakes, 2)
	assert.JSONEq(t, flatWant, wakes[0], "the wake message's payload")
	assert.JSONEq(t, nestedWant, wakes[1])
}
