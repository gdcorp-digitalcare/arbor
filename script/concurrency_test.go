package script_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
)

// asyncBundle pins the event loop's semantics as a hook sees them: host
// operations started together run together, settle in completion order,
// and every one of them is delivered, awaited or not.
const asyncBundle = `
var __arbor_app = { default: {
  manifest() { return {}; },
  activate(name, host) {
    const fx = (k, p) => JSON.parse(host.effect(k, JSON.stringify(p)));
    const call = async (op, a) => JSON.parse(await host.call(op, JSON.stringify(a)));
    const emit = (kind, payload) => fx('emit', { kind, payload });
    const llm = async (prompt) => (await call('llm.text', { prompt })).text;
    const behaviors = {
      parallel: async () => {
        const [a, b] = await Promise.all([llm('a'), llm('b')]);
        emit('probe', { a, b });
      },
      settled: async () => {
        const r = await Promise.allSettled([llm('fail'), call('scratch.get', { key: 'k' })]);
        emit('probe', r.map((x) => (x.status === 'fulfilled' ? { ok: x.value } : { err: String(x.reason) })));
      },
      ordered: async () => {
        // Called 1, 2, 3; 3 answers at once, each answer releases the next
        // one down, so settlements must arrive 3, 2, 1 or the host serialized
        // the calls (and the first would never answer).
        const seen = [];
        const next = { '3': '2', '2': '1' };
        const track = (p) => llm(p).then(async (t) => { seen.push(t); if (next[t]) await llm('release-' + next[t]); });
        await Promise.all(['1', '2', '3'].map(track));
        emit('probe', { seen });
      },
      racer: async () => {
        const winner = await Promise.race([llm('fast'), llm('slow')]);
        await llm('release'); // the race is decided: the host lets the loser finish
        emit('probe', { winner });
      },
      blocked: async () => { await llm('block'); emit('probe', { reached: true }); },
      stuckTool: async () => { emit('probe', { tools: 'go' }); },
    };
    const run = behaviors[name];
    return {
      instructions: name.startsWith('tooler') ? 'use tools' : '',
      defaults: {},
      hooks: run ? ['beforeTurn'] : [],
      async receive(msgs) {
        if (JSON.parse(msgs).some((m) => m.kind === 'boot' || m.kind === 'terminate')) return '{}';
        if (run) { await run(); return '{}'; }
        const r = await call('loop', { messages: JSON.parse(msgs) });
        if (r.reply) emit('reply', { text: r.reply });
        return '{}';
      },
      tools() {
        return JSON.stringify([
          { name: 'alpha', description: '', params: { type: 'object' } },
          { name: 'beta', description: '', params: { type: 'object' } },
          { name: 'hang', description: '', params: { type: 'object' } },
        ]);
      },
      async callTool(tool, args) {
        if (tool === 'hang') await new Promise(() => {});
        const a = JSON.parse(args);
        fx('toolCost', { micros: a.n });
        const text = await llm(tool);
        await call('scratch.set', { key: tool, value: a.n });
        return JSON.stringify({ tool, text });
      },
    };
  },
}};
`

const asyncManifest = `{
  "app": "care", "entry": "parallel", "roots": ["parallel"], "session": {"exposed": ["parallel"]},
  "agents": {
    "parallel": {"modules": {"http": {"path": "/a", "audiences": ["anonymous"]}}},
    "settled":  {"modules": {"http": {"path": "/b", "audiences": ["anonymous"]}}},
    "ordered":  {"modules": {"http": {"path": "/c", "audiences": ["anonymous"]}}},
    "racer":    {"modules": {"http": {"path": "/d", "audiences": ["anonymous"]}}},
    "blocked":  {"modules": {"http": {"path": "/e", "audiences": ["anonymous"]}}},
    "tooler":   {"instructions": "use tools", "modules": {"http": {"path": "/f", "audiences": ["anonymous"]}}}
  }
}`

type asyncFixture struct {
	*fixture
}

func newAsyncFixture(t *testing.T, mutate func(*script.Options)) *asyncFixture {
	t.Helper()
	f := newFixture(t, mutate)
	var err error
	f.app, err = f.loader.Load(json.RawMessage(asyncManifest), []byte(asyncBundle))
	require.NoError(t, err)
	return &asyncFixture{f}
}

