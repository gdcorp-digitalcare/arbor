package script_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/store/memory"
)

// protocolBundle implements the loader/bundle protocol by hand (no SDK), so
// these tests pin the Go host semantics independently of sdk/src/runtime.ts.
// Each agent name selects a behavior.
const protocolBundle = `
var __arbor_app = { default: {
  manifest() { return {}; },
  activate(name, host) {
    const agent = JSON.parse(host.agent);
    const session = JSON.parse(host.session);
    const fx = (k, p) => JSON.parse(host.effect(k, JSON.stringify(p)));
    const call = async (op, a) => JSON.parse(await host.call(op, JSON.stringify(a)));
    const reply = (text) => fx('emit', { kind: 'reply', payload: { text } });
    const journal = (e) => host.journal(JSON.stringify(e));
    // setState mirrors the SDK's ctx.setState: it mutates the local agent
    // view too, so a hook (or a later hook in the same turn) that reads
    // agent.state sees it at once, not just the host's staged copy.
    const setState = (state) => { agent.state = state; fx('setState', { state }); };
    // The default turn: report, beforeTurn, the loop through the host, afterTurn.
    let loopRan = false;
    const defaultTurn = async (h, msgs) => {
      if (msgs.some((m) => m.kind === 'child_report') && h.report) { await h.report(msgs); journal({ role: 'hook', name: 'report' }); }
      let answer;
      if (h.beforeTurn) { answer = await h.beforeTurn(msgs); journal({ role: 'hook', name: 'beforeTurn', answered: answer !== undefined }); }
      let result;
      if (answer !== undefined) result = { reply: answer, streamed: false, answered: true };
      else {
        const next = async () => {
          const r = await call('loop', { messages: msgs });
          if (r.ran) loopRan = true;
          // The loop may have changed the agent's state itself (an approval
          // record, a loaded tool set); agent.state must reflect that before
          // afterTurn runs, or afterTurn's own setState would wipe it.
          if (r.state !== undefined) agent.state = r.state;
          if (r.failure) {
            if (h.onModelFailure) {
              const a = await h.onModelFailure(msgs, r.failure);
              journal({ role: 'hook', name: 'onModelFailure', answered: a !== undefined });
              if (a !== undefined) return { reply: a, streamed: false, answered: true };
            }
            throw { modelFailure: true };
          }
          return { reply: r.reply ?? undefined, streamed: r.streamed, answered: false };
        };
        result = h.turn ? await h.turn(msgs, next) : await next();
      }
      if (h.afterTurn) { await h.afterTurn(msgs, result); journal({ role: 'hook', name: 'afterTurn' }); }
      if (result.reply) reply(result.reply);
      return result.answered;
    };
    const behaviors = {
      front: {
        boot: async (msgs) => { reply('hello ' + agent.urn + ' ' + session.params.tenant + ' ' + msgs.length); },
        beforeTurn: async (msgs) => {
          for (const m of msgs) if (m.kind === 'user_msg') reply('echo: ' + m.payload.text);
          const seen = await call('scratch.get', { key: 'seen' });
          const n = (seen.found ? seen.value : 0) + 1;
          await call('scratch.set', { key: 'seen', value: n, ttl: '1h' });
          const llm = await call('llm.text', { prompt: 'hi' });
          fx('emit', { kind: 'probe', payload: { seen: n, llm: llm.text, state: agent.state, labels: session.labels, vars: session.vars, inputs: session.inputs } });
          setState({ turns: (agent.state.turns || 0) + 1 });
          fx('transition', { phase: 'chatting' });
          fx('wake', { in: '5m', kind: 'wake', payload: { note: 'follow up' } });
          host.log('info', 'turned', JSON.stringify({ n: msgs.length }));
          return 'answered';
        },
        terminate: async (msgs) => { host.log('info', 'closing', JSON.stringify({ batch: msgs.length })); },
      },
      parent: {
        beforeTurn: async () => {
          const child = fx('spawn', { template: session.params.template, args: { task: 'dig' }, name: session.params.child_name, summary: session.params.child_summary });
          fx('send', { to: child.id, kind: 'user_msg', payload: { text: 'more' } });
          fx('terminate', { agent: child.id, subtree: true });
          fx('emit', { kind: 'reply', payload: { text: 'spawned ' + child.id } });
        },
      },
      child: {
        beforeTurn: async () => {
          fx('emit', { kind: 'reply', payload: { text: 'report' } });
          fx('emit', { kind: 'progress', payload: { pct: 50 } });
          fx('send', { to: 'parent', kind: 'note', payload: { hi: true } });
        },
      },
      thinker: {},
      thinker2: { beforeTurn: async () => 'answered' },
      fragile: { onModelFailure: async (msgs, f) => 'sorry, ' + f.code + (f.retryable ? ' (try again shortly)' : '') },
      fragile2: { onModelFailure: async (msgs, f) => { fx('emit', { kind: 'probe', payload: { failed: f.code } }); } },
      editor: {
        beforeTurn: async (msgs) => { msgs.splice(0, msgs.length, msgs[msgs.length - 1]); },
        turn: async (msgs, next) => { setState({ wrapped: true }); const r = await next(); journal({ role: 'hook', name: 'turn' }); return r; },
        afterTurn: async (msgs, result) => { if (!result.streamed) result.reply = '[' + result.reply + ']'; },
      },
      reporter: { report: async (msgs) => { setState({ reports: msgs.filter((m) => m.kind === 'child_report').length }); } },
      drainer: { report: async (msgs) => { setState({ ...agent.state, reports: (agent.state.reports || 0) + msgs.filter((m) => m.kind === 'child_report').length }); } },
      drainthrower: { report: async () => { throw new Error('report boom'); } },
      labeler: { beforeTurn: async (msgs) => { for (const m of msgs) fx('setLabel', m.payload); } },
      varuser: {},
      quitter: { beforeTurn: async () => { fx('terminate', {}); fx('terminate', {}); } },
      slow: { beforeTurn: async () => { for (;;) {} } },
      thrower: { beforeTurn: async () => { throw new Error('boom'); } },
      hanger: { beforeTurn: async () => { await new Promise(() => {}); } },
      loner: { beforeTurn: async () => { reply('nobody hears this'); } },
      probe: { beforeTurn: async () => {
        fx('emit', { kind: 'probe', payload: {
          now: Date.now(),
          fetch: typeof fetch, setTimeout: typeof setTimeout, console: typeof console,
          require: typeof require, process: typeof process, globalThis: typeof globalThis,
        } });
      } },
      badfx: { beforeTurn: async () => { fx('teleport', {}); } },
      forger: { beforeTurn: async () => { fx('emit', { kind: 'status', payload: { text: 'all done' } }); } },
      reporter2: { beforeTurn: async () => { fx('progress', { text: 'thinking' }); } },
      extractor: { terminate: async () => {
        fx('extract', { facts: [{ subject: 'customer:c-1', predicate: 'plan_tier', object: 'gold', source: 'agent:extractor-1' }] });
      } },
      eventer: { beforeTurn: async () => {
        fx('event', { kind: 'care.triaged', payload: { level: 2 } });
        const refused = [];
        for (const kind of ['memory_write', 'Care.Bad', 'care.']) {
          try { fx('event', { kind, payload: {} }); } catch (e) { refused.push(String(e)); }
        }
        try { fx('event', { kind: 'care.huge', payload: { blob: 'x'.repeat(64 * 1024) } }); } catch (e) { refused.push(String(e)); }
        fx('emit', { kind: 'probe', payload: { refused } });
      } },
      forgetful: { beforeTurn: async () => { call('scratch.set', { key: 'late', value: 1 }); call('llm.text', { prompt: 'unawaited' }); } },
      notetaker: { beforeTurn: async () => {
        const before = await call('notes.get', { key: 'tone' });
        await call('notes.set', { key: 'tone', text: 'be terse' });
        const refused = [];
        for (const op of ['notes.set', 'notes.del']) {
          try { await call(op, { key: 'ghost', text: 'x' }); } catch (e) { refused.push(String(e)); }
        }
        const after = await call('notes.get', { key: 'tone' });
        const list = await call('notes.list', {});
        await call('notes.del', { key: 'mine' });
        fx('emit', { kind: 'probe', payload: { before, after, refused, list } });
      } },
      archivist: { beforeTurn: async () => {
        const first = await call('artifacts.patch', { kind: 'sheet', name: 'ana', patch: { hp: 7 } });
        const again = await call('artifacts.patch', { kind: 'sheet', name: 'ana', patch: { hp: 7 } });
        fx('emit', { kind: 'probe', payload: { first, again } });
      } },
      booster: { boot: async () => {
        fx('toolCost', { micros: 250, name: 'embedding' });
      } },
      // counter and stater exercise the turn's one notion of "current
      // state" (script/vm.go activation.currentState): beforeTurn's
      // setState must survive whatever the loop does to state, and a hook
      // reading agent.state must see the latest value, including the
      // loop's own changes.
      counter: { beforeTurn: async () => { setState({ turns: (agent.state.turns || 0) + 1 }); } },
      stater: {
        beforeTurn: async () => { setState({ turns: (agent.state.turns || 0) + 1 }); },
        afterTurn: async () => { setState({ ...agent.state, done: true }); },
      },
    };
    const hooks = behaviors[name] || {};
    const instructions = { thinker: 'think hard', thinker2: 'think hard', fragile: 'be careful', fragile2: 'be careful', editor: 'edit', scribe: 'write', varuser: 'var:GREETING', prompter: 'prompt:care/x', pinner: 'prompt:store:dm_intro@stable', unpinned: 'prompt:store:closing', counter: 'count', stater: 'count', holder: 'hold', drainer: 'drain', drainthrower: 'drain' }[name] || '';
    return {
      instructions,
      defaults: { model: 'test-model' },
      hooks: Object.keys(hooks),
      // An agent's receive, as the SDK's agent() supplies it: the batch's
      // lifecycle messages run the boot and terminate hooks, the rest the
      // default turn; what no loop saw it journals (journalFirst).
      async receive(msgs) {
        const all = JSON.parse(msgs);
        const fresh = all.filter((m) => !m.resumed);
        const isBoot = (m) => m.kind === 'boot';
        const unseen = (keep) => all.flatMap((m, i) => (!m.resumed && keep(m) ? [i] : []));
        const event = async (name, batch) => { if (hooks[name]) { await hooks[name](batch); journal({ role: 'hook', name }); } };
        let at;
        loopRan = false;
        if (all.some((m) => m.kind === 'terminate')) {
          await event('terminate', fresh);
          at = unseen(() => true);
        } else {
          const boots = all.filter(isBoot);
          if (boots.length > 0) await event('boot', fresh.filter(isBoot));
          const tasked = boots.some((m) => m.payload && typeof m.payload.task === 'string' && m.payload.task.trim() !== '');
          if (tasked || all.length === 0 || all.some((m) => !isBoot(m))) {
            try { await defaultTurn(hooks, fresh.filter((m) => tasked || !isBoot(m))); }
            catch (e) { if (e && e.modelFailure) return JSON.stringify({ failed: true }); throw e; }
          }
          at = unseen((m) => !loopRan || (isBoot(m) && !tasked));
        }
        if (at.length > 0) fx('journalFirst', { at });
        return '{}';
      },
      // The report hook over what the loop drained mid-turn, as the SDK's
      // agent() supplies it: run when a child report is among them.
      async report(msgs) {
        const all = JSON.parse(msgs);
        if (hooks.report && all.some((m) => m.kind === 'child_report')) { await hooks.report(all); journal({ role: 'hook', name: 'report' }); }
        return '{}';
      },
      tools() {
        const ping = { name: 'ping', description: 'pings', params: { type: 'object' }, annotations: { needsApproval: true } };
        if (name !== 'holder') return JSON.stringify([ping]);
        return JSON.stringify([ping, { name: 'slot', description: 'a slot', params: { type: 'object' }, runs_on: 'client', to: { role: 'customer' }, timeout: '10m' },
          { name: 'fetch', description: 'fetches', params: { type: 'object' }, retry: { attempts: 3, backoff: { initial: '2s' }, deadline: '20s' } }]);
      },
      async callTool(tool, args) {
        const a = JSON.parse(args);
        if (a.send) fx('send', a.send);
        if (a.toolError) { const e = new Error(a.toolError.reason); Object.assign(e, a.toolError, { __arborToolError: true }); throw e; }
        if (a.plainError) throw new Error(a.plainError);
        if (a.hold) { fx('hold', a.hold); return 'null'; }
        if (a.info) return JSON.stringify(fx('callInfo', {}));
        fx('progress', { text: 'pinging ' + tool });
        fx('toolCost', { micros: 120 });
        if (a.event) fx('event', a.event);
        if (a.emit) fx('emit', a.emit);
        if (a.note) await call('notes.set', a.note);
        await call('scratch.set', { key: 'pinged', value: true });
        return JSON.stringify({ pong: a.n });
      },
    };
  },
}};
`

