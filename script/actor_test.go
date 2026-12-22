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

// actorsApp is plain actors (docs/2026-10-04-design-kernel.md §9): a counter that
// does what the user's text says, and a worker it spawns.
const actorsApp = `import { actor, bundle } from '@arbor/sdk';

const worker = actor('worker', {
  receive(ctx, batch) {
    for (const m of batch) if (m.type === 'boot') ctx.emit('reply', { text: 'dug ' + (m.body as { task: string }).task });
  },
});

const counter = actor('counter', {
  state: { n: 0, seen: [] as string[] },
  async receive(ctx, batch) {
    ctx.state.n += batch.length;
    for (const m of batch) {
      ctx.state.seen.push(m.type);
      if (m.type !== 'user_msg') continue;
      switch ((m.body as { text: string }).text) {
        case 'recap': {
          const text = await ctx.call('summarize', () => ctx.llm.text('summarize the evening'));
          ctx.emit('recap', { text });
          break;
        }
        case 'keyed': {
          // the key a module write or an outside call is idempotent on
          const first = await ctx.call('pay', (c) => c.idempotencyKey);
          const second = await ctx.call('pay', (c) => c.idempotencyKey);
          ctx.emit('keyed', { first, second });
          break;
        }
        case 'metered': {
          const found = await ctx.call('lookup', () => 'found', { meter: { api_calls: 1 } });
          ctx.emit('looked', { found });
          break;
        }
        case 'steps-meter': {
          const found = await ctx.call('lookup', () => ctx.llm.text('side effect'), { meter: { steps: 1 } });
          ctx.emit('looked', { found });
          break;
        }
        case 'stranger': ctx.send('nobody-1', 'hello', {}); break;
        case 'forge': ctx.send(ctx.self, 'undeliverable', {}); break;
        case 'whisper': ctx.emit('whisper', { text: 'psst' }, { for: 'p2' }); break;
        case 'label': ctx.setLabel('phase', 'counting'); break;
        case 'spawn': {
          const c = ctx.spawn(worker, { task: 'dig' }, { name: 'digger', wants: ['reply'] });
          ctx.subscribe(c.id, ['found']);
          ctx.send(c.id, 'more', { q: 1 });
          break;
        }
        case 'spawn-and-close': ctx.close(ctx.spawn(worker, { task: 'dig' }, { name: 'quick' })); break;
        case 'spawn-exposed': ctx.spawn(worker, { task: 'dig' }, { name: 'speaker', expose: true, wants: ['reply', 'found'] }); break;
        case 'close-by-name': ctx.close('digger'); ctx.close('digger'); break;
        case 'close-by-id': ctx.close('digger-1'); break;
        case 'close-done': ctx.close('old-1'); break;
        case 'close-stranger': ctx.close('nobody-1'); break;
        case 'watch-definition': ctx.subscribe({ definition: 'counter', descendants: true }, ['found']); break;
        case 'watch-forest': ctx.subscribe({ forest: true }); break;
        case 'watch-session': ctx.subscribe({ session: true }, ['participant_joined']); break;
        case 'later': ctx.send(ctx.self, 'tick', null, { in: '5m' }); break;
        case 'ledger': {
          const seen: string[] = [];
          for await (const e of ctx.ledger.back()) seen.push(e.index + ':' + e.kind + ':' + e.type);
          ctx.emit('ledger', { seen, head: await ctx.ledger.head() });
          break;
        }
      }
    }
    ctx.emit('count', { n: ctx.state.n });
  },
}).subagents(worker).labels({ phase: { type: 'string', mutable: true } });

export default bundle({ app: 'actors', roots: [counter], session: { exposed: [counter] } });
`

type actorFixture struct {
	loader *script.Loader
	app    *script.App
	llm    int
	mu     sync.Mutex
}