func (f *asyncFixture) agent(name string) domain.Agent {
	var m domain.Manifest
	_ = json.Unmarshal([]byte(asyncManifest), &m)
	return domain.Agent{ID: name + "-1", SessionID: "s1", DefinitionURN: domain.DefinitionURN("care", name, "1"),
		Modules: m.Agents[name].Modules, Status: domain.AgentRunning, State: json.RawMessage(`{}`)}
}

// stepCtx runs one step under ctx; a test that would hang on a regression
// fails at the deadline instead.
func (f *asyncFixture) stepCtx(t *testing.T, ctx context.Context, name string) (domain.Step, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	turn, err := f.app.Receive(ctx, domain.Activation{Session: f.session(), Agent: f.agent(name), Batch: []domain.Message{msg(1, domain.KindUserMsg, `{}`)}, Deltas: f})
	require.NoError(t, err)
	return turn.Step(ctx, nil)
}

func status(t *testing.T, out domain.Step) any {
	t.Helper()
	for _, e := range outboxOf(out) {
		if e.Kind == "probe" {
			var v any
			require.NoError(t, json.Unmarshal(e.Payload, &v))
			return v
		}
	}
	t.Fatalf("no probe event in %+v", outboxOf(out))
	return nil
}

// barrier makes an LLM stub that returns only once n prompts are in
// flight at the same time: serialized operations would wait forever (and the
// step's deadline would fail the test).
func barrier(n int) script.LLM {
	var mu sync.Mutex
	arrived := 0
	all := make(chan struct{})
	return func(ctx context.Context, c script.LLMTextCall) (script.LLMTextResult, error) {
		prompt := c.Prompt
		mu.Lock()
		arrived++
		if arrived == n {
			close(all)
		}
		mu.Unlock()
		select {
		case <-all:
			return script.LLMTextResult{Text: "ok:" + prompt}, nil
		case <-ctx.Done():
			return script.LLMTextResult{}, ctx.Err()
		}
	}
}

func TestHostOperationsStartedTogetherRunConcurrently(t *testing.T) {
	f := newAsyncFixture(t, func(o *script.Options) { o.LLM = barrier(2) })
	out, err := f.stepCtx(t, context.Background(), "parallel")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"a": "ok:a", "b": "ok:b"}, status(t, out))
}

func TestAllSettledSeesEveryOutcome(t *testing.T) {
	f := newAsyncFixture(t, func(o *script.Options) {
		o.LLM = textLLM(func(_ context.Context, p string) (string, error) { return "", errors.New("model down: " + p) })
	})
	out, err := f.stepCtx(t, context.Background(), "settled")
	require.NoError(t, err, "a rejected leg is the hook's to handle, not the step's")
	s := status(t, out).([]any)
	require.Len(t, s, 2)
	assert.Contains(t, s[0].(map[string]any)["err"], "model down: fail")
	assert.Equal(t, map[string]any{"ok": map[string]any{"found": false, "value": nil}}, s[1])
	assert.Contains(t, f.logs.String(), "host operation failed", "and it is in the log")
}

func TestSettlementsAreDeliveredInCompletionOrder(t *testing.T) {
	// Prompts 1 and 2 answer only once the sandbox, having seen the answer
	// above them, asks for their release; 3 answers at once.
	gates := map[string]chan struct{}{"1": make(chan struct{}), "2": make(chan struct{})}
	var once sync.Map
	f := newAsyncFixture(t, func(o *script.Options) {
		o.LLM = textLLM(func(ctx context.Context, p string) (string, error) {
			if rest, ok := strings.CutPrefix(p, "release-"); ok {
				if _, done := once.LoadOrStore(rest, true); !done {
					close(gates[rest])
				}
				return "", nil
			}
			gate, gated := gates[p]
			if !gated {
				return p, nil
			}
			select {
			case <-gate:
				return p, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		})
	})
	out, err := f.stepCtx(t, context.Background(), "ordered")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"seen": []any{"3", "2", "1"}}, status(t, out))
}