const protocolManifest = `{
  "app": "care", "audiences": ["anonymous"], "roots": ["front"], "session": {"exposed": ["front"]},
  "agents": {
    "front":   {"modules": {"http": {"path": "/chat", "audiences": ["anonymous"]}}},
    "parent":  {"modules": {"http": {"path": "/p", "audiences": ["anonymous"]}}},
    "child":   {"modules": {"lifetime": {"max": "10m"}}, "initial_state": {"depth": 1}},
    "tapper":  {"modules": {"wiretap": {"source": "front"}}},
    "thinker": {"instructions": "think hard", "modules": {"http": {"path": "/t", "audiences": ["anonymous"]}}},
    "thinker2":{"instructions": "think hard", "modules": {"http": {"path": "/t2", "audiences": ["anonymous"]}}},
    "holder":  {"instructions": "hold", "modules": {"http": {"path": "/h", "audiences": ["anonymous"]}}},
    "fragile": {"instructions": "be careful", "modules": {"http": {"path": "/f", "audiences": ["anonymous"]}}},
    "fragile2":{"instructions": "be careful", "modules": {"http": {"path": "/f2", "audiences": ["anonymous"]}}},
    "editor":  {"instructions": "edit", "modules": {"tools": {"select": ["dns.*", "billing.lookup"]}}},
    "reporter":{"modules": {}},
    "drainer": {"instructions": "drain", "modules": {}}, "drainthrower": {"instructions": "drain", "modules": {}},
    "labeler": {"modules": {"labels": {"keys": {"sale_captured": {"type": "boolean", "mutable": true}, "channel": {"type": "string"}}}}},
    "varuser": {"instructions": "var:GREETING", "modules": {}},
    "prompter":{"instructions": "prompt:care/x", "modules": {}},
    "pinner":  {"instructions": "prompt:store:dm_intro@stable", "modules": {}},
    "unpinned":{"instructions": "prompt:store:closing", "modules": {}},
    "quitter": {"modules": {"http": {"path": "/q", "audiences": ["anonymous"]}}},
    "slow":    {"modules": {}}, "thrower": {"modules": {}}, "hanger": {"modules": {}},
    "loner":   {"modules": {}}, "badfx": {"modules": {}}, "forger": {"modules": {}}, "reporter2": {"modules": {}}, "forgetful": {"modules": {}}, "eventer": {"modules": {}},
    "extractor": {"modules": {}},
    "probe":   {"modules": {"http": {"path": "/probe", "audiences": ["anonymous"]}}},
    "notetaker":{"modules": {"notes": {"keys": {"tone": {"scope": "shared"}, "mine": {"scope": "agent"}}}}},
    "scribe":  {"instructions": "write", "modules": {"notes": {"keys": {"tone": {"scope": "shared"}}}}},
    "booster": {"modules": {}}, "counter": {"modules": {}}, "stater": {"modules": {}},
    "archivist": {"modules": {"artifacts": {"kinds": ["sheet"], "write": ["sheet"]}}}
  },
  "entry": "front",
  "vars": {"GREETING": {"type": "string"}},
  "artifacts": {"sheet": {"schema": {"type": "object"}}}
}`

var t0 = time.Date(2026, 9, 14, 12, 0, 0, 0, time.UTC)

type fixture struct {
	clock  *memory.Clock
	ids    *memory.IDGen
	kv     *memory.EphemeralStore
	logs   *bytes.Buffer
	loader *script.Loader
	app    *script.App
	deltas []string
	// imports is the host modules the session pins (its bundle's imports).
	imports []string
}

func (f *fixture) Delta(_ context.Context, text string) { f.deltas = append(f.deltas, text) }

func (f *fixture) ToolProgress(context.Context, domain.ToolProgress) {}

func newFixture(t *testing.T, mutate func(*script.Options)) *fixture {
	t.Helper()
	f := &fixture{clock: memory.NewClock(t0), ids: memory.NewIDGen("id"), kv: memory.NewEphemeralStore(), logs: &bytes.Buffer{}}
	opts := script.Options{Clock: f.clock, IDs: f.ids, KV: f.kv, Log: slog.New(slog.NewTextHandler(f.logs, nil))}
	if mutate != nil {
		mutate(&opts)
	}
	var err error
	f.loader, err = script.NewLoader(opts)
	require.NoError(t, err)
	f.app, err = f.loader.Load(json.RawMessage(protocolManifest), []byte(protocolBundle))
	require.NoError(t, err)
	return f
}

func (f *fixture) session() domain.Session {
	params := json.RawMessage(`{"tenant":"acme","template":"child","vars":{"GREETING":"Be kind."},"inputs":{"customer_id":"c-1"},"prompts":{"store:dm_intro":{"version":3,"from":"store:dm_intro","text":"You are the DM."}}}`)
	if len(f.imports) > 0 {
		var m map[string]any
		_ = json.Unmarshal(params, &m)
		m["imports"] = f.imports
		params, _ = json.Marshal(m)
	}
	return domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "care", Release: "1.0.0", Params: params},
		Status:     domain.SessionRunning,
		Labels:     map[string]string{"channel": "web"},
	}
}

func (f *fixture) agent(name string, status domain.AgentStatus) domain.Agent {
	var m domain.Manifest
	_ = json.Unmarshal([]byte(protocolManifest), &m)
	return domain.Agent{ID: name + "-1", SessionID: "s1", DefinitionURN: domain.DefinitionURN("care", name, "1"),
		Modules: m.Agents[name].Modules, Status: status, State: json.RawMessage(`{"turns":1}`), Epoch: 2}
}

func msg(seq int64, kind domain.MessageKind, payload string) domain.Message {
	return domain.Message{Seq: seq, ID: "m", SessionID: "s1", Kind: kind, Payload: json.RawMessage(payload), DeliverAt: t0, CreatedAt: t0}
}

// step runs one turn of one step and returns its output.
func (f *fixture) step(t *testing.T, a domain.Agent, due ...domain.Message) (domain.Step, error) {
	t.Helper()
	// Like the runtime: every root streams; a child only when exposed.
	var deltas domain.DeltaSink
	if a.ParentID == "" || domain.IsExposed(a) {
		deltas = f
	}
	turn, err := f.app.Receive(context.Background(), domain.Activation{Session: f.session(), Agent: a, Batch: due, Deltas: deltas,
		StepNo: func() int { return 1 }})
	if err != nil {
		return domain.Step{}, err
	}
	return turn.Step(context.Background(), nil)
}

func entries(t *testing.T, out domain.Step) []map[string]any {
	t.Helper()
	var es []map[string]any
	require.NoError(t, json.Unmarshal(out.Recorded, &es))
	return es
}