func newActorFixture(t *testing.T, mutate func(*script.Options)) *actorFixture {
	t.Helper()
	f := &actorFixture{}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(actorsApp), 0o644))
	sdk := buildtest.SDK(t)
	var err error
	opts := script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"),
		LLM: func(context.Context, script.LLMTextCall) (script.LLMTextResult, error) {
			f.mu.Lock()
			f.llm++
			f.mu.Unlock()
			return script.LLMTextResult{Text: "the party crossed the ice"}, nil
		}}
	if mutate != nil {
		mutate(&opts)
	}
	f.loader, err = script.NewLoader(opts)
	require.NoError(t, err)
	res, err := build.Build(context.Background(), f.loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err, "%v", res.Diagnostics)
	f.app, err = f.loader.LoadCode(context.Background(), domain.Code{App: "actors", Manifest: res.Manifest, Artifact: res.Bundle, SourceMap: res.SourceMap})
	require.NoError(t, err)
	return f
}

func (f *actorFixture) llmCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.llm
}

func actorSession() domain.Session {
	return domain.Session{ID: "s1", Definition: domain.Definition{App: "actors", Release: "1.0.0"}, Status: domain.SessionRunning}
}

func (f *actorFixture) counter(status domain.AgentStatus, state string) domain.Agent {
	return domain.Agent{ID: "counter-1", SessionID: "s1", DefinitionURN: "actors:counter:1", Status: status,
		Modules: f.app.Manifest.Agents["counter"].Modules, State: json.RawMessage(state), Epoch: 1}
}

func say(seq int64, text string) domain.Message {
	return msg(seq, domain.KindUserMsg, `{"text":"`+text+`"}`)
}

// run is one turn of one step (no checkpoints unless tc sets them).
func (f *actorFixture) run(t *testing.T, tc domain.Activation) (domain.Step, error) {
	t.Helper()
	if tc.Session.ID == "" {
		tc.Session = actorSession()
	}
	turn, err := f.app.Receive(context.Background(), tc)
	if err != nil {
		return domain.Step{}, err
	}
	return turn.Step(context.Background(), nil)
}

func sendsOf(out domain.Step, to domain.Address) []domain.Send {
	var res []domain.Send
	for _, s := range out.Send {
		if s.To == to {
			res = append(res, s)
		}
	}
	return res
}

func TestAnActorsManifestSaysWhatItIs(t *testing.T) {
	f := newActorFixture(t, nil)
	c := f.app.Manifest.Agents["counter"]
	assert.True(t, c.IsActor())
	assert.Empty(t, c.Instructions)
	assert.JSONEq(t, `{"n":0,"seen":[]}`, string(c.InitialState))
	assert.True(t, f.app.Manifest.Agents["worker"].IsActor())
}

// The first turn runs receive over the boot and commits running; the state
// receive leaves is what commits; an actor keeps no transcript.
func TestAnActorRunsReceiveAndCommitsItsState(t *testing.T) {
	f := newActorFixture(t, nil)
	out, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentInitializing, `{"n":0,"seen":[]}`),
		Batch: []domain.Message{msg(1, domain.KindBoot, `{}`)}})
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, out.Status)
	assert.True(t, out.Done)
	assert.JSONEq(t, `{"n":1,"seen":["boot"]}`, string(out.State))
	assert.JSONEq(t, `[]`, string(out.Recorded), "no loop, no transcript")
	outside := sendsOf(out, domain.ToOutside)
	require.Len(t, outside, 1)
	assert.Equal(t, "count", outside[0].Type)
	assert.JSONEq(t, `{"n":1}`, string(outside[0].Body))
}

