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

// pricedModule is a module whose method reports what it cost
// (module.CallInfo.Cost, the coding module's workspace operation on a
// provider that prices it), counting its calls.
type pricedModule struct {
	mu    sync.Mutex
	calls int
}

func (p *pricedModule) Call(_ context.Context, c script.ResourceCall) (json.RawMessage, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	if c.Cost != nil {
		c.Cost(domain.CostCall{Name: "meter.run", Cost: domain.Priced(700, domain.CostFromProvider, ""), DurationMS: 30})
	}
	return json.RawMessage(`{"ok":true}`), nil
}

func (p *pricedModule) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// pricedApp is an actor that calls the module inside a recorded call, inside
// one whose fn throws after it, and outside any.
const pricedApp = `import { actor, bundle } from '@arbor/sdk';

const counter = actor('counter', {
  state: { n: 0, seen: [] as string[] },
  async receive(ctx, batch) {
    for (const m of batch) {
      if (m.type !== 'user_msg') continue;
      switch ((m.body as { text: string }).text) {
        case 'priced': {
          const r = await ctx.call('op', () => ctx.use('meter').call('run', {}));
          ctx.emit('priced', { r });
          break;
        }
        case 'priced-throws': {
          try {
            await ctx.call('op', async () => {
              await ctx.use('meter').call('run', {});
              throw new Error('gave up');
            });
          } catch {}
          break;
        }
        case 'priced-bare': await ctx.use('meter').call('run', {}); break;
      }
    }
    ctx.emit('count', { n: batch.length });
  },
});

export default bundle({ app: 'actors', roots: [counter], session: { exposed: [counter] }, uses: { meter: {} } });
`

func pricedFixture(t *testing.T) (*actorFixture, *pricedModule) {
	t.Helper()
	pm := &pricedModule{}
	f := &actorFixture{}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(pricedApp), 0o644))
	sdk := buildtest.SDK(t)
	var err error
	f.loader, err = script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Resources: pm})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), f.loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err, "%v", res.Diagnostics)
	f.app, err = f.loader.LoadCode(context.Background(), domain.Code{App: "actors", Manifest: res.Manifest, Artifact: res.Bundle, SourceMap: res.SourceMap})
	require.NoError(t, err)
	return f, pm
}

func costNames(notes []domain.Note) []domain.CostCall {
	return domain.StepCallsOf(nil, notes)
}

// A module method's cost inside a recorded call rides with the call's
// record (the checkpoint that commits its result): the meter's tool
// counters and a cost record naming it, its duration kept; the step after
// carries none of it. The resumed turn reads the result back, never calls
// the method again, and so never reports it again.
func TestAModuleCostRidesWithTheRecordedCallAndIsNotChargedOnResume(t *testing.T) {
	f, pm := pricedFixture(t)
	m := say(7, "priced")
	var checkpoints []domain.Step
	out, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{m},
		Checkpoint: func(_ context.Context, s domain.Step, _ ...domain.CheckpointOpts) error {
			checkpoints = append(checkpoints, s)
			return nil
		}})
	require.NoError(t, err)
	require.Equal(t, 1, pm.count())
	require.Len(t, checkpoints, 1)
	cp := checkpoints[0]
	assert.Equal(t, int64(700), cp.Meter.Get(domain.CounterToolMicros), "the call's record carries its cost")
	assert.Equal(t, int64(700), cp.Meter.Get(domain.CounterCostMicros))
	assert.Equal(t, int64(1), cp.Meter.Get(domain.CounterToolCalls))
	calls := costNames(cp.Notes)
	require.Len(t, calls, 1)
	assert.Equal(t, domain.CostCall{Kind: domain.CostKindExt, Name: "meter.run", Cost: domain.Priced(700, domain.CostFromProvider, ""), DurationMS: 30}, calls[0])
	assert.Zero(t, out.Meter.Get(domain.CounterCostMicros), "the step after carries none of it")
	assert.Empty(t, costNames(out.Notes))

	// the node crashed after the record: the resumed turn returns it
	ledger := &sliceLedger{entries: []domain.ActorEntry{
		{Index: 1, Kind: domain.ActorReceived, Entry: "processed", Type: string(domain.KindUserMsg), Seq: 7, Body: m.Payload, At: t0, Epoch: 1, Step: 1},
		{Index: 2, Kind: domain.ActorRecorded, Entry: domain.EntryStep, Type: domain.EntryStep, Body: cp.Recorded, At: t0, Epoch: 1, Step: 1},
	}}
	row := f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`)
	row.Epoch = 2
	var again []domain.Step
	out, err = f.run(t, domain.Activation{Agent: row, Ledger: ledger,
		Checkpoint: func(_ context.Context, s domain.Step, _ ...domain.CheckpointOpts) error {
			again = append(again, s)
			return nil
		}})
	require.NoError(t, err)
	assert.Equal(t, 1, pm.count(), "the method was not called again")
	assert.Empty(t, again, "nothing recorded again")
	assert.Zero(t, out.Meter.Get(domain.CounterCostMicros), "and nothing charged again")
	require.Len(t, sendsOf(out, domain.ToOutside), 2)
	assert.Equal(t, "priced", sendsOf(out, domain.ToOutside)[0].Type)
	assert.JSONEq(t, `{"r":{"ok":true}}`, string(sendsOf(out, domain.ToOutside)[0].Body))
}

// Without the runtime's checkpoints the record rides with the step, its
// cost with it.
func TestAModuleCostWithoutCheckpointsIsTheSteps(t *testing.T) {
	f, _ := pricedFixture(t)
	out, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, "priced")}})
	require.NoError(t, err)
	assert.Equal(t, int64(700), out.Meter.Get(domain.CounterToolMicros))
	require.Len(t, costNames(out.Notes), 1)
	assert.Equal(t, "meter.run", costNames(out.Notes)[0].Name)
}

// A recorded call whose fn threw after the method ran recorded nothing:
// what the method cost is the step's (it ran), and a module call outside
// any recorded call is the step's too.
func TestAModuleCostOutsideARecordIsTheSteps(t *testing.T) {
	for _, text := range []string{"priced-throws", "priced-bare"} {
		t.Run(text, func(t *testing.T) {
			f, pm := pricedFixture(t)
			var checkpoints []domain.Step
			out, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, text)},
				Checkpoint: func(_ context.Context, s domain.Step, _ ...domain.CheckpointOpts) error {
					checkpoints = append(checkpoints, s)
					return nil
				}})
			require.NoError(t, err)
			require.Equal(t, 1, pm.count())
			assert.Empty(t, checkpoints, "nothing was recorded")
			assert.Equal(t, int64(700), out.Meter.Get(domain.CounterToolMicros), "the step carries it, once")
			require.Len(t, costNames(out.Notes), 1)
		})
	}
}