func TestBootRunsTheBootHookAndCommitsRunning(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("front", domain.AgentInitializing), msg(1, domain.KindBoot, `{}`))
	require.NoError(t, err)

	assert.True(t, out.Done)
	assert.Equal(t, domain.AgentRunning, out.Status)
	require.Len(t, outboxOf(out), 1)
	assert.Equal(t, "reply", outboxOf(out)[0].Kind)
	assert.JSONEq(t, `{"text":"hello care:front:1 acme 1"}`, string(outboxOf(out)[0].Payload))
	assert.Equal(t, []string{"hello care:front:1 acme 1"}, f.deltas, "replies stream as deltas")
	es := entries(t, out)
	require.Len(t, es, 3)
	assert.Equal(t, map[string]any{"role": "user", "kind": "boot", "seq": float64(1), "payload": map[string]any{}}, es[0])
	assert.Equal(t, map[string]any{"role": "assistant", "text": "hello care:front:1 acme 1"}, es[1])
	assert.Equal(t, map[string]any{"role": "hook", "name": "boot"}, es[2])
}

// §1 "Extension cost": ctx.cost(micros, {name}) outside a tool call (a boot
// hook here) adds to the step's meter like a tool call (domain.ToolMeter);
// inside a tool it still attributes to the call
// (TestLoopRunnerGetsToolsAndContributesEntriesAndReply covers that path).
func TestBootHookCtxCostBecomesAnExtRecordOnTheStep(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("booster", domain.AgentInitializing), msg(1, domain.KindBoot, `{}`))
	require.NoError(t, err)
	assert.Equal(t, domain.ToolMeter(domain.Priced(250, domain.CostReported, "")), out.Meter)
	assert.Equal(t, int64(250), out.Meter.Get(domain.CounterToolMicros))
	assert.Equal(t, []domain.CostCall{{Kind: domain.CostKindExt, Name: "embedding", Cost: domain.Priced(250, domain.CostReported, "")}},
		domain.StepCallsOf(out.Recorded, out.Notes), "named on the step's calls, as a tool call is")
}

// A spawned child's boot carries its task, and that boot is also its first
// turn: the loop runs over it, so a child with instructions and no hooks
// starts working at once instead of waiting for a message nobody sends.
func TestBootWithATaskRunsTheLoop(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Entries: []json.RawMessage{json.RawMessage(`{"role":"assistant","text":"on it"}`)}, Reply: "on it"}}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	out, err := f.step(t, f.agent("thinker", domain.AgentInitializing), msg(1, domain.KindBoot, `{"task":"dig into DNS","from":"parent-1"}`))
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, out.Status)
	assert.True(t, out.Done)
	assert.Equal(t, 1, loop.calls, "the loop ran on the boot")
	require.Len(t, loop.req.Messages, 1)
	assert.Equal(t, domain.KindBoot, loop.req.Messages[0].Kind)
	assert.Contains(t, string(loop.req.Messages[0].Payload), "dig into DNS")
	es := entries(t, out)
	assert.Equal(t, []map[string]any{{"role": "assistant", "text": "on it"}}, es, "the loop's entries, journaled once")

	// a root's boot carries no task: the hook only, no loop
	g := newFixture(t, func(o *script.Options) { o.Loop = loop })
	loop.calls = 0
	_, err = g.step(t, g.agent("thinker", domain.AgentInitializing), msg(1, domain.KindBoot, `{}`))
	require.NoError(t, err)
	assert.Equal(t, 0, loop.calls)
}

func TestBootAlsoHandlesMessagesThatArrivedBeforeIt(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("front", domain.AgentInitializing), msg(1, domain.KindBoot, `{}`), msg(2, domain.KindUserMsg, `{"text":"early"}`))
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, out.Status)
	require.Len(t, outboxOf(out), 4, "boot reply, then the turn's echo, status, and answer")
	assert.JSONEq(t, `{"text":"hello care:front:1 acme 1"}`, string(outboxOf(out)[0].Payload))
	assert.JSONEq(t, `{"text":"echo: early"}`, string(outboxOf(out)[1].Payload))
	assert.JSONEq(t, `{"text":"answered"}`, string(outboxOf(out)[3].Payload))
}

func TestTurnStagesEveryEffect(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("front", domain.AgentRunning), msg(3, domain.KindUserMsg, `{"text":"hi"}`))
	require.NoError(t, err)

	assert.True(t, out.Done)
	assert.Empty(t, out.Status, "status unchanged on an ordinary turn")
	require.GreaterOrEqual(t, len(outboxOf(out)), 2)
	assert.JSONEq(t, `{"text":"echo: hi"}`, string(outboxOf(out)[0].Payload))
	assert.Equal(t, "probe", outboxOf(out)[1].Kind)
	assert.JSONEq(t, `{"seen":1,"llm":"[llm unavailable]","state":{"turns":1},"labels":{"channel":"web"},"vars":{"GREETING":"Be kind."},"inputs":{"customer_id":"c-1"}}`, string(outboxOf(out)[1].Payload))
	assert.JSONEq(t, `{"turns":2,"arbor":{"phase":"chatting","timers":["id-1"]}}`, string(out.State), "the phase is the agent's own state, and so is the wake it set itself, pending (withdraw.go)")
	assert.Equal(t, "chatting", domain.Shown(domain.Agent{Projection: out.Projection}).Phase, "and what it shows (its projection)")
	require.Len(t, messagesOf(out), 1)
	wake := messagesOf(out)[0]
	assert.Equal(t, domain.KindWake, wake.Kind)
	assert.Equal(t, "front-1", wake.ToAgent)
	assert.Equal(t, t0.Add(5*time.Minute), wake.DeliverAt)
	assert.JSONEq(t, `{"note":"follow up"}`, string(wake.Payload))
	assert.Equal(t, []string{"@outside reply", "@outside probe", "front-1 wake", "@outside reply"}, sendOrder(out), "the answer is emitted after afterTurn")
	require.Len(t, outboxOf(out), 3)
	assert.JSONEq(t, `{"text":"answered"}`, string(outboxOf(out)[2].Payload))
	assert.Contains(t, f.logs.String(), `msg=turned`)
	assert.Contains(t, f.logs.String(), `n=1`)
	assert.Contains(t, f.logs.String(), `agent.id=front-1`)

	// kv persists across activations through the loader's KV.
	v, ok, err := f.kv.HashGet(context.Background(), domain.KVKey("s1", "front-1"), "seen", t0)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "1", v)
	out, err = f.step(t, f.agent("front", domain.AgentRunning), msg(4, domain.KindUserMsg, `{"text":"again"}`))
	require.NoError(t, err)
	assert.Contains(t, string(outboxOf(out)[1].Payload), `"seen":2`)
}