// State lives in the committed row, not in a VM: another node (another
// loader, a fresh sandbox) claiming the actor picks up where the last
// commit left it.
func TestAnActorsStateSurvivesAClaimByAnotherNode(t *testing.T) {
	nodeA, nodeB := newActorFixture(t, nil), newActorFixture(t, nil)
	out, err := nodeA.run(t, domain.Activation{Agent: nodeA.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, "hi"), say(2, "again")}})
	require.NoError(t, err)
	committed := out.State

	row := nodeB.counter(domain.AgentRunning, string(committed))
	row.Epoch = 2 // node B's claim
	out, err = nodeB.run(t, domain.Activation{Agent: row, Batch: []domain.Message{say(3, "and again")}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"n":3,"seen":["user_msg","user_msg","user_msg"]}`, string(out.State))
}

// ctx.call records its result as a step of its own (a checkpoint that
// always commits). When the node crashes after that commit and before the
// next step's, the resumed turn runs receive again over the same batch
// (read back from the actor's ledger: the checkpoint consumed it) and the
// call returns the recorded result without running fn again.
func TestARecordedCallRunsOnceAndIsNotRerunOnResume(t *testing.T) {
	f := newActorFixture(t, nil)
	recap := say(7, "recap")
	var checkpoints []domain.Step
	var opts []domain.CheckpointOpts
	tc := domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{recap},
		Checkpoint: func(_ context.Context, s domain.Step, o ...domain.CheckpointOpts) error {
			checkpoints = append(checkpoints, s)
			opts = append(opts, o...)
			return nil
		}}
	_, err := f.run(t, tc) // its final step never commits: the node crashed
	require.NoError(t, err)
	require.Equal(t, 1, f.llmCalls())
	require.Len(t, checkpoints, 1)
	assert.Equal(t, []domain.CheckpointOpts{{Call: true}}, opts)
	assert.JSONEq(t, `[{"role":"call","name":"summarize","result":"the party crossed the ice"}]`, string(checkpoints[0].Recorded))
	assert.Empty(t, checkpoints[0].Send, "what the receive staged commits with its step, not with the call")

	// The resumed turn: the unfinished turn's one step (the call, which
	// consumed seq 7), the ledger holding the message it consumed, and
	// nothing new due.
	ledger := &sliceLedger{entries: []domain.ActorEntry{
		{Index: 1, Kind: domain.ActorReceived, Entry: "processed", Type: string(domain.KindUserMsg), Seq: 7, Body: recap.Payload, At: t0, Epoch: 1, Step: 1},
		{Index: 2, Kind: domain.ActorRecorded, Entry: domain.EntryStep, Type: domain.EntryStep, Body: checkpoints[0].Recorded, At: t0, Epoch: 1, Step: 1},
	}}
	row := f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`)
	row.Epoch = 2
	// (the unfinished turn is read from the ledger: domain.UnfinishedTurn)
	out, err := f.run(t, domain.Activation{Agent: row, Ledger: ledger})
	require.NoError(t, err)
	assert.Equal(t, 1, f.llmCalls(), "fn was not run again")
	assert.JSONEq(t, `{"n":1,"seen":["user_msg"]}`, string(out.State), "receive ran over the same batch")
	outside := sendsOf(out, domain.ToOutside)
	require.Len(t, outside, 2)
	assert.Equal(t, "recap", outside[0].Type)
	assert.JSONEq(t, `{"text":"the party crossed the ice"}`, string(outside[0].Body))
}

// ctx.call(name, fn) hands fn its key (the tool handler's
// ctx.idempotencyKey for an actor's recorded call): built on the host from
// the actor, the batch's first message and the call's name and occurrence,
// the same on a resumed turn over the same batch, another for the next
// call of the name; a module call inside it is idempotent on the key
// followed by its number.
func TestARecordedCallHandsItsFnItsKey(t *testing.T) {
	f := newActorFixture(t, nil)
	m := say(7, "keyed")
	out, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{m}})
	require.NoError(t, err)
	outside := sendsOf(out, domain.ToOutside)
	require.NotEmpty(t, outside)
	base := "turn:counter-1:" + m.ID + "/pay#"
	assert.JSONEq(t, `{"first":"`+base+`1","second":"`+base+`2"}`, string(outside[0].Body))
}