// The slow operation is held until the script says the race is decided
// (its third call, "release"), so the winner is "fast" by construction, not
// by a timer: on a loaded machine a sleep let "slow" win (CI, 2026-11-08).
func TestTheLoserOfARaceIsStillDelivered(t *testing.T) {
	slowDone := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	f := newAsyncFixture(t, func(o *script.Options) {
		o.LLM = textLLM(func(ctx context.Context, p string) (string, error) {
			switch p {
			case "slow":
				defer close(slowDone)
				select {
				case <-release:
				case <-ctx.Done():
					return "", ctx.Err()
				}
			case "release":
				releaseOnce.Do(func() { close(release) })
			}
			return p, nil
		})
	})
	out, err := f.stepCtx(t, context.Background(), "racer")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"winner": "fast"}, status(t, out))
	select {
	case <-slowDone:
	default:
		t.Fatal("the step ended before the losing operation finished")
	}
}

func TestACancelledStepRejectsWhatIsInFlightInsteadOfHanging(t *testing.T) {
	started := make(chan struct{})
	observed := make(chan error, 1)
	f := newAsyncFixture(t, func(o *script.Options) {
		o.LLM = textLLM(func(ctx context.Context, p string) (string, error) {
			close(started)
			<-ctx.Done()
			observed <- ctx.Err()
			return "", ctx.Err()
		})
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	out, err := f.stepCtx(t, ctx, "blocked")
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, outboxOf(out))
	select {
	case got := <-observed:
		assert.ErrorIs(t, got, context.Canceled, "the operation's ctx was cancelled with the step")
	case <-time.After(10 * time.Second):
		t.Fatal("the in-flight operation never observed the cancellation")
	}
}

// A step whose ctx ends returns only after the host operations it started
// have finished: one still running would reach the host (a checkpoint, a
// commit) after the caller ended the turn.
func TestACancelledStepWaitsForTheOperationsInFlight(t *testing.T) {
	var cancelSeen atomic.Bool
	started := make(chan struct{})
	observed := make(chan struct{})
	release := make(chan struct{})
	guardEntered := make(chan struct{}, 1)
	var finished atomic.Bool
	f := newAsyncFixture(t, func(o *script.Options) {
		o.WithTimeout = func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
			// the wait for the operations in flight derives its deadline from
			// a context with no cancel of its own (context.WithoutCancel); a VM
			// entry's hook deadline never does, so this is the wait, whatever
			// order the cancel and the operation's notice of it came in
			if ctx.Done() == nil {
				select {
				case guardEntered <- struct{}{}:
				default:
				}
			}
			return context.WithTimeout(ctx, d)
		}
		o.LLM = textLLM(func(ctx context.Context, p string) (string, error) {
			close(started)
			<-ctx.Done()
			cancelSeen.Store(true)
			close(observed)
			<-release
			finished.Store(true)
			return "", ctx.Err()
		})
	})
	ctx, cancel := context.WithCancel(context.Background())
	type res struct{ err error }
	result := make(chan res, 1)
	go func() {
		_, err := f.stepCtx(t, ctx, "blocked")
		result <- res{err}
	}()
	<-started
	cancel()
	<-observed
	select {
	case <-guardEntered: // the step is waiting on the operation
	case r := <-result:
		t.Fatalf("the step returned %v while its operation was still running", r.err)
	}
	close(release)
	r := <-result
	assert.ErrorIs(t, r.err, context.Canceled)
	assert.True(t, finished.Load(), "the operation finished before the step returned")
}