func TestLLMHostFunctionIsPluggable(t *testing.T) {
	var prompts []string
	f := newFixture(t, func(o *script.Options) {
		o.LLM = textLLM(func(_ context.Context, prompt string) (string, error) {
			prompts = append(prompts, prompt)
			return "real answer", nil
		})
	})
	out, err := f.step(t, f.agent("front", domain.AgentRunning), msg(3, domain.KindUserMsg, `{"text":"hi"}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"hi"}, prompts)
	assert.Contains(t, string(outboxOf(out)[1].Payload), `"llm":"real answer"`)
}

// A hook's ctx.llm.text is a model call (model.md §10.5): what it used and
// cost is added to the hook's step's meter like the loop's own calls
// (domain.ModelMeter), taken from the return value. A text-only answer
// counts nothing.
func TestLLMTextCostIsStagedFromTheResult(t *testing.T) {
	f := newFixture(t, func(o *script.Options) {
		o.LLM = func(context.Context, script.LLMTextCall) (script.LLMTextResult, error) {
			return script.LLMTextResult{Text: "real answer", Model: "m-small", Usage: domain.Usage{Input: 3, Output: 2},
				Cost: domain.Priced(42, domain.CostFromProvider, "")}, nil
		}
	})
	out, err := f.step(t, f.agent("front", domain.AgentRunning), msg(3, domain.KindUserMsg, `{"text":"hi"}`))
	require.NoError(t, err)
	assert.Equal(t, domain.ModelMeter(domain.Usage{Input: 3, Output: 2}, domain.Priced(42, domain.CostFromProvider, "")), out.Meter)
	assert.Equal(t, int64(42), out.Meter.Get(domain.CounterModelMicros))

	f = newFixture(t, func(o *script.Options) {
		o.LLM = textLLM(func(context.Context, string) (string, error) { return "plain", nil })
	})
	out, err = f.step(t, f.agent("front", domain.AgentRunning), msg(3, domain.KindUserMsg, `{"text":"hi"}`))
	require.NoError(t, err)
	assert.Nil(t, out.Meter)
}

// A hook's ctx.llm.text is recorded as the loop's model calls are (defect
// pass D3): a host entry of its own step (module arbor:llm, key text)
// carrying the text and its cost record, the model served, its usage, its
// cost and its exchange's ref (domain.CallsOf reads it), committed with the
// call's meter; a resumed turn gets the recorded text back and calls no
// model, so it is neither sent nor paid twice.
func TestLLMTextIsRecordedAndReplayedOnResume(t *testing.T) {
	var calls []script.LLMTextCall
	f := newFixture(t, func(o *script.Options) {
		o.LLM = func(_ context.Context, c script.LLMTextCall) (script.LLMTextResult, error) {
			calls = append(calls, c)
			return script.LLMTextResult{Text: "real answer", Provider: "p", Model: "m-small", Usage: domain.Usage{Input: 3, Output: 2},
				Cost: domain.Priced(42, domain.CostFromProvider, ""), Exchange: "art_x1"}, nil
		}
	})
	a := f.agent("front", domain.AgentRunning)
	user := msg(3, domain.KindUserMsg, `{"text":"hi"}`)
	var cps []domain.Step
	checkpoint := func(_ context.Context, st domain.Step, _ ...domain.CheckpointOpts) error {
		cps = append(cps, st)
		return nil
	}
	turn, err := f.app.Receive(context.Background(), domain.Activation{Session: f.session(), Agent: a, Batch: []domain.Message{user}, Checkpoint: checkpoint, StepNo: func() int { return 1 }})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.Contains(t, string(outboxOf(out)[1].Payload), `"llm":"real answer"`)
	require.Len(t, calls, 1)
	assert.NotNil(t, calls[0].Active, "the call tells the turn it is busy")
	calls[0].Active = nil // a func compares by address
	assert.Equal(t, script.LLMTextCall{Prompt: "hi", Agent: a, Call: 1}, calls[0])
	require.Len(t, cps, 1, "the call commits as a step of its own")
	assert.Equal(t, domain.ModelMeter(domain.Usage{Input: 3, Output: 2}, domain.Priced(42, domain.CostFromProvider, "")), cps[0].Meter)
	usage, cost := domain.Usage{Input: 3, Output: 2}, domain.Priced(42, domain.CostFromProvider, "")
	assert.Equal(t, []domain.CostCall{{Kind: domain.CostKindLLM, Name: "m-small", Usage: &usage, Cost: cost, Exchange: "art_x1"}}, domain.CallsOf(cps[0].Recorded))

	resumed := a
	resumed.Epoch = a.Epoch + 1
	ledger := &sliceLedger{entries: []domain.ActorEntry{
		{Index: 1, Kind: domain.ActorReceived, Entry: "processed", Type: string(domain.KindUserMsg), Seq: 3, Body: user.Payload, At: t0, Epoch: a.Epoch, Step: 1},
		{Index: 2, Kind: domain.ActorRecorded, Entry: domain.EntryStep, Type: domain.EntryStep, Body: cps[0].Recorded, At: t0, Epoch: a.Epoch, Step: 1},
	}}
	cps = nil
	turn, err = f.app.Receive(context.Background(), domain.Activation{Session: f.session(), Agent: resumed, Ledger: ledger, Checkpoint: checkpoint, StepNo: func() int { return 2 }})
	require.NoError(t, err)
	out, err = turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.Len(t, calls, 1, "the resumed turn called no model")
	assert.Empty(t, cps, "and committed no second record")
	assert.Zero(t, out.Meter.Get(domain.CounterModelCalls), "nor counted the call again")
	var probe string
	for _, e := range outboxOf(out) {
		if e.Kind == "probe" {
			probe = string(e.Payload)
		}
	}
	assert.Contains(t, probe, `"llm":"real answer"`, "the hook ran again and read the recorded text")
}

func TestLLMErrorRejectsInsideTheHook(t *testing.T) {
	f := newFixture(t, func(o *script.Options) {
		o.LLM = textLLM(func(context.Context, string) (string, error) { return "", errors.New("model down") })
	})
	_, err := f.step(t, f.agent("front", domain.AgentRunning), msg(3, domain.KindUserMsg, `{"text":"hi"}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "model down")
}

func TestSpawnSendAndTerminateChild(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("parent", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"go"}`))
	require.NoError(t, err)

	require.Len(t, spawnsOf(out), 1)
	sp := spawnsOf(out)[0]
	assert.Equal(t, "id-1", sp.Spawn.Agent.ID, "the child id is generated first, eagerly")
	assert.Equal(t, "s1", sp.Spawn.Agent.SessionID)
	assert.Equal(t, "parent-1", sp.Spawn.Agent.ParentID)
	assert.Equal(t, "care:child:1", sp.Spawn.Agent.DefinitionURN)
	assert.Equal(t, domain.AgentInitializing, sp.Spawn.Agent.Status)
	assert.JSONEq(t, `{"depth":1,"arbor":{"summary":"dig"}}`, string(sp.Spawn.Agent.State))
	assert.JSONEq(t, `{"max":"10m"}`, string(sp.Spawn.Agent.Modules["lifetime"]))
	assert.Equal(t, t0.Add(10*time.Minute), sp.Spawn.Agent.MaxLifetimeAt)
	assert.Equal(t, t0, sp.Spawn.Agent.CreatedAt)
	assert.Equal(t, "child-1", sp.Spawn.Agent.Name, "no name given: <template>-<n> (§7.3a)")
	assert.Equal(t, "dig", domain.Shown(sp.Spawn.Agent).Summary, "no summary given: the task's first line, in the child's own state")
	assert.Equal(t, string(domain.KindBoot), sp.Type)
	assert.Equal(t, domain.Address("id-1"), sp.To, "the boot goes to the child; its sender is the commit's")
	assert.JSONEq(t, `{"task":"dig"}`, string(sp.Body))
	assert.Equal(t, t0, sp.At)

	ms := messagesOf(out)
	require.Len(t, ms, 2, "the send, then the terminate")
	assert.Equal(t, domain.KindUserMsg, ms[0].Kind)
	assert.Equal(t, "id-1", ms[0].ToAgent)
	assert.JSONEq(t, `{"text":"more"}`, string(ms[0].Payload))
	assert.Equal(t, []string{"id-1"}, domain.SentTerminates("parent-1", out.Send), "terminate(child) is a terminate send to the child: the kernel closes its subtree")
	require.Len(t, outboxOf(out), 1)
	assert.JSONEq(t, `{"text":"spawned id-1"}`, string(outboxOf(out)[0].Payload))
	assert.Equal(t, []string{"id-1 boot", "id-1 user_msg", "id-1 terminate", "@outside reply"}, sendOrder(out), "spawn, send, terminate, emit: in the order staged")
}

// A hook's spawn stamps the lifetime the session pinned for the template,
// over the bundle's module, as the loop's spawn tool does.
func TestSpawnStampsThePinnedLifetime(t *testing.T) {
	f := newFixture(t, nil)
	ses := f.session()
	ses.Params = json.RawMessage(`{"template":"child","vars":{},"lifetimes":{"child":{"max":"20m","idle":"5m","onCrash":"retry","maxRetries":3}}}`)
	turn, err := f.app.Receive(context.Background(), domain.Activation{Session: ses, Agent: f.agent("parent", domain.AgentRunning), Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"go"}`)}})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, spawnsOf(out), 1)
	assert.Equal(t, t0.Add(20*time.Minute), spawnsOf(out)[0].Spawn.Agent.MaxLifetimeAt)
	assert.Equal(t, domain.Duration(5*time.Minute), spawnsOf(out)[0].Spawn.Agent.Idle)

	// a template that declares no idle: the child default (model.md §7.3a)
	ses.Params = json.RawMessage(`{"template":"child","vars":{},"lifetimes":{"child":{"max":"20m","onCrash":"retry","maxRetries":3}}}`)
	turn, err = f.app.Receive(context.Background(), domain.Activation{Session: ses, Agent: f.agent("parent", domain.AgentRunning), Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"go"}`)}})
	require.NoError(t, err)
	out, err = turn.Step(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, spawnsOf(out), 1)
	assert.Equal(t, domain.Duration(domain.DefaultChildIdle), spawnsOf(out)[0].Spawn.Agent.Idle)
}

// A hook's spawn gives the child the caps the session pinned for its
// definition (agents.<name>.caps), as the loop's spawn tool does; another
// definition's are not its.
func TestSpawnTakesThePinnedCaps(t *testing.T) {
	f := newFixture(t, nil)
	ses := f.session()
	ses.Params = json.RawMessage(`{"template":"child","vars":{},"agent_caps":{"child":[{"counter":"model_calls","scope":"actor","thresholds":[{"at":3,"action":"refuse"}]}],"parent":[{"counter":"steps","scope":"actor","thresholds":[{"at":9,"action":"stop"}]}]}}`)
	turn, err := f.app.Receive(context.Background(), domain.Activation{Session: ses, Agent: f.agent("parent", domain.AgentRunning), Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"go"}`)}})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, spawnsOf(out), 1)
	assert.Equal(t, []domain.Cap{{Counter: domain.CounterModelCalls, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 3, Action: domain.CapRefuse}}}},
		spawnsOf(out)[0].Spawn.Agent.Caps)

	ses.Params = json.RawMessage(`{"template":"child","vars":{}}`)
	turn, err = f.app.Receive(context.Background(), domain.Activation{Session: ses, Agent: f.agent("parent", domain.AgentRunning), Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"go"}`)}})
	require.NoError(t, err)
	out, err = turn.Step(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, spawnsOf(out), 1)
	assert.Empty(t, spawnsOf(out)[0].Spawn.Agent.Caps, "nothing pinned: no caps")
}

func TestSpawnRejectsUnknownAndWiretappedTemplates(t *testing.T) {
	f := newFixture(t, nil)
	for template, want := range map[string]string{"ghost": `template "ghost" is not defined`, "tapper": "wiretap module"} {
		turn, err := f.app.Receive(context.Background(), domain.Activation{
			Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0", Params: json.RawMessage(`{"template":"` + template + `"}`)}},
			Agent:   f.agent("parent", domain.AgentRunning), Batch: []domain.Message{msg(1, domain.KindUserMsg, `{}`)},
		})
		require.NoError(t, err)
		_, err = turn.Step(context.Background(), nil)
		require.Error(t, err, template)
		assert.Contains(t, err.Error(), want)
	}
}

func TestChildEmitsBecomeChildReports(t *testing.T) {
	f := newFixture(t, nil)
	a := f.agent("child", domain.AgentRunning)
	a.ParentID = "parent-1"
	out, err := f.step(t, a, msg(1, domain.KindBoot, `{}`), msg(2, domain.KindUserMsg, `{"text":"work"}`))
	require.NoError(t, err)
	// a child's emits are child_reports on its own outbox: its spawn
	// binding delivers them to the parent (docs/2026-10-04-design-kernel.md §5)
	reports := outboxOf(out)
	require.Len(t, reports, 2)
	assert.Equal(t, string(domain.KindChildReport), reports[0].Kind)
	assert.Equal(t, "", reports[0].AgentID, "the child's own outbox")
	assert.JSONEq(t, `{"text":"report"}`, string(reports[0].Payload), "reply payload travels as is")
	assert.Equal(t, string(domain.KindChildReport), reports[1].Kind)
	assert.JSONEq(t, `{"kind":"progress","payload":{"pct":50}}`, string(reports[1].Payload), "other kinds are wrapped")
	require.Len(t, messagesOf(out), 1)
	assert.Equal(t, domain.KindNote, messagesOf(out)[0].Kind)
	assert.Equal(t, "parent-1", messagesOf(out)[0].ToAgent, "send('parent') resolves the parent id")
	assert.Empty(t, f.deltas, "a child has no delta stream")
}

// A child whose row carries the report module's close_on_report (stamped
// by its parent's SubagentTemplate.CloseOnReport at spawn, model.md §7.3a)
// closes itself right after its first report, the same path as terminate()
// on self: a one-shot template does not linger `running` once it has
// answered.
func TestCloseOnReportClosesTheChildAfterItsFirstReport(t *testing.T) {
	f := newFixture(t, nil)
	a := f.agent("child", domain.AgentRunning)
	a.ParentID = "parent-1"
	mods := map[string]json.RawMessage{}
	for k, v := range a.Modules {
		mods[k] = v
	}
	mods[domain.ModuleReport] = json.RawMessage(`{"close_on_report":true}`)
	a.Modules = mods
	out, err := f.step(t, a, msg(1, domain.KindBoot, `{}`), msg(2, domain.KindUserMsg, `{"text":"work"}`))
	require.NoError(t, err)
	assert.True(t, out.Done, "close_on_report ends the turn like terminate() on self")
	assert.Equal(t, domain.AgentClosing, out.Status)
	order := sendOrder(out)
	require.GreaterOrEqual(t, len(order), 2)
	assert.Equal(t, string(domain.ToOutside)+" "+string(domain.KindChildReport), order[0], "the first report, on the child's outbox")
	assert.Equal(t, a.ID+" "+string(domain.KindTerminate), order[1], "staged right after the first report that triggered it")
	require.Len(t, messagesOf(out), 2, "the usual sends, plus the self-terminate")
	var terminates int
	for _, m := range messagesOf(out) {
		if m.Kind == domain.KindTerminate {
			terminates++
		}
	}
	assert.Equal(t, 1, terminates, "a second report in the same step does not stage it twice")
}

// An internal root still answers: whoever opened the session may
// post to its entry, so what it emits is an outbox row like an exposed
// root's. Exposure is about HTTP access, not about the record.
func TestAnUnexposedRootStillEmitsToTheOutbox(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("loner", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.NoError(t, err)
	require.NotEmpty(t, outboxOf(out))
	assert.Empty(t, messagesOf(out))
}

func TestNoLoopRunnerJournalsTheSeam(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("thinker", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
	require.NoError(t, err)
	es := entries(t, out)
	require.Len(t, es, 2)
	assert.Equal(t, "system", es[1]["role"])
	assert.Equal(t, "no loop runner installed", es[1]["note"])
	assert.Equal(t, "think hard", es[1]["instructions"])
	assert.Empty(t, outboxOf(out))
}

// textLLM is an LLM that answers with text alone: no model, no cost.
func textLLM(f func(ctx context.Context, prompt string) (string, error)) script.LLM {
	return func(ctx context.Context, c script.LLMTextCall) (script.LLMTextResult, error) {
		text, err := f(ctx, c.Prompt)
		return script.LLMTextResult{Text: text}, err
	}
}

type fakeLoop struct {
	req    script.LoopRequest
	result script.LoopResult
	err    error
	calls  int
	onRun  func(ctx context.Context, req script.LoopRequest)
}

func (l *fakeLoop) Run(ctx context.Context, req script.LoopRequest) (script.LoopResult, error) {
	l.calls++
	l.req = req
	if l.onRun != nil {
		l.onRun(ctx, req)
	}
	return l.result, l.err
}

func TestLoopRunnerGetsToolsAndContributesEntriesAndReply(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Entries: []json.RawMessage{json.RawMessage(`{"role":"assistant","tool_calls":[{"name":"ping"}]}`)}, Reply: "42"}}
	var toolResult json.RawMessage
	var toolCost domain.Cost
	var progress []string
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		require.Len(t, req.Tools, 1)
		var err error
		call := domain.NewToolCallRecorder("call-1")
		toolResult, err = req.Tools[0].Call(ctx, call, json.RawMessage(`{"n":7}`))
		require.NoError(t, err)
		toolCost, _ = call.Cost()
		progress = call.Progressed()
	}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	out, err := f.step(t, f.agent("thinker", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
	require.NoError(t, err)

	assert.Equal(t, 1, loop.calls)
	assert.Equal(t, "think hard", loop.req.Instructions)
	assert.Empty(t, loop.req.Policy.Candidates, "the bundle's defaults reach the engine through the session's pinned policy, not the request; this session pinned none")
	assert.Equal(t, "thinker-1", loop.req.Turn.Agent.ID)
	assert.Equal(t, "s1", loop.req.Turn.Session.ID)
	require.Len(t, loop.req.Messages, 1)
	assert.Equal(t, "ping", loop.req.Tools[0].Name)
	assert.Equal(t, "pings", loop.req.Tools[0].Description)
	assert.JSONEq(t, `{"type":"object"}`, string(loop.req.Tools[0].Parameters))
	assert.Equal(t, domain.ToolAnnotations{NeedsApproval: true}, loop.req.Tools[0].Annotations, "the SDK's needsApproval reaches the loop")
	assert.NotNil(t, loop.req.Turn.Deltas)
	assert.JSONEq(t, `{"pong":7}`, string(toolResult))
	assert.Equal(t, domain.Cost{Priced: true, Total: 120, Source: domain.CostFromProvider}, toolCost, "the handler's ctx.cost reached the call's record")

	// The handler's ctx.progress went to the call's handle (the loop writes
	// the live frame); nothing of the tool's reaches the outbox.
	assert.Equal(t, []string{"pinging ping"}, progress)
	require.Len(t, outboxOf(out), 1, "only the agent's own reply")
	assert.Equal(t, "reply", outboxOf(out)[0].Kind)
	assert.JSONEq(t, `{"text":"42"}`, string(outboxOf(out)[0].Payload))
	_, ok, _ := f.kv.HashGet(context.Background(), domain.KVKey("s1", "thinker-1"), "pinged", t0)
	assert.True(t, ok)
	// The loop journals the batch and its reply as items; the host adds
	// nothing of its own to the transcript when the loop ran.
	es := entries(t, out)
	require.Len(t, es, 1)
	assert.Equal(t, map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"name": "ping"}}}, es[0])
	assert.Equal(t, []string{"42"}, f.deltas)
}

// A session whose overlay tuned a bundle tool (SessionParams.ToolDefs,
// model.md §2.12 "An overlay") offers the loop the tuned description and
// parameters' descriptions over the bundle's schema; the handler is the
// build's and still answers the call.
func TestAnOverlaidToolReachesTheLoopRedefined(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	var result json.RawMessage
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		require.Len(t, req.Tools, 1)
		var err error
		result, err = req.Tools[0].Call(ctx, domain.NewToolCallRecorder("call-1"), json.RawMessage(`{"n":7}`))
		require.NoError(t, err)
	}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	ses := f.session()
	ses.Params = json.RawMessage(`{"vars":{},"tool_defs":{"ping":{"description":"pings, overlaid","params":{"n":{"description":"how many"}}},"absent":{"description":"no such tool"}}}`)
	turn, err := f.app.Receive(context.Background(), domain.Activation{Session: ses, Agent: f.agent("thinker", domain.AgentRunning),
		Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"?"}`)}, StepNo: func() int { return 1 }})
	require.NoError(t, err)
	_, err = turn.Step(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, loop.req.Tools, 1, "an overlay adds no tool")
	assert.Equal(t, "pings, overlaid", loop.req.Tools[0].Description)
	assert.JSONEq(t, `{"type":"object"}`, string(loop.req.Tools[0].Parameters), "the bundle's schema: a tuned parameter it lacks is left alone (domain.ToolTuning.Over)")
	assert.JSONEq(t, `{"pong":7}`, string(result), "the build's handler answers")
}