// A recorded call in flight at a crash (fn ran, its result's commit did not
// land) has no `interrupted` setting: the resumed turn runs fn again, with
// the same key as the first run, so what fn changes outside can be made
// idempotent on it. Its sibling above proves the other half: a result that
// was recorded is returned without running fn.
func TestARecordedCallInFlightAtACrashRunsAgainWithTheSameKey(t *testing.T) {
	f := newActorFixture(t, nil)
	crash := context.DeadlineExceeded // stands for the node dying at the commit
	var recorded []json.RawMessage
	failing := func(_ context.Context, s domain.Step, _ ...domain.CheckpointOpts) error {
		recorded = append(recorded, s.Recorded)
		return crash
	}
	mk := func(epoch int64, text string, cp func(context.Context, domain.Step, ...domain.CheckpointOpts) error) (domain.Step, error) {
		row := f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`)
		row.Epoch = epoch
		return f.run(t, domain.Activation{Agent: row, Batch: []domain.Message{say(7, text)}, Checkpoint: cp})
	}

	// fn performs an outside effect (the model call, counted) and the commit fails
	_, err := mk(1, "recap", failing)
	require.Error(t, err)
	require.Equal(t, 1, f.llmCalls(), "fn ran before the crash")
	_, err = mk(2, "recap", nil)
	require.NoError(t, err)
	assert.Equal(t, 2, f.llmCalls(), "nothing was recorded: the resumed turn ran fn again")

	// the key fn is handed is the same on the resumed turn
	recorded = nil
	_, err = mk(1, "keyed", failing)
	require.Error(t, err)
	require.Len(t, recorded, 1)
	var first []struct {
		Result string `json:"result"`
	}
	require.NoError(t, json.Unmarshal(recorded[0], &first))
	require.Len(t, first, 1)
	out, err := mk(2, "keyed", nil)
	require.NoError(t, err)
	outside := sendsOf(out, domain.ToOutside)
	require.NotEmpty(t, outside)
	var reply struct{ First string }
	require.NoError(t, json.Unmarshal(outside[0].Body, &reply))
	assert.Equal(t, first[0].Result, reply.First, "the same key on the run that crashed and the run that resumed")
	assert.Contains(t, reply.First, "/pay#1")
}

// A one-step actor that crashes before its commit committed nothing: the
// next claim hands it the same batch over the same state, and it does the
// same again (at-least-once).
func TestAOneStepActorThatCrashesBeforeItsCommitRunsAgainWithTheSameBatch(t *testing.T) {
	f := newActorFixture(t, nil)
	batch := []domain.Message{say(1, "hi"), say(2, "label")}
	first, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":5,"seen":[]}`), Batch: batch})
	require.NoError(t, err) // ... and the commit failed
	row := f.counter(domain.AgentRunning, `{"n":5,"seen":[]}`)
	row.Epoch = 2
	again, err := f.run(t, domain.Activation{Agent: row, Batch: batch})
	require.NoError(t, err)
	assert.JSONEq(t, string(first.State), string(again.State))
	assert.JSONEq(t, `{"n":7,"seen":["user_msg","user_msg"]}`, string(again.State))
	assert.Equal(t, first.Labels, again.Labels)
}

// A send to an address the actor does not hold is refused where it is
// made: the step fails with conflict.not_addressable.
func TestAnActorsSendToAnAddressItDoesNotHoldIsRefused(t *testing.T) {
	f := newActorFixture(t, func(o *script.Options) {
		o.Agents = agentRows{{ID: "counter-1", SessionID: "s1"}, {ID: "nobody-1", SessionID: "s1", ParentID: "someone-else"}}
	})
	_, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, "stranger")}})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "%v", err)
}