// The loop runner calls tools from its own goroutines; each tool's handler
// runs in the sandbox through the loop, with its own host operations, all at
// the same time.
func TestToolsCalledInParallelByTheRunnerRunConcurrently(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "done"}}
	type outcome struct {
		result string
		cost   int64
	}
	var mu sync.Mutex
	results := map[string]outcome{}
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		var wg sync.WaitGroup
		for i, tool := range req.Tools[:2] {
			wg.Add(1)
			go func(n int, tool script.Tool) {
				defer wg.Done()
				report := domain.NewToolCallRecorder(tool.Name)
				v, err := tool.Call(ctx, report, json.RawMessage(`{"n":`+string(rune('0'+n))+`}`))
				require.NoError(t, err)
				cost, _ := report.Cost()
				mu.Lock()
				results[tool.Name] = outcome{string(v), cost.Total}
				mu.Unlock()
			}(i+1, tool)
		}
		wg.Wait()
	}
	f := newAsyncFixture(t, func(o *script.Options) { o.Loop = loop; o.LLM = barrier(2) })
	out, err := f.stepCtx(t, context.Background(), "tooler")
	require.NoError(t, err)
	assert.Equal(t, 1, loop.calls)
	assert.JSONEq(t, `{"tool":"alpha","text":"ok:alpha"}`, results["alpha"].result)
	assert.JSONEq(t, `{"tool":"beta","text":"ok:beta"}`, results["beta"].result)
	assert.Equal(t, int64(1), results["alpha"].cost, "each tool's ctx.cost reached its own call")
	assert.Equal(t, int64(2), results["beta"].cost)
	for tool, want := range map[string]string{"alpha": "1", "beta": "2"} {
		v, ok, _ := f.kv.HashGet(context.Background(), domain.KVKey("s1", "tooler-1"), tool, t0)
		assert.True(t, ok, tool)
		assert.Equal(t, want, v)
	}
	require.Len(t, outboxOf(out), 1)
	assert.JSONEq(t, `{"text":"done"}`, string(outboxOf(out)[0].Payload))
}

// A tool handler that awaits a promise nothing settles holds its caller until
// the step ends; the runner's own ctx is the way out.
func TestAHangingToolHandlerIsBoundedByTheCallersContext(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "gave up"}}
	var toolErr error
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		_, toolErr = req.Tools[2].Call(ctx, domain.NewToolCallRecorder("call-1"), json.RawMessage(`{"n":1}`))
	}
	f := newAsyncFixture(t, func(o *script.Options) { o.Loop = loop })
	out, err := f.stepCtx(t, context.Background(), "tooler")
	require.NoError(t, err, "the step itself goes on")
	assert.ErrorIs(t, toolErr, context.DeadlineExceeded)
	assert.JSONEq(t, `{"text":"gave up"}`, string(outboxOf(out)[0].Payload))
}

func TestAClosedActivationRefusesToRun(t *testing.T) {
	f := newAsyncFixture(t, nil)
	turn, err := f.app.Receive(context.Background(), domain.Activation{Session: f.session(), Agent: f.agent("parallel"), Batch: []domain.Message{msg(1, domain.KindUserMsg, `{}`)}})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	require.True(t, out.Done)
	_, err = turn.Step(context.Background(), nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, script.ErrActivationClosed)
}

// An operation that reaches the runtime's Checkpoint or Drain after its drive
// ended (here: the step returned) is refused, whatever step the runtime is in
// by then: the gate watches the operation's own ctx, which ends with its drive.
func TestAnOperationOfAnEndedDriveCommitsAndDrainsNothing(t *testing.T) {
	var checkpoints, drains atomic.Int32
	fire := make(chan struct{})
	finished := make(chan struct{})
	var cpErr error
	var drained []domain.Message
	loop := &fakeLoop{result: script.LoopResult{Reply: "x"}}
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		go func() { // outlives the drive it began in
			defer close(finished)
			<-fire
			cpErr = req.Turn.Checkpoint(context.Background(), domain.Step{Recorded: json.RawMessage(`[{"role":"tool","late":true}]`)}, domain.CheckpointOpts{Call: true})
			drained = req.Turn.Drain(context.Background())
		}()
	}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	turn, err := f.app.Receive(context.Background(), domain.Activation{Session: f.session(), Agent: f.agent("thinker", domain.AgentRunning),
		Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"?"}`)}, StepNo: func() int { return 1 },
		Checkpoint: func(context.Context, domain.Step, ...domain.CheckpointOpts) error { checkpoints.Add(1); return nil },
		Drain: func(context.Context) []domain.Message {
			drains.Add(1)
			return []domain.Message{msg(9, domain.KindUserMsg, `{}`)}
		},
	})
	require.NoError(t, err)
	_, err = turn.Step(context.Background(), nil)
	require.NoError(t, err)
	close(fire)
	<-finished
	assert.True(t, domain.HasCode(cpErr, domain.CodeTurnFinal), "the late checkpoint is refused: %v", cpErr)
	assert.Empty(t, drained, "the late drain takes nothing")
	assert.Zero(t, checkpoints.Load(), "nothing reached the runtime's Checkpoint")
	assert.Zero(t, drains.Load(), "nothing reached the runtime's Drain")
}