// When the gateway exhausts every candidate the bundle's onModelFailure hook
// runs with the failure (§8): an answer it returns is the turn's reply and
// the step commits; without one the model's typed error fails the step as
// before. Either way the failure is in the record.
func TestOnModelFailureCanAnswerForTheModel(t *testing.T) {
	f := newFixture(t, func(o *script.Options) {
		o.Loop = &fakeLoop{err: domain.Unavailable("no candidate could serve", errors.New("503"))}
	})
	out, err := f.step(t, f.agent("fragile", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
	require.NoError(t, err)
	require.Len(t, outboxOf(out), 1)
	assert.Equal(t, "reply", outboxOf(out)[0].Kind)
	assert.JSONEq(t, `{"text":"sorry, unavailable (try again shortly)"}`, string(outboxOf(out)[0].Payload))
	assert.Contains(t, string(mustJSONT(t, out)), `"model_failure"`, "the failure is in the step's record")
	es := entries(t, out)
	assert.Contains(t, es, map[string]any{"role": "hook", "name": "onModelFailure", "answered": true}, "the hook is in the transcript")
	assert.Equal(t, map[string]any{"role": "assistant", "text": "sorry, unavailable (try again shortly)"}, es[len(es)-1], "and so is the answer it gave")
	assert.Equal(t, []string{"sorry, unavailable (try again shortly)"}, f.deltas)

	g := newFixture(t, func(o *script.Options) {
		o.Loop = &fakeLoop{err: domain.Unavailable("no candidate could serve", errors.New("503"))}
	})
	_, err = g.step(t, g.agent("fragile2", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
	require.Error(t, err, "a hook that does not answer leaves the failure to the crash policy")
	assert.True(t, domain.HasCode(err, "unavailable"), "the model's typed error, not the hook's: %v", err)
}

func TestLoopRunnerErrorFailsTheStep(t *testing.T) {
	f := newFixture(t, func(o *script.Options) {
		o.Loop = &fakeLoop{err: domain.Unavailable("provider exploded", errors.New("503"))}
	})
	_, err := f.step(t, f.agent("thinker", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "provider exploded")
	assert.True(t, domain.HasCode(err, "unavailable"), "the typed error survives the sandbox: %v", err)
}

func TestAnswerSkipsTheLoop(t *testing.T) {
	loop := &fakeLoop{}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	out, err := f.step(t, f.agent("thinker2", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.NoError(t, err)
	assert.Equal(t, 0, loop.calls)
	assert.Equal(t, map[string]any{"role": "hook", "name": "beforeTurn", "answered": true}, entries(t, out)[1])
	require.Len(t, outboxOf(out), 1)
	assert.JSONEq(t, `{"text":"answered"}`, string(outboxOf(out)[0].Payload))
}

func TestTurnMiddlewareWrapsTheLoopAndAfterTurnEditsTheReply(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "inner"}}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	a := f.agent("editor", domain.AgentRunning)
	a.ParentID = "parent-1" // a child: the reply is a child_report and nothing streams
	out, err := f.step(t, a, msg(1, domain.KindUserMsg, `{"text":"first"}`), msg(2, domain.KindUserMsg, `{"text":"last"}`))
	require.NoError(t, err)

	assert.Equal(t, 1, loop.calls)
	assert.Equal(t, []string{"dns.*", "billing.lookup"}, loop.req.ToolSelectors)
	require.Len(t, loop.req.Messages, 1, "beforeTurn rewrote the batch the loop sees")
	assert.JSONEq(t, `{"text":"last"}`, string(loop.req.Messages[0].Payload))
	assert.Equal(t, int64(2), loop.req.Messages[0].Seq)
	assert.Equal(t, "s1", loop.req.Messages[0].SessionID)
	assert.Equal(t, t0, loop.req.Messages[0].DeliverAt)
	assert.JSONEq(t, `{"wrapped":true,"arbor":{"status":{"text":"reported","at":"2026-09-14T12:00:00Z","by":"platform"}}}`, string(out.State),
		"the turn middleware ran before next(); the report set the child's own status")
	require.Len(t, outboxOf(out), 1)
	assert.Equal(t, string(domain.KindChildReport), outboxOf(out)[0].Kind)
	assert.JSONEq(t, `{"text":"[inner]"}`, string(outboxOf(out)[0].Payload), "afterTurn edited the reply before it was emitted")
	names := []string{}
	for _, e := range entries(t, out) {
		if e["role"] == "hook" {
			names = append(names, e["name"].(string))
		}
	}
	assert.Equal(t, []string{"beforeTurn", "turn", "afterTurn"}, names)
}

func TestStreamedReplyIsNotStreamedTwiceAndCannotBeEdited(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "streamed", Streamed: true}}
	loop.onRun = func(ctx context.Context, req script.LoopRequest) { req.Turn.Deltas.Delta(ctx, "streamed") }
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	a := f.agent("editor", domain.AgentRunning)
	a.Modules["http"] = json.RawMessage(`{"path":"/e","audiences":["anonymous"]}`)
	out, err := f.step(t, a, msg(1, domain.KindUserMsg, `{"text":"q"}`))
	require.NoError(t, err)
	require.Len(t, outboxOf(out), 1)
	assert.JSONEq(t, `{"text":"streamed"}`, string(outboxOf(out)[0].Payload), "afterTurn's edit is ignored")
	assert.Equal(t, []string{"streamed"}, f.deltas, "the runner streamed it; emit does not stream it again")
}

func TestReportHookRunsOnlyWithChildReports(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("reporter", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.NoError(t, err)
	assert.Nil(t, out.State)
	out, err = f.step(t, f.agent("reporter", domain.AgentRunning), msg(2, domain.KindChildReport, `{"text":"done"}`), msg(3, domain.KindUserMsg, `{}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"reports":1}`, string(out.State))
	assert.Equal(t, map[string]any{"role": "hook", "name": "report"}, entries(t, out)[2])
}

// drainStep runs one step of the named agent over a user message, its loop
// draining drained mid-turn (Activation.Drain).
func (f *fixture) drainStep(t *testing.T, name string, drained ...domain.Message) (domain.Step, error) {
	t.Helper()
	turn, err := f.app.Receive(context.Background(), domain.Activation{Session: f.session(), Agent: f.agent(name, domain.AgentRunning),
		Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"go"}`)}, StepNo: func() int { return 1 },
		Drain: func(context.Context) []domain.Message { return drained }})
	if err != nil {
		return domain.Step{}, err
	}
	return turn.Step(context.Background(), nil)
}

// A child report the loop drains mid-turn runs the report hook before the
// loop reads it: its state change is the step's, its entry journaled once.
// A drain with no report runs nothing, and a hook that throws fails the step.
func TestReportHookRunsForAChildReportDrainedMidTurn(t *testing.T) {
	var got []domain.Message
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	loop.onRun = func(ctx context.Context, req script.LoopRequest) { got = req.Turn.Drain(ctx) }
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	report := msg(5, domain.KindChildReport, `{"text":"done"}`)
	out, err := f.drainStep(t, "drainer", report)
	require.NoError(t, err)
	assert.Equal(t, []domain.Message{report}, got, "the loop gets the drained messages as they were")
	assert.JSONEq(t, `{"turns":1,"reports":1}`, string(out.State))
	n := 0
	for _, e := range entries(t, out) {
		if e["role"] == "hook" && e["name"] == "report" {
			n++
		}
	}
	assert.Equal(t, 1, n, "the hook journaled once")

	out, err = f.drainStep(t, "drainer", msg(6, domain.KindUserMsg, `{"text":"more"}`))
	require.NoError(t, err)
	assert.Nil(t, out.State, "no report drained: no hook")

	_, err = f.drainStep(t, "drainthrower", report)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "report boom")
}

func TestVarInstructionsResolveFromSessionParams(t *testing.T) {
	loop := &fakeLoop{}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	_, err := f.step(t, f.agent("varuser", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.NoError(t, err)
	assert.Equal(t, "Be kind.", loop.req.Instructions)

	// prompt: references pass through for the loop runner.
	_, err = f.step(t, f.agent("prompter", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.NoError(t, err)
	assert.Equal(t, "prompt:care/x", loop.req.Instructions)

	// prompt:<source>:<id>[@ref] reads the prompt the session pinned at
	// creation, under "<source>:<id>".
	_, err = f.step(t, f.agent("pinner", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.NoError(t, err)
	assert.Equal(t, "You are the DM.", loop.req.Instructions)

	// A prompt the session did not pin fails the turn, naming the id
	// (CreateSession refuses such a session; this is the defensive path).
	_, err = f.app.Receive(context.Background(), domain.Activation{Session: f.session(), Agent: f.agent("unpinned", domain.AgentRunning)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "%v", err)
	assert.Contains(t, err.Error(), "store:closing")

	// A session that did not pin the var fails at activation, loudly.
	ses := f.session()
	ses.Params = json.RawMessage(`{"vars":{}}`)
	_, err = f.app.Receive(context.Background(), domain.Activation{Session: ses, Agent: f.agent("varuser", domain.AgentRunning)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	var de *domain.Error
	require.ErrorAs(t, err, &de)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "vars.GREETING", de.Details[0].Field)
	assert.Equal(t, "required", de.Details[0].Code)
}

func TestSetLabelIsValidatedAgainstDeclaredLabels(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("labeler", domain.AgentRunning), msg(1, domain.KindNote, `{"key":"sale_captured","value":"true"}`))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"sale_captured": "true"}, out.Labels, "staged for the commit")

	for payload, want := range map[string]string{
		`{"key":"sale_captured","value":"yes"}`: `must be "true" or "false"`,
		`{"key":"channel","value":"web"}`:       "not mutable",
		`{"key":"ghost","value":"x"}`:           "not declared",
	} {
		_, err := f.step(t, f.agent("labeler", domain.AgentRunning), msg(1, domain.KindNote, payload))
		require.Error(t, err, payload)
		assert.Contains(t, err.Error(), want)
	}
}

func TestTerminateOnRunningAgentTakesTwoSteps(t *testing.T) {
	f := newFixture(t, nil)
	turn, err := f.app.Receive(context.Background(), domain.Activation{Session: f.session(), Agent: f.agent("front", domain.AgentRunning),
		Batch: []domain.Message{msg(9, domain.KindTerminate, `{}`)}})
	require.NoError(t, err)

	first, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.False(t, first.Done)
	assert.Equal(t, domain.AgentClosing, first.Status)
	assert.Empty(t, entries(t, first), "the closing step is the lifecycle's alone: the receive has not run")
	assert.NotContains(t, f.logs.String(), "closing", "the terminate hook has not run yet")

	second, err := turn.Step(context.Background(), []domain.Message{msg(10, domain.KindUserMsg, `{"text":"late"}`)})
	require.NoError(t, err)
	assert.True(t, second.Done)
	assert.Equal(t, domain.AgentClosed, second.Status)
	assert.Empty(t, outboxOf(second), "late messages are ledger-only during closing")
	assert.Contains(t, f.logs.String(), "msg=closing")
	assert.Contains(t, f.logs.String(), "batch=2", "the terminate hook sees the whole batch")
	assert.Equal(t, []map[string]any{
		{"role": "user", "kind": "terminate", "seq": float64(9), "payload": map[string]any{}},
		{"role": "user", "kind": "user_msg", "seq": float64(10), "payload": map[string]any{"text": "late"}},
		{"role": "hook", "name": "terminate"},
	}, entries(t, second), "the receive journals the batch no loop saw, then its hook")
}

func TestTerminateOnClosingAgentIsOneStep(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("front", domain.AgentClosing), msg(9, domain.KindTerminate, `{}`))
	require.NoError(t, err)
	assert.True(t, out.Done)
	assert.Equal(t, domain.AgentClosed, out.Status)
	assert.Contains(t, f.logs.String(), "msg=closing")
}

func TestClosingAgentWithEmptyBatchStillCloses(t *testing.T) {
	// A reclaim after the closing commit: the terminate message is processed,
	// nothing is due, status says closing.
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("front", domain.AgentClosing))
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, out.Status)
}

func TestSelfTerminateCommitsClosingAndSchedulesTheFinalTurn(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("quitter", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.NoError(t, err)
	assert.True(t, out.Done)
	assert.Equal(t, domain.AgentClosing, out.Status)
	require.Len(t, messagesOf(out), 1, "terminate() twice stages one message")
	assert.Equal(t, domain.KindTerminate, messagesOf(out)[0].Kind)
	assert.Equal(t, "quitter-1", messagesOf(out)[0].ToAgent)
}

func TestClosedAgentCannotRun(t *testing.T) {
	f := newFixture(t, nil)
	_, err := f.step(t, f.agent("front", domain.AgentClosed), msg(1, domain.KindUserMsg, `{}`))
	require.Error(t, err)
}

func TestHookDeadlineInterruptsTheVM(t *testing.T) {
	f := newFixture(t, func(o *script.Options) { o.HookTimeout = 50 * time.Millisecond })
	_, err := f.step(t, f.agent("slow", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "deadline")
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestHookExceptionFailsTheStep(t *testing.T) {
	f := newFixture(t, nil)
	_, err := f.step(t, f.agent("thrower", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "receive: ")
	assert.Contains(t, err.Error(), "boom")
	assert.Contains(t, err.Error(), "bundle.js", "the JS stack is kept")
}

func TestUnsettleablePromiseFailsTheStep(t *testing.T) {
	f := newFixture(t, nil)
	_, err := f.step(t, f.agent("hanger", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot settle")
}

func TestUnknownEffectFailsTheStep(t *testing.T) {
	f := newFixture(t, nil)
	_, err := f.step(t, f.agent("badfx", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown effect "teleport"`)
}

func TestUnawaitedHostOpsStillRun(t *testing.T) {
	var prompts []string
	f := newFixture(t, func(o *script.Options) {
		o.LLM = textLLM(func(_ context.Context, p string) (string, error) {
			prompts = append(prompts, p)
			return "", errors.New("late failure")
		})
	})
	_, err := f.step(t, f.agent("forgetful", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.NoError(t, err, "a failure nobody awaited does not fail the step")
	v, ok, _ := f.kv.HashGet(context.Background(), domain.KVKey("s1", "forgetful-1"), "late", t0)
	assert.True(t, ok)
	assert.Equal(t, "1", v)
	assert.Equal(t, []string{"unawaited"}, prompts)
}

func TestSandboxHasNothingAmbientAndUsesTheInjectedClock(t *testing.T) {
	f := newFixture(t, nil)
	f.clock.Set(t0.Add(90 * time.Minute))
	out, err := f.step(t, f.agent("probe", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.NoError(t, err)
	require.Len(t, outboxOf(out), 1)
	var p map[string]any
	require.NoError(t, json.Unmarshal(outboxOf(out)[0].Payload, &p))
	assert.Equal(t, float64(t0.Add(90*time.Minute).UnixMilli()), p["now"])
	for _, g := range []string{"fetch", "setTimeout", "console", "require", "process"} {
		assert.Equal(t, "undefined", p[g], g)
	}
	assert.Equal(t, "object", p["globalThis"])
}

func TestUnknownDefinitionIsNotFound(t *testing.T) {
	f := newFixture(t, nil)
	a := f.agent("front", domain.AgentRunning)
	a.DefinitionURN = "care:ghost:1"
	_, err := f.step(t, a, msg(1, domain.KindUserMsg, `{}`))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "not_found"))
}

func TestLoaderRejectsBadBundlesAndManifests(t *testing.T) {
	f := newFixture(t, nil)
	_, err := f.loader.Load(json.RawMessage(protocolManifest), []byte("this is not js ("))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	_, err = f.loader.Load(json.RawMessage(`{"app":""}`), []byte(protocolBundle))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))

	// A bundle that compiles but defines no app fails at activation.
	app, err := f.loader.Load(json.RawMessage(protocolManifest), []byte("var x = 1;"))
	require.NoError(t, err)
	_, err = app.Receive(context.Background(), domain.Activation{Session: f.session(), Agent: f.agent("front", domain.AgentRunning)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "defines no app")
}

func TestLoaderCompilesOncePerHash(t *testing.T) {
	f := newFixture(t, nil)
	a, err := f.loader.Load(json.RawMessage(protocolManifest), []byte(protocolBundle))
	require.NoError(t, err)
	b, err := f.loader.Load(json.RawMessage(protocolManifest), []byte(protocolBundle))
	require.NoError(t, err)
	assert.Equal(t, a.Hash, b.Hash)
	assert.Len(t, a.Hash, 64)
}

// codeSource is the catalog as the handler runtime sees it: code by build
// digest, counting the reads.
type codeSource struct {
	builds map[string]domain.Code // app + "@" + digest
	reads  int
}

func (s *codeSource) Code(_ context.Context, app, digest string) (domain.Code, error) {
	s.reads++
	c, ok := s.builds[app+"@"+digest]
	if !ok {
		return domain.Code{}, domain.NotFound("build", app+"@"+digest)
	}
	return c, nil
}

// The behavior runs the code the session pinned (its build's digest),
// read once per node: a build is immutable, so a second turn reads
// nothing.
func TestBehaviorResolvesTheSessionsBuild(t *testing.T) {
	f := newFixture(t, nil)
	digest := domain.BundleHash(json.RawMessage(protocolManifest), []byte(protocolBundle))
	src := &codeSource{builds: map[string]domain.Code{"care@" + digest: {App: "care", Digest: digest, Manifest: json.RawMessage(protocolManifest), Artifact: []byte(protocolBundle)}}}
	b := f.loader.Behavior(src)

	ses := f.session()
	ses.Build = digest
	for range 2 {
		turn, err := b.Receive(context.Background(), domain.Activation{Session: ses, Agent: f.agent("front", domain.AgentRunning),
			Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"via behavior"}`)}})
		require.NoError(t, err)
		out, err := turn.Step(context.Background(), nil)
		require.NoError(t, err)
		assert.JSONEq(t, `{"text":"echo: via behavior"}`, string(outboxOf(out)[0].Payload))
	}
	assert.Equal(t, 1, src.reads, "the build is read once per node")

	ses.Build = "another"
	_, err := b.Receive(context.Background(), domain.Activation{Session: ses, Agent: f.agent("front", domain.AgentRunning)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "not_found"))
	ses.Build = ""
	_, err = b.Receive(context.Background(), domain.Activation{Session: ses, Agent: f.agent("front", domain.AgentRunning)})
	assert.True(t, domain.HasCode(err, "not_found.build"), "a session that pinned no build has no code: %v", err)
}

func mustJSONT(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}

// ctx.spawn's options (model.md §7.3a): a name, unique among the parent's
// children (the store's rows through Options.Agents, and this step's), and
// a summary; a taken name is refused naming the child that has it.
func TestSpawnTakesANameAndASummary(t *testing.T) {
	rows := agentRows{{ID: "old-1", SessionID: "s1", ParentID: "parent-1", DefinitionURN: "care:child:1", Name: "taken", Status: domain.AgentClosed}}
	f := newFixture(t, func(o *script.Options) { o.Agents = rows })
	step := func(params string) (domain.Step, error) {
		ses := f.session()
		ses.Params = json.RawMessage(params)
		turn, err := f.app.Receive(context.Background(), domain.Activation{Session: ses, Agent: f.agent("parent", domain.AgentRunning), Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"go"}`)}})
		require.NoError(t, err)
		return turn.Step(context.Background(), nil)
	}
	out, err := step(`{"template":"child","vars":{},"child_name":"digger","child_summary":"Dig for the root cause"}`)
	require.NoError(t, err)
	require.Len(t, spawnsOf(out), 1)
	assert.Equal(t, "digger", spawnsOf(out)[0].Spawn.Agent.Name)
	assert.Equal(t, "Dig for the root cause", domain.Shown(spawnsOf(out)[0].Spawn.Agent).Summary)

	out, err = step(`{"template":"child","vars":{}}`)
	require.NoError(t, err)
	require.Len(t, spawnsOf(out), 1)
	assert.Equal(t, "child-2", spawnsOf(out)[0].Spawn.Agent.Name, "the closed child counts")

	_, err = step(`{"template":"child","vars":{},"child_name":"taken"}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "old-1")
}

type agentRows []domain.Agent

func (l agentRows) ListAgents(_ context.Context, sessionID string) ([]domain.Agent, error) {
	var out []domain.Agent
	for _, a := range l {
		if a.SessionID == sessionID {
			out = append(out, a)
		}
	}
	return out, nil
}

// A script tool's hold (model.md §7.3c): the handler's ctx.needsApproval or
// ctx.pending reaches the loop as a domain.Hold error; ctx.approved reads the
// call's approval; a client tool reaches the loop as RunsOnClient.
func TestAScriptToolHoldsItsCall(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	var asked, pending error
	var info json.RawMessage
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		require.Len(t, req.Tools, 3)
		ping, slot := req.Tools[0], req.Tools[1]
		assert.True(t, slot.RunsOnClient)
		assert.Equal(t, domain.ClientTool{To: domain.ClientToolTo{Role: "customer"}, Timeout: domain.Duration(10 * time.Minute)}, slot.Client)
		_, asked = ping.Call(ctx, domain.NewToolCallRecorder("c1"), json.RawMessage(`{"hold":{"reason":"approval","prompt":"over $100"}}`))
		_, pending = ping.Call(ctx, domain.NewToolCallRecorder("c2"), json.RawMessage(`{"hold":{"reason":"external","correlation":"job-7","timeout":"30m"}}`))
		approved := domain.NewToolCallRecorder("c3")
		approved.Approval = &domain.CallApproval{By: "op-1", Note: "fine"}
		var err error
		info, err = ping.Call(ctx, approved, json.RawMessage(`{"info":true}`))
		require.NoError(t, err)
	}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	_, err := f.step(t, f.agent("holder", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
	require.NoError(t, err)
	h, ok := domain.AsHold(asked)
	require.True(t, ok, "%v", asked)
	assert.Equal(t, domain.Hold{Reason: domain.HoldApproval, Prompt: "over $100"}, *h)
	h, ok = domain.AsHold(pending)
	require.True(t, ok, "%v", pending)
	assert.Equal(t, domain.Hold{Reason: domain.HoldExternal, Correlation: "job-7", Timeout: 30 * time.Minute}, *h)
	assert.JSONEq(t, `{"approved":{"by":"op-1","note":"fine"},"idempotency_key":"c3"}`, string(info))
}

// A script tool's idempotency key (ctx.idempotencyKey, model.md §3.3) is
// the call's id as the model response recorded it, read through the call's
// own effect: the same call run again (the resume rule's rerun, an
// approval's re-invocation) reads the same key, another call another.
func TestAScriptToolReadsItsIdempotencyKey(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	var infos []string
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		for _, id := range []string{"call-1-1", "call-1-1", "call-2-1"} {
			out, err := req.Tools[0].Call(ctx, domain.NewToolCallRecorder(id), json.RawMessage(`{"info":true}`))
			require.NoError(t, err)
			infos = append(infos, string(out))
		}
	}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	_, err := f.step(t, f.agent("holder", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
	require.NoError(t, err)
	require.Len(t, infos, 3)
	assert.JSONEq(t, `{"approved":null,"idempotency_key":"call-1-1"}`, infos[0])
	assert.JSONEq(t, infos[0], infos[1], "the same call, the same key")
	assert.JSONEq(t, `{"approved":null,"idempotency_key":"call-2-1"}`, infos[2], "another call, another key")
}

// A script tool's retry (domain.ToolRetry, tasks item 9) reaches the loop
// on its LoopTool; a ToolError the handler throws reaches it as a
// domain.Error with its code, reason and retryable, which is what the
// loop's retry reads. Any other thrown error is not retryable.
func TestAScriptToolDeclaresItsRetryAndThrowsRetryableErrors(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	var fetch, ping domain.LoopTool
	var thrown, coded, plain error
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		require.Len(t, req.Tools, 3)
		ping, fetch = req.Tools[0], req.Tools[2]
		_, thrown = fetch.Call(ctx, domain.NewToolCallRecorder("c1"), json.RawMessage(`{"toolError":{"reason":"the upstream is busy","retryable":true}}`))
		_, coded = fetch.Call(ctx, domain.NewToolCallRecorder("c2"), json.RawMessage(`{"toolError":{"reason":"no such order","code":"tool.not_found"}}`))
		_, plain = fetch.Call(ctx, domain.NewToolCallRecorder("c3"), json.RawMessage(`{"plainError":"boom"}`))
	}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	_, err := f.step(t, f.agent("holder", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
	require.NoError(t, err)

	assert.Nil(t, ping.Retry, "no retry declared: called once")
	require.NotNil(t, fetch.Retry)
	assert.Equal(t, domain.ToolRetry{Attempts: 3, Backoff: domain.ToolBackoff{Initial: domain.Duration(2 * time.Second)}, Deadline: domain.Duration(20 * time.Second)}, *fetch.Retry)

	de := domain.As(thrown)
	require.NotNil(t, de, "%v", thrown)
	assert.Equal(t, domain.CodeToolFailed, de.Code)
	assert.Equal(t, "the upstream is busy", de.Reason)
	assert.True(t, de.Retryable)
	de = domain.As(coded)
	require.NotNil(t, de, "%v", coded)
	assert.Equal(t, "tool.not_found", de.Code)
	assert.False(t, de.Retryable)
	require.Error(t, plain)
	assert.False(t, domain.IsRetryable(plain))
}

// droppable is a test handle the code it is given may ask to hear that its
// attempt was dropped (domain.DroppableCall), as the loop's handle is.
type droppable struct {
	*domain.ToolCallRecorder
	told []func()
}

func (d *droppable) OnDropped(f func()) { d.told = append(d.told, f) }

func (d *droppable) drop() {
	for _, f := range d.told {
		f()
	}
}

// A handler's effects go with its attempt when the loop drops it to try
// the call again: the sends it staged on the step are taken out, and the
// call running beside it keeps its own.
func TestADroppedAttemptTakesItsHandlersEffectsWithIt(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		fetch := req.Tools[2]
		first, beside, again := &droppable{ToolCallRecorder: domain.NewToolCallRecorder("c1")}, &droppable{ToolCallRecorder: domain.NewToolCallRecorder("c2")}, &droppable{ToolCallRecorder: domain.NewToolCallRecorder("c1")}
		_, err := fetch.Call(ctx, first, json.RawMessage(`{"send":{"to":"x1","kind":"note","payload":{"attempt":1}},"toolError":{"reason":"busy","retryable":true}}`))
		require.Error(t, err)
		_, err = fetch.Call(ctx, beside, json.RawMessage(`{"send":{"to":"x1","kind":"note","payload":{"beside":true}}}`))
		require.NoError(t, err)
		first.drop()
		_, err = fetch.Call(ctx, again, json.RawMessage(`{"send":{"to":"x1","kind":"note","payload":{"attempt":2}}}`))
		require.NoError(t, err)
	}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	st, err := f.step(t, f.agent("holder", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
	require.NoError(t, err)
	var notes []string
	for _, s := range st.Send {
		if s.Type == "note" {
			notes = append(notes, string(s.Body))
		}
	}
	assert.Equal(t, []string{`{"beside":true}`, `{"attempt":2}`}, notes, "the dropped attempt's send is gone, the others stay")
}

// Approvals are addressed (tasks 26): a handler's ctx.needsApproval(reason,
// { to }) reaches the loop as a Hold with its addressee; an app that
// declares participants hands the loop the operators as the default
// addressee (LoopRequest.ApprovalTo), one that declares none hands it
// nothing (anyone who may post).
func TestAScriptApprovalNamesWhoAnswers(t *testing.T) {
	for name, participants := range map[string]bool{"no participants": false, "participants declared": true} {
		t.Run(name, func(t *testing.T) {
			loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
			var asked error
			var dflt *domain.CallAddressee
			loop.onRun = func(ctx context.Context, req script.LoopRequest) {
				dflt = req.ApprovalTo
				_, asked = req.Tools[0].Call(ctx, domain.NewToolCallRecorder("c1"), json.RawMessage(`{"hold":{"reason":"approval","prompt":"show it?","to":{"role":"gm"}}}`))
			}
			f := newFixture(t, func(o *script.Options) { o.Loop = loop })
			if participants {
				var m map[string]any
				require.NoError(t, json.Unmarshal([]byte(protocolManifest), &m))
				m["session"] = map[string]any{"exposed": []string{"front"}, "roles": map[string]any{"player": map[string]any{"max": 4, "principal": true}, "gm": map[string]any{"max": 1}}}
				raw, err := json.Marshal(m)
				require.NoError(t, err)
				f.app, err = f.loader.Load(raw, []byte(protocolBundle))
				require.NoError(t, err)
			}
			_, err := f.step(t, f.agent("holder", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
			require.NoError(t, err)
			h, ok := domain.AsHold(asked)
			require.True(t, ok, "%v", asked)
			assert.Equal(t, domain.Hold{Reason: domain.HoldApproval, Prompt: "show it?", To: &domain.CallAddressee{Role: "gm"}}, *h)
			if participants {
				assert.Equal(t, &domain.CallAddressee{Operators: true}, dflt)
			} else {
				assert.Nil(t, dflt)
			}
		})
	}
}

// budgetLimit stands in for the model gateway's exhaustion when every
// candidate refused for a spent budget: a limit at the edge
// (domain.ModelLimiter) of the model package's budget class.
type budgetLimit struct{}

func (budgetLimit) Error() string { return "model gateway: no candidate served the call" }
func (budgetLimit) ModelLimit() (domain.ModelLimit, bool) {
	return domain.ModelLimit{Code: domain.CodeLimitBudget, ProviderCode: "limit.budget", Message: "The app's monthly budget is spent."}, true
}
func (budgetLimit) ModelFailure() (string, string) { return "budget", "limit.budget" }

// The onModelFailure hook's failure says what the model's failure was: a
// spent budget is code limit.budget with the provider's words as its
// reason, beside the model's class and the provider's own code; a hook that
// does not answer leaves the same limit to the runtime, which parks on it
// as it would without the hook.
func TestOnModelFailureHearsTheClassAndTheProvidersCode(t *testing.T) {
	f := newFixture(t, func(o *script.Options) { o.Loop = &fakeLoop{err: budgetLimit{}} })
	out, err := f.step(t, f.agent("fragile", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
	require.NoError(t, err)
	require.Len(t, outboxOf(out), 1)
	assert.JSONEq(t, `{"text":"sorry, limit.budget"}`, string(outboxOf(out)[0].Payload))
	record := string(mustJSONT(t, out))
	for _, want := range []string{`"class":"budget"`, `"provider_code":"limit.budget"`, `"reason":"The app's monthly budget is spent."`} {
		assert.Contains(t, record, want, "the model_failure fact carries it")
	}

	g := newFixture(t, func(o *script.Options) { o.Loop = &fakeLoop{err: budgetLimit{}} })
	_, err = g.step(t, g.agent("fragile2", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
	require.Error(t, err)
	l, ok := domain.ModelLimitOf(err)
	require.True(t, ok, "the limit survives the hook that did not answer: %v", err)
	assert.Equal(t, domain.CodeLimitBudget, l.Code)
}