// The bounce (domain.KindUndeliverable) is the kernel's: an actor's send
// of it is refused where it is made (req.invalid); one that comes back to
// an actor is in its batch like any message, from the actor that did not
// take it.
func TestAnActorReceivesABounceAndCannotSendOne(t *testing.T) {
	f := newActorFixture(t, nil)
	_, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, "forge")}})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	bounce := domain.BounceOf(domain.Message{ID: "counter-1:1:1:0", SessionID: "s1", FromAgent: "counter-1", ToAgent: "digger-1", Kind: "more",
		Payload: json.RawMessage(`{"q":1}`)}, domain.Agent{ID: "digger-1", DefinitionURN: "actors:worker:1"}, domain.UndeliverableClosed, t0)
	bounce.Seq = 2
	out, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{bounce}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"n":1,"seen":["undeliverable"]}`, string(out.State))
}

func TestAnActorEmitsForOneMember(t *testing.T) {
	f := newActorFixture(t, nil)
	out, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, "whisper")}})
	require.NoError(t, err)
	outside := sendsOf(out, domain.ToOutside)
	require.Len(t, outside, 2)
	assert.Equal(t, "whisper", outside[0].Type)
	assert.Equal(t, domain.ForParticipant("p2"), outside[0].For)
	assert.Equal(t, domain.ForAll, outside[1].For, "count is for everyone")
}

func TestAnActorSetsALabel(t *testing.T) {
	f := newActorFixture(t, nil)
	out, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, "label")}})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"phase": "counting"}, out.Labels)
}

// A plain actor spawns: the child's row and boot go in one send, with the
// types it wants from the child's outbox; it holds the child's address at
// once (a send to it is accepted), and subscribes to it.
func TestAPlainActorSpawnsSubscribesAndSendsToItsChild(t *testing.T) {
	f := newActorFixture(t, func(o *script.Options) { o.Agents = agentRows{{ID: "counter-1", SessionID: "s1"}} })
	out, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, "spawn")}})
	require.NoError(t, err)
	spawns := domain.SentSpawns(out.Send)
	require.Len(t, spawns, 1)
	sp := spawns[0]
	assert.Equal(t, "actors:worker:1", sp.Spawn.Agent.DefinitionURN)
	assert.Equal(t, "digger", sp.Spawn.Agent.Name)
	assert.Equal(t, []string{"child_event", "child_report"}, sp.Spawn.Report, "a child's reply rides as its report; the kernel's notices always come")
	assert.JSONEq(t, `{"task":"dig"}`, string(sp.Body))
	child := string(sp.To)

	more := sendsOf(out, sp.To)
	require.Len(t, more, 2, "the spawn and the follow-up")
	assert.Equal(t, "more", more[1].Type)

	require.Len(t, out.Subscribe, 1)
	b := out.Subscribe[0]
	assert.Equal(t, domain.BindingSource{Kind: domain.BindActor, Actor: child}, b.Source)
	assert.Equal(t, []string{"found"}, b.Types)
	assert.Equal(t, domain.BindingTarget{Actor: "counter-1"}, b.Target)
	assert.Equal(t, domain.MadeByBehavior, b.Made)
	assert.True(t, b.StartNow)
	require.NoError(t, b.Validate())
}

// An exposed child (ctx.spawn's exposed) carries the http host module, so
// what it says is its own outbox's for the clients and its tokens stream:
// on its parent's surface (the parent's own http module), or an empty one
// when the parent has none. Without the option the child has none.
func TestAnActorSpawnsAnExposedChild(t *testing.T) {
	f := newActorFixture(t, func(o *script.Options) { o.Agents = agentRows{{ID: "counter-1", SessionID: "s1"}} })
	spawned := func(parent domain.Agent, text string) domain.Agent {
		out, err := f.run(t, domain.Activation{Agent: parent, Batch: []domain.Message{say(1, text)}})
		require.NoError(t, err)
		spawns := domain.SentSpawns(out.Send)
		require.Len(t, spawns, 1)
		return spawns[0].Spawn.Agent
	}
	bare := f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`)
	child := spawned(bare, "spawn-exposed")
	assert.True(t, domain.IsExposed(child), "the child is exposed")
	assert.JSONEq(t, `{}`, string(child.Modules[domain.ModuleHTTP]), "on no surface of the parent's: an empty one")
	out, err := f.run(t, domain.Activation{Agent: bare, Batch: []domain.Message{say(1, "spawn-exposed")}})
	require.NoError(t, err)
	assert.Equal(t, []string{"child_event", "reply", "found"}, domain.SentSpawns(out.Send)[0].Spawn.Report,
		"an exposed child's replies are outbox replies: wanting them is wanting reply, not its reports")
	assert.False(t, domain.IsExposed(spawned(bare, "spawn")), "a child is not exposed by default")

	gated := f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`)
	gated.Modules = map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{"path":"/create","audiences":["employee"]}`)}
	for k, v := range f.counter(domain.AgentRunning, `{}`).Modules {
		gated.Modules[k] = v
	}
	child = spawned(gated, "spawn-exposed")
	assert.JSONEq(t, `{"path":"/create","audiences":["employee"]}`, string(child.Modules[domain.ModuleHTTP]), "on its parent's surface")
}

// ctx.close closes a child of the actor and its subtree, the same path the
// agent's close tool takes (a terminate sent to the child, committed with
// the step): by its address or its name, a child spawned in this very step
// included, once however often it is asked. A child already closed is no
// error and sends nothing; an actor that is not its child is refused where
// the close is made.
func TestAnActorClosesItsChild(t *testing.T) {
	rows := agentRows{
		{ID: "counter-1", SessionID: "s1"},
		{ID: "digger-1", SessionID: "s1", ParentID: "counter-1", Name: "digger", Status: domain.AgentRunning},
		{ID: "old-1", SessionID: "s1", ParentID: "counter-1", Name: "old", Status: domain.AgentClosed},
		{ID: "nobody-1", SessionID: "s1", ParentID: "someone-else", Name: "nobody", Status: domain.AgentRunning},
	}
	f := newActorFixture(t, func(o *script.Options) { o.Agents = rows })
	run := func(text string) (domain.Step, error) {
		return f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, text)}})
	}
	terminates := func(out domain.Step) []domain.Send {
		var res []domain.Send
		for _, s := range out.Send {
			if s.Type == string(domain.KindTerminate) {
				res = append(res, s)
			}
		}
		return res
	}

	for _, text := range []string{"close-by-name", "close-by-id"} {
		out, err := run(text)
		require.NoError(t, err, text)
		assert.Equal(t, []domain.Send{domain.TerminateSend("digger-1")}, terminates(out), "%s: one terminate to the child", text)
	}

	out, err := run("spawn-and-close")
	require.NoError(t, err)
	spawns := domain.SentSpawns(out.Send)
	require.Len(t, spawns, 1)
	assert.Equal(t, []domain.Send{domain.TerminateSend(string(spawns[0].To))}, terminates(out), "a child spawned this step closes with it")

	out, err = run("close-done")
	require.NoError(t, err)
	assert.Empty(t, terminates(out), "a closed child is no error and sends nothing")

	_, err = run("close-stranger")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "%v", err)
	assert.Contains(t, err.Error(), "not a child of counter-1")
}

// ctx.subscribe names a definition, the forest or the session: sources the
// kernel binds only for a holder of @session (domain.CheckSubscribe), so
// the host refuses them at the call site for anyone else and makes the
// binding for the holder. A forest source leaves out the subscriber's own
// root.
func TestAnActorSubscribesToADefinitionTheForestOrTheSession(t *testing.T) {
	f := newActorFixture(t, nil)
	for _, verb := range []string{"watch-definition", "watch-forest", "watch-session"} {
		_, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, verb)}})
		require.Error(t, err, verb)
		assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "%s: %v", verb, err)
	}

	holder := f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`)
	holder.Granted = []domain.Address{domain.AddressSession}
	want := map[string]domain.Binding{
		"watch-definition": {Source: domain.BindingSource{Kind: domain.BindDefinition, Definition: "counter", Descendants: true}, Types: []string{"found"}},
		"watch-forest":     {Source: domain.BindingSource{Kind: domain.BindForest, Actor: "counter-1"}, Types: []string{}},
		"watch-session":    {Source: domain.BindingSource{Kind: domain.BindSession}, Types: []string{"participant_joined"}},
	}
	for verb, w := range want {
		out, err := f.run(t, domain.Activation{Agent: holder, Batch: []domain.Message{say(1, verb)}})
		require.NoError(t, err, verb)
		require.Len(t, out.Subscribe, 1, verb)
		b := out.Subscribe[0]
		assert.Equal(t, w.Source, b.Source, verb)
		assert.Equal(t, w.Types, b.Types, verb)
		assert.Equal(t, domain.BindingTarget{Actor: "counter-1"}, b.Target, verb)
		assert.Equal(t, domain.MadeByBehavior, b.Made, verb)
		require.NoError(t, domain.CheckSubscribe(holder, b, func(string) (*domain.Agent, error) { return nil, nil }), verb)
	}
}

func TestAnActorSendsItselfATimer(t *testing.T) {
	f := newActorFixture(t, nil)
	out, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, "later")}})
	require.NoError(t, err)
	self := sendsOf(out, "counter-1")
	require.Len(t, self, 1)
	assert.Equal(t, "tick", self[0].Type)
	assert.Equal(t, t0.Add(5*60e9), self[0].At)
}

func TestAnActorReadsItsOwnLedger(t *testing.T) {
	f := newActorFixture(t, nil)
	var es []domain.ActorEntry
	for i := int64(1); i <= 3; i++ {
		es = append(es, domain.ActorEntry{Index: i, Kind: domain.ActorReceived, Type: "user_msg", Body: json.RawMessage(`{}`), At: t0})
	}
	out, err := f.run(t, domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Ledger: &sliceLedger{entries: es}, Batch: []domain.Message{say(4, "ledger")}})
	require.NoError(t, err)
	outside := sendsOf(out, domain.ToOutside)
	require.Len(t, outside, 2)
	assert.JSONEq(t, `{"seen":["3:received:user_msg","2:received:user_msg","1:received:user_msg"],"head":3}`, string(outside[0].Body))
}

// A terminate reaching a running actor: closing first, then receive runs
// over the whole batch (the terminate in it) and the actor closes.
func TestATerminatedActorReceivesTheTerminateThenCloses(t *testing.T) {
	f := newActorFixture(t, nil)
	turn, err := f.app.Receive(context.Background(), domain.Activation{Session: actorSession(), Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`),
		Batch: []domain.Message{say(1, "hi"), msg(2, domain.KindTerminate, `{"reason":"terminated"}`)}})
	require.NoError(t, err)
	first, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, first.Status)
	assert.False(t, first.Done)
	second, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, second.Status)
	assert.True(t, second.Done)
	assert.JSONEq(t, `{"n":2,"seen":["user_msg","terminate"]}`, string(second.State))
}

// sliceLedger is a LedgerReader over a slice, oldest first.
type sliceLedger struct{ entries []domain.ActorEntry }

func (l *sliceLedger) Head(context.Context) (int64, error) {
	if len(l.entries) == 0 {
		return 0, nil
	}
	return l.entries[len(l.entries)-1].Index, nil
}

func (l *sliceLedger) From(_ context.Context, index int64) domain.LedgerIterator {
	var out []domain.ActorEntry
	for _, e := range l.entries {
		if e.Index >= index {
			out = append(out, e)
		}
	}
	return &sliceIter{es: out}
}

func (l *sliceLedger) Back(_ context.Context, from int64) domain.LedgerIterator {
	var out []domain.ActorEntry
	for i := len(l.entries) - 1; i >= 0; i-- {
		if from <= 0 || l.entries[i].Index <= from {
			out = append(out, l.entries[i])
		}
	}
	return &sliceIter{es: out}
}

type sliceIter struct{ es []domain.ActorEntry }

func (it *sliceIter) Next(context.Context) (domain.ActorEntry, bool, error) {
	if len(it.es) == 0 {
		return domain.ActorEntry{}, false, nil
	}
	e := it.es[0]
	it.es = it.es[1:]
	return e, true, nil
}

// ctx.call(name, fn, { meter }) declares what the call counts (docs/kernel-
// design.md §7): a cap whose refuse or stop threshold the meter has
// reached on one of those counters refuses the call before fn runs
// (conflict.cap_refused); otherwise the counts commit with the recorded
// result.
func TestARecordedCallDeclaresItsCounters(t *testing.T) {
	f := newActorFixture(t, nil)
	var checkpoints []domain.Step
	tc := domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, "metered")},
		Checkpoint: func(_ context.Context, s domain.Step, _ ...domain.CheckpointOpts) error {
			checkpoints = append(checkpoints, s)
			return nil
		}}
	_, err := f.run(t, tc)
	require.NoError(t, err)
	require.Len(t, checkpoints, 1)
	assert.Equal(t, domain.Meter{"api_calls": 1}, checkpoints[0].Meter, "the counts commit with the result")

	capped := f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`)
	capped.Caps = []domain.Cap{{Counter: "api_calls", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 3, Action: domain.CapRefuse}}}}
	capped.Meter = domain.Meter{"api_calls": 3}
	checkpoints = nil
	tc.Agent, tc.Meter = capped, domain.NewMeterView(capped, nil, domain.Session{})
	_, err = f.run(t, tc)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCapRefused), "refused before it ran: %v", err)
	assert.Empty(t, checkpoints, "nothing recorded")
}

// A recorded call may not declare a counter of the kernel's own
// (domain.KernelCounters: steps): the commit adds it itself, and a step's
// meter naming it is refused there (domain.CheckCommitShape). The host
// refuses it first, before fn runs, so the side effect of a call that
// could never be recorded does not happen: the handler's await throws
// req.invalid with the field meter.steps, and nothing is checkpointed.
func TestARecordedCallMayNotDeclareAKernelCounter(t *testing.T) {
	f := newActorFixture(t, nil)
	var checkpoints []domain.Step
	tc := domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(1, "steps-meter")},
		Checkpoint: func(_ context.Context, s domain.Step, _ ...domain.CheckpointOpts) error {
			checkpoints = append(checkpoints, s)
			return nil
		}}
	_, err := f.run(t, tc)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	e := domain.As(err)
	require.NotNil(t, e)
	require.NotEmpty(t, e.Details)
	assert.Equal(t, "meter.steps", e.Details[0].Field)
	assert.Contains(t, e.Reason, "steps")
	assert.Zero(t, f.llmCalls(), "refused before the call ran")
	assert.Empty(t, checkpoints, "nothing recorded")

	// without checkpoints (the entry rides with the step) it is the same
	tc.Checkpoint = nil
	_, err = f.run(t, tc)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Zero(t, f.llmCalls())
}

// An actor whose activation has no receive (a forged bundle's activate:
// the SDK's actor() refuses it at the build) is refused at the activation
// with domain.CodeNoReceive, naming the actor, next to the kind check; one
// with a receive that is not a function is the same.
func TestAnActorWithNoReceiveIsRefusedWithItsCode(t *testing.T) {
	const manifest = `{"app":"bare","roots":["probe"],"session":{"exposed":["probe"]},"agents":{"probe":{"kind":"actor","modules":{}}}}`
	for name, activation := range map[string]string{
		"none":         `{ kind: 'actor' }`,
		"not_function": `{ kind: 'actor', receive: 'nothing' }`,
	} {
		t.Run(name, func(t *testing.T) {
			loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id")})
			require.NoError(t, err)
			app, err := loader.Load(json.RawMessage(manifest), []byte(`var __arbor_app = { default: { manifest() { return {}; }, activate(name, host) { return `+activation+`; } } };`))
			require.NoError(t, err)
			_, err = app.Receive(context.Background(), domain.Activation{
				Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "bare", Release: "1.0.0"}, Status: domain.SessionRunning},
				Agent:   domain.Agent{ID: "probe-1", SessionID: "s1", DefinitionURN: "bare:probe:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`), Epoch: 1},
				Batch:   []domain.Message{say(1, "go")}})
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, domain.CodeNoReceive), "%v", err)
			assert.False(t, domain.IsRetryable(err))
			assert.Contains(t, err.Error(), `actor "probe" has no receive()`)
			require.Len(t, domain.As(err).Details, 1)
			assert.Equal(t, "agents.probe.receive", domain.As(err).Details[0].Field)
		})
	}
}
