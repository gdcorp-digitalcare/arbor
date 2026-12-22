import { describe, expect, it } from 'vitest';

import { agent, bundle, isReservedToolName, reservedToolNames, schedule } from '../src/index';
import type { EffectKind, Host, HostOp } from '../src/runtime';
import { phase } from './phase';
import type { AnyMessage, Ctx, Fact, Json, Message, Module, TurnResult } from '../src/types';

interface FakeHostOptions {
  state?: Json;
  parentId?: string;
  ops?: Partial<Record<HostOp, (args: Json) => Json>>;
}

/** A host that records effects and journal entries and answers async ops from a table. */
function fakeHost(overrides: FakeHostOptions = {}) {
  const effects: { kind: EffectKind; payload: Json }[] = [];
  const logs: { level: string; msg: string; attrs: Json }[] = [];
  const calls: { op: HostOp; args: Json }[] = [];
  const entries: Json[] = [];
  const journaled: number[] = [];
  let spawned = 0;
  const host: Host = {
    session: JSON.stringify({ id: 's1', params: { vars: { TENANT: 'acme' }, inputs: {} }, vars: { TENANT: 'acme' }, inputs: {}, labels: { channel: 'web' } }),
    agent: JSON.stringify({
      id: 'a1',
      urn: 'care:front:1',
      name: 'front',
      parentId: overrides.parentId ?? '',
      status: 'running',
      phase: '',
      state: overrides.state ?? { turns: 0 },
    }),
    effect(kind, payload) {
      if (kind === 'journalFirst') {
        // the receive journals what no loop saw: recorded apart from the effects
        journaled.push(...(JSON.parse(payload) as { at: number[] }).at);
        return '{}';
      }
      effects.push({ kind, payload: JSON.parse(payload) as Json });
      if (kind === 'spawn') {
        spawned++;
        return JSON.stringify({ id: `child-${spawned}` });
      }
      return '{}';
    },
    async call(op, args) {
      const parsed = JSON.parse(args) as Json;
      calls.push({ op, args: parsed });
      const fn = overrides.ops?.[op];
      if (fn) return JSON.stringify(fn(parsed));
      if (op === 'loop') return JSON.stringify({ reply: null, streamed: false });
      return '{}';
    },
    log(level, msg, attrs) {
      logs.push({ level, msg, attrs: JSON.parse(attrs) as Json });
    },
    journal(entry) {
      entries.push(JSON.parse(entry) as Json);
    },
  };
  return { host, effects, logs, calls, entries, journaled };
}

const user = (text: string, seq = 1): Message<'user_msg'> => ({
  seq,
  id: `m${seq}`,
  kind: 'user_msg',
  from: '',
  payload: { text },
  deliverAt: '2026-01-01T00:00:00Z',
  createdAt: '2026-01-01T00:00:00Z',
  traceContext: '',
});

const report = (text: string, seq = 2): Message<'child_report'> => ({ ...user(text, seq), kind: 'child_report', from: 'child-1', payload: { text } });

const batch = (...ms: AnyMessage[]) => JSON.stringify(ms);


describe('activation', () => {
  it('runs boot and terminate as events and stages effects through ctx', async () => {
    const front = agent('front').hooks({
      boot: (ctx) => {
        ctx.emit('reply', { text: `hello ${ctx.session.vars['TENANT']}` });
        ctx.setState({ turns: (ctx.agent.state['turns'] as number) + 1 });
        ctx.transition('chatting');
        ctx.wake({ in: '5m', payload: { note: 'follow up' } });
        ctx.send('parent', 'note', { hi: true });
        ctx.log('info', 'booted', { n: ctx.messages.length });
      },
      terminate: (ctx) => {
        ctx.terminate();
      },
    });
    const b = bundle({ app: 'care', roots: [front] , session: { exposed: [front] } });
    const { host, effects, logs, entries } = fakeHost();
    const act = b.activate('front', host);

    expect(act.hooks).toEqual(['boot', 'terminate']);
    expect(act.instructions).toBe('');
    expect(JSON.parse(await act.receive(phase('boot', batch())))).toEqual({});
    expect(JSON.parse(await act.receive(phase('terminate', '[]')))).toEqual({});

    expect(effects).toEqual([
      { kind: 'emit', payload: { kind: 'reply', payload: { text: 'hello acme' } } },
      { kind: 'setState', payload: { state: { turns: 1 } } },
      { kind: 'transition', payload: { phase: 'chatting' } },
      { kind: 'wake', payload: { in: '5m', kind: 'wake', payload: { note: 'follow up' } } },
      { kind: 'send', payload: { to: 'parent', kind: 'note', payload: { hi: true } } },
      { kind: 'terminate', payload: {} },
    ]);
    expect(logs).toEqual([{ level: 'info', msg: 'booted', attrs: { n: 1 } }]);
    expect(entries).toEqual([{ role: 'hook', name: 'boot' }, { role: 'hook', name: 'terminate' }]);
  });

  it('runs report, beforeTurn, the loop, then afterTurn, and emits the (edited) reply once', async () => {
    const order: string[] = [];
    const a = agent('a', { instructions: 'be helpful' }).hooks({
      report: (ctx) => {
        order.push('report');
        const r = ctx.messages.find((m) => m.kind === 'child_report');
        if (r?.kind === 'child_report') ctx.setState({ last: r.payload.text });
      },
      beforeTurn: (ctx) => {
        order.push('beforeTurn');
        ctx.messages = ctx.messages.filter((m) => m.kind !== 'child_report');
      },
      afterTurn: (_ctx, result: TurnResult) => {
        order.push('afterTurn');
        expect(result.answered).toBe(false);
        expect(result.streamed).toBe(false);
        result.reply = `${result.reply}!`;
      },
    });
    const b = bundle({ app: 'x', roots: [a] , session: { exposed: [a] } });
    const { host, effects, calls, entries } = fakeHost({ ops: { loop: () => ({ reply: '42', streamed: false }) } });
    const act = b.activate('a', host);
    expect(act.instructions).toBe('be helpful');

    expect(JSON.parse(await act.receive(phase('turn', batch(user('q'), report('done')))))).toEqual({});
    expect(order).toEqual(['report', 'beforeTurn', 'afterTurn']);
    // the host is asked whether the batch passes before a turn's hooks run, then runs the loop
    expect(calls.map((c) => c.op)).toEqual(['loop.passes', 'loop']);
    expect(calls[1]).toEqual({ op: 'loop', args: { messages: [user('q')] } });
    expect(effects).toEqual([
      { kind: 'setState', payload: { state: { turns: 0, last: 'done' } } },
      { kind: 'emit', payload: { kind: 'reply', payload: { text: '42!' } } },
    ]);
    expect(entries).toEqual([
      { role: 'hook', name: 'report' },
      { role: 'hook', name: 'beforeTurn', answered: false },
      { role: 'hook', name: 'afterTurn' },
    ]);
  });

  it('afterTurn sees the state the loop returned and builds on it', async () => {
    const a = agent('a', { instructions: 'x' }).hooks({
      beforeTurn: (ctx) => {
        ctx.setState({ turns: (ctx.agent.state['turns'] as number) + 1 });
      },
      afterTurn: (ctx) => {
        // the loop recorded an approval; a setState here must keep it
        expect(ctx.agent.state['approval']).toEqual({ call: 'c1' });
        expect(ctx.agent.state['turns']).toBe(1);
        ctx.setState({ done: true });
      },
    });
    const { host, effects } = fakeHost({
      ops: { loop: () => ({ reply: 'ok', streamed: true, state: { turns: 1, approval: { call: 'c1' } } }) },
    });
    await bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host).receive(phase('turn', batch(user('q'))));
    expect(effects.filter((e) => e.kind === 'setState')).toEqual([
      { kind: 'setState', payload: { state: { turns: 1 } } },
      { kind: 'setState', payload: { state: { turns: 1, approval: { call: 'c1' }, done: true } } },
    ]);
  });

  it('report does not run without a child report in the batch', async () => {
    let ran = false;
    const a = agent('a').hooks({
      report: () => {
        ran = true;
      },
    });
    const { host } = fakeHost();
    await bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host).receive(phase('turn', batch(user('q'))));
    expect(ran).toBe(false);
  });

  it('beforeTurn answering skips the loop; afterTurn still sees the result', async () => {
    let seen: TurnResult | undefined;
    const a = agent('a', { instructions: 'x' }).hooks({
      beforeTurn: (ctx) => {
        const last = ctx.messages[ctx.messages.length - 1];
        if (last?.kind === 'user_msg' && last.payload.text === 'ping') return ctx.answer('pong');
        return undefined;
      },
      afterTurn: (_ctx, result) => {
        seen = { ...result };
      },
    });
    const { host, effects, calls } = fakeHost();
    const act = bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host);
    expect(JSON.parse(await act.receive(phase('turn', batch(user('ping')))))).toEqual({});
    expect(calls.map((c) => c.op), 'asked whether it passes; the loop is never called').toEqual(['loop.passes']);
    expect(seen).toEqual({ reply: 'pong', streamed: false, answered: true });
    expect(effects).toEqual([{ kind: 'emit', payload: { kind: 'reply', payload: { text: 'pong' } } }]);

    effects.length = 0;
    expect(JSON.parse(await act.receive(phase('turn', batch(user('other')))))).toEqual({});
    expect(calls.map((c) => c.op), 'the second turn is asked too, and runs the loop').toEqual(['loop.passes', 'loop.passes', 'loop']);
    expect(effects).toEqual([]);
  });

  it('rejects a string return from beforeTurn', async () => {
    const a = agent('a').hooks({ beforeTurn: () => 'handled' as unknown as undefined });
    const { host } = fakeHost();
    await expect(bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host).receive(phase('turn', '[]'))).rejects.toThrow(/ctx\.answer\(text\)/);
  });

  it('turn middleware wraps the loop and must return its result', async () => {
    const order: string[] = [];
    const a = agent('a', { instructions: 'x' }).hooks({
      turn: async (ctx, next) => {
        order.push('before');
        ctx.setState({ wrapped: true });
        const r = await next();
        order.push('after');
        return { ...r, reply: `[${r.reply}]` };
      },
    });
    const { host, effects, calls } = fakeHost({ ops: { loop: () => ({ reply: 'inner', streamed: false }) } });
    await bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host).receive(phase('turn', batch(user('q'))));
    expect(order).toEqual(['before', 'after']);
    expect(calls.map((c) => c.op)).toEqual(['loop.passes', 'loop']);
    expect(effects).toEqual([
      { kind: 'setState', payload: { state: { turns: 0, wrapped: true } } },
      { kind: 'emit', payload: { kind: 'reply', payload: { text: '[inner]' } } },
    ]);

    const bad = agent('bad').hooks({ turn: async () => undefined as unknown as TurnResult });
    await expect(bundle({ app: 'x', roots: [bad] , session: { exposed: [bad] } }).activate('bad', fakeHost().host).receive(phase('turn', '[]'))).rejects.toThrow(/must return the result of next\(\)/);
  });

  it('a streamed reply cannot be edited by afterTurn', async () => {
    const a = agent('a', { instructions: 'x' }).hooks({
      afterTurn: (_ctx, result) => {
        result.reply = 'changed';
      },
    });
    const { host, effects, logs } = fakeHost({ ops: { loop: () => ({ reply: 'streamed text', streamed: true }) } });
    await bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host).receive(phase('turn', batch(user('q'))));
    expect(effects).toEqual([{ kind: 'emit', payload: { kind: 'reply', payload: { text: 'streamed text' } } }]);
    expect(logs[0]?.level).toBe('warn');
  });

  it('module hooks compose: events first, beforeTurn first answer wins, turn nests outermost', async () => {
    const order: string[] = [];
    interface CounterExt {
      counter: { bump(): number };
    }
    const counter: Module<CounterExt> = {
      name: 'counter',
      extend: (ctx: Ctx) => {
        let n = (ctx.agent.state['n'] as number | undefined) ?? 0;
        return { counter: { bump: () => ++n } };
      },
      hooks: {
        boot: () => {
          order.push('module.boot');
        },
        beforeTurn: (ctx) => {
          order.push('module.before');
          ctx.counter.bump();
        },
        turn: async (_ctx, next) => {
          order.push('module.turn.in');
          const r = await next();
          order.push('module.turn.out');
          return r;
        },
      },
    };
    const a = agent('a', { instructions: 'x' })
      .use(counter)
      .hooks({
        boot: () => {
          order.push('dev.boot');
        },
        beforeTurn: (ctx) => {
          order.push('dev.before');
          ctx.setState({ n: ctx.counter.bump() });
        },
        turn: async (_ctx, next) => {
          order.push('dev.turn.in');
          const r = await next();
          order.push('dev.turn.out');
          return r;
        },
      });
    const { host, effects } = fakeHost({ state: { n: 5 } });
    const act = bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host);
    await act.receive(phase('boot', '[]'));
    await act.receive(phase('turn', batch(user('q'))));
    expect(order).toEqual(['module.boot', 'dev.boot', 'module.before', 'dev.before', 'module.turn.in', 'dev.turn.in', 'dev.turn.out', 'module.turn.out']);
    expect(effects).toEqual([{ kind: 'setState', payload: { state: { n: 7 } } }]);
  });

  it('onModelFailure answers for the model, or lets the failure stand', async () => {
    const failure = { code: 'unavailable', reason: 'no candidate could serve', retryable: true };
    const soft = agent('soft', { instructions: 'x' }).hooks({ onModelFailure: (ctx, f) => ctx.answer(`sorry: ${f.code}`) });
    let h = fakeHost({ ops: { loop: () => ({ reply: null, streamed: false, failure }) } });
    let act = bundle({ app: 'x', roots: [soft] , session: { exposed: [soft] } }).activate('soft', h.host);
    expect(act.hooks).toContain('onModelFailure');
    expect(JSON.parse(await act.receive(phase('turn', JSON.stringify([user('hi')]))))).toEqual({});
    expect(h.effects).toEqual([{ kind: 'emit', payload: { kind: 'reply', payload: { text: 'sorry: unavailable' } } }]);
    expect(h.entries).toContainEqual({ role: 'hook', name: 'onModelFailure', answered: true });

    const hard = agent('hard', { instructions: 'x' }).hooks({
      onModelFailure: (ctx) => {
        ctx.emit('status', { failed: true });
      },
    });
    h = fakeHost({ ops: { loop: () => ({ reply: null, streamed: false, failure }) } });
    act = bundle({ app: 'x', roots: [hard] , session: { exposed: [hard] } }).activate('hard', h.host);
    expect(JSON.parse(await act.receive(phase('turn', JSON.stringify([user('hi')]))))).toEqual({ failed: true });
    expect(h.effects).toEqual([{ kind: 'emit', payload: { kind: 'status', payload: { failed: true } } }]);
  });

  it('a tool handler reports what the call cost through ctx.cost', async () => {
    const paid = agent('paid', { instructions: 'x' }).use({
      name: 'meter',
      tools: [
        {
          name: 'charge',
          description: 'bills',
          params: { type: 'object' },
          handler: (_args, ctx) => {
            ctx.cost(5);
            return { ok: true };
          },
        },
      ],
    });
    const { host, effects } = fakeHost();
    const act = bundle({ app: 'x', roots: [paid] , session: { exposed: [paid] } }).activate('paid', host);
    expect(JSON.parse(await act.callTool('charge', '{}'))).toEqual({ ok: true });
    expect(effects).toEqual([{ kind: 'toolCost', payload: { micros: 5 } }]);
    const bad = agent('bad', { instructions: 'x' }).use({
      name: 'meter',
      tools: [{ name: 'charge', description: 'bills', params: { type: 'object' }, handler: (_args, ctx) => { ctx.cost(-1); return null; } }],
    });
    await expect(bundle({ app: 'x', roots: [bad] , session: { exposed: [bad] } }).activate('bad', fakeHost().host).callTool('charge', '{}')).rejects.toThrow(/micro-dollars/);
  });

  it('ctx.cost takes an optional name and source, outside a tool call too', async () => {
    const ext = agent('ext3', { instructions: 'x' }).hooks({
      beforeTurn: (ctx) => { ctx.cost(250, { name: 'embedding', source: 'openai' }); },
    });
    const { host, effects } = fakeHost({ ops: { loop: () => ({ reply: 'ok', streamed: false }) } });
    const act = bundle({ app: 'x', roots: [ext] , session: { exposed: [ext] } }).activate('ext3', host);
    await act.receive(phase('turn', batch(user('hi'))));
    expect(effects).toContainEqual({ kind: 'toolCost', payload: { micros: 250, name: 'embedding', source: 'openai' } });
  });

  it('ctx.event stages a namespaced state-transition event and refuses a bad one at call time', async () => {
    const ext = agent('ext', { instructions: 'x' })
      .use({
        name: 'toolsets',
        tools: [
          {
            name: 'load',
            description: 'loads a toolset',
            params: { type: 'object' },
            handler: (_args, ctx) => {
              ctx.event('tldr.toolset_loaded', { name: 'billing' });
              return { ok: true };
            },
          },
        ],
      })
      .hooks({ beforeTurn: (ctx) => ctx.event('tldr.turn_seen', { n: 1 }) });
    const { host, effects } = fakeHost();
    const act = bundle({ app: 'x', roots: [ext] , session: { exposed: [ext] } }).activate('ext', host);
    await act.receive(phase('turn', batch(user('hi'))));
    await act.callTool('load', '{}');
    expect(effects.filter((e) => e.kind === 'event')).toEqual([
      { kind: 'event', payload: { kind: 'tldr.turn_seen', payload: { n: 1 } } },
      { kind: 'event', payload: { kind: 'tldr.toolset_loaded', payload: { name: 'billing' } } },
    ]);

    for (const [kind, payload, re] of [
      ['memory_write', {}, /namespaced/],
      ['Tldr.Loaded', {}, /namespaced/],
      ['tldr.', {}, /namespaced/],
      ['tldr.big', { blob: 'x'.repeat(64 * 1024) }, /at most 65536/],
    ] as [string, Json, RegExp][]) {
      const bad = agent('bad').hooks({ boot: (ctx) => ctx.event(kind, payload) });
      const h = fakeHost();
      await expect(bundle({ app: 'x', roots: [bad] , session: { exposed: [bad] } }).activate('bad', h.host).receive(phase('boot', batch()))).rejects.toThrow(re);
      expect(h.effects, kind).toEqual([]);
    }
  });

  it('ctx.progress stages a progress effect from a tool handler (the host refuses it from a hook)', async () => {
    const searcher = agent('searcher', { instructions: 'x' }).use({
      name: 'web_search',
      tools: [
        {
          name: 'web_search',
          description: 'searches',
          params: { type: 'object' },
          handler: (_args, ctx) => {
            ctx.progress('searching…');
            return { hits: 0 };
          },
        },
      ],
    });
    const { host, effects } = fakeHost();
    const act = bundle({ app: 'x', roots: [searcher] , session: { exposed: [searcher] } }).activate('searcher', host);
    expect(JSON.parse(await act.callTool('web_search', '{}'))).toEqual({ hits: 0 });
    expect(effects.filter((e) => e.kind === 'progress')).toEqual([{ kind: 'progress', payload: { text: 'searching…' } }]);
  });

  it('ctx.extract stages a memory_extracted effect and validates the facts (model.md §9 "Extraction")', async () => {
    const extractor = agent('extractor', { instructions: 'x' }).hooks({
      terminate: (ctx) => {
        ctx.extract([{ subject: 'customer:c-1', predicate: 'plan_tier', object: 'gold', source: 'agent:extractor-1' }]);
      },
    });
    const { host, effects } = fakeHost();
    const act = bundle({ app: 'x', roots: [extractor] , session: { exposed: [extractor] } }).activate('extractor', host);
    await act.receive(phase('terminate', batch()));
    expect(effects).toEqual([
      { kind: 'extract', payload: { facts: [{ subject: 'customer:c-1', predicate: 'plan_tier', object: 'gold', source: 'agent:extractor-1' }] } },
    ]);

    const bad = agent('bad').hooks({ boot: (ctx) => ctx.extract([]) });
    const h1 = fakeHost();
    await expect(bundle({ app: 'x', roots: [bad] , session: { exposed: [bad] } }).activate('bad', h1.host).receive(phase('boot', batch()))).rejects.toThrow(/at least one fact/);
    expect(h1.effects).toEqual([]);

    const tooMany = agent('tooMany').hooks({
      boot: (ctx) => ctx.extract(Array.from({ length: 101 }, () => ({ subject: 's', predicate: 'p', object: 'o' }))),
    });
    const h2 = fakeHost();
    await expect(bundle({ app: 'x', roots: [tooMany] , session: { exposed: [tooMany] } }).activate('tooMany', h2.host).receive(phase('boot', batch()))).rejects.toThrow(/at most 100/);

    const noSubject = agent('noSubject').hooks({ boot: (ctx) => ctx.extract([{ subject: '', predicate: 'p', object: 'o' } as Fact]) });
    const h3 = fakeHost();
    await expect(bundle({ app: 'x', roots: [noSubject] , session: { exposed: [noSubject] } }).activate('noSubject', h3.host).receive(phase('boot', batch()))).rejects.toThrow(/subject is required/);

    const noPredicate = agent('noPredicate').hooks({ boot: (ctx) => ctx.extract([{ subject: 's', predicate: '', object: 'o' } as Fact]) });
    const h4 = fakeHost();
    await expect(bundle({ app: 'x', roots: [noPredicate] , session: { exposed: [noPredicate] } }).activate('noPredicate', h4.host).receive(phase('boot', batch()))).rejects.toThrow(/predicate is required/);

    const tooLong = agent('tooLong').hooks({ boot: (ctx) => ctx.extract([{ subject: 's', predicate: 'p', object: 'x'.repeat(401) }]) });
    const h5 = fakeHost();
    await expect(bundle({ app: 'x', roots: [tooLong] , session: { exposed: [tooLong] } }).activate('tooLong', h5.host).receive(phase('boot', batch()))).rejects.toThrow(/at most 400/);
  });

  it('capability modules are config only: the runtime gives the model spawn, send and set_label; hooks keep ctx', async () => {
    const worker = agent('worker', { instructions: 'work' });
    const boss = agent('boss', { instructions: 'delegate', defaults: { model: 'qwen3.8:27b' } })
      .subagents({ template: worker, default: true, when: 'anything' })
      .labels({ sale_captured: { type: 'boolean', mutable: true }, channel: 'string' })
      .use(schedule())
      .hooks({
        beforeTurn: (ctx) => {
          ctx.subagents.spawnDefault({ task: 'from hook' });
          ctx.setLabel('sale_captured', 'true');
        },
      });
    const { host, effects } = fakeHost();
    const b = bundle({ app: 'x', roots: [boss] , session: { exposed: [boss] } });
    const act = b.activate('boss', host);

    expect(act.instructions).toBe('delegate');
    expect(act.defaults).toEqual({ model: 'qwen3.8:27b' });
    // found by the soak rerun: the SDK's spawn shadowed the loop's (no per-call commit, cap, duplicate guard, recipient check)
    expect((JSON.parse(act.tools()) as { name: string }[]).map((t) => t.name)).toEqual(['schedule']);
    const subagents = boss.modules.find((m) => m.name === 'subagents');
    const labels = boss.modules.find((m) => m.name === 'labels');
    expect(subagents?.host).toBe('subagents');
    expect(subagents?.tools).toBeUndefined();
    expect(labels?.host).toBe('labels');
    expect(labels?.tools).toBeUndefined();
    expect(b.manifest().agents['boss']?.modules['subagents']).toEqual({ templates: [{ template: 'worker', default: true, when: 'anything' }] });
    expect(b.manifest().agents['boss']?.modules['labels']).toEqual({
      keys: { sale_captured: { type: 'boolean', mutable: true }, channel: { type: 'string' } },
    });

    await act.receive(phase('turn', batch(user('go'))));
    expect(JSON.parse(await act.callTool('schedule', JSON.stringify({ in: '30s', note: 'check' })))).toEqual({ scheduled: true });
    await expect(act.callTool('spawn', '{}')).rejects.toThrow(/no tool named "spawn"/);
    await expect(act.callTool('nope', '{}')).rejects.toThrow(/no tool named "nope"/);

    expect(effects).toEqual([
      { kind: 'spawn', payload: { template: 'worker', args: { task: 'from hook' } } },
      { kind: 'setLabel', payload: { key: 'sale_captured', value: 'true' } },
      { kind: 'wake', payload: { in: '30s', kind: 'wake', payload: { note: 'check' } } },
    ]);
  });

  it('refuses a script tool named like a platform tool at definition time', () => {
    const def = (name: string) => ({ name, description: 'mine', params: { type: 'object' }, handler: () => null });
    for (const name of ['spawn', 'send', 'join', 'close', 'set_label', 'recall', 'remember', 'forget', 'set_status', 'tool_load']) {
      expect(() => agent('a').tool(def(name))).toThrow(`${name} is a platform tool`);
      expect(() => agent('a').use({ name: 'kit', tools: [def(name)] })).toThrow(`${name} is a platform tool`);
    }
    expect(() => agent('a').use({ name: 'kit', tools: [def('supervisor.inspect')] })).toThrow('supervisor.inspect is a platform tool');
    expect(() => agent('a').tool(def('get_time'))).not.toThrow();
    expect(() => agent('a').tool(def('spawn_report'))).not.toThrow();
    expect(isReservedToolName('supervisor.anything')).toBe(true);
    expect(reservedToolNames).toContain('spawn');
    // the memory module's tools are remember, recall and forget; the note_* tools are gone
    for (const name of ['note_write', 'note_read', 'note_delete']) expect(isReservedToolName(name), name).toBe(false);
  });

  it('.tool() exposes a script tool with the same shape as a module tool and runs it against the ctx', async () => {
    const def = {
      name: 'lookup',
      description: 'looks things up',
      params: { type: 'object', properties: { q: { type: 'string' } }, required: ['q'] },
      handler: (args: { [k: string]: Json }, ctx: Ctx) => {
        ctx.cost(3);
        ctx.setState({ last: args['q'] ?? null });
        return { found: true, q: args['q'] ?? null };
      },
    };
    const viaUse = agent('a', { instructions: 'x' }).use({ name: 'lookup', tools: [def] });
    const viaTool = agent('a', { instructions: 'x' }).tool(def);
    expect(viaTool.modules.map((m) => m.name)).toEqual(['lookup']);
    expect(viaTool.modules[0]?.config).toBeUndefined();
    expect(bundle({ app: 'x', roots: [viaTool] , session: { exposed: [viaTool] } }).manifest().agents['a']?.modules).toEqual({ lookup: {} });

    const fromUse = bundle({ app: 'x', roots: [viaUse] , session: { exposed: [viaUse] } }).activate('a', fakeHost().host).tools();
    const { host, effects } = fakeHost();
    const act = bundle({ app: 'x', roots: [viaTool] , session: { exposed: [viaTool] } }).activate('a', host);
    expect(act.tools()).toBe(fromUse);
    expect(JSON.parse(act.tools())).toEqual([{ name: 'lookup', description: 'looks things up', params: def.params }]);

    await act.receive(phase('turn', batch(user('go'))));
    expect(JSON.parse(await act.callTool('lookup', JSON.stringify({ q: 'dns' })))).toEqual({ found: true, q: 'dns' });
    expect(effects).toEqual([
      { kind: 'toolCost', payload: { micros: 3 } },
      { kind: 'setState', payload: { state: { turns: 0, last: 'dns' } } },
    ]);
  });

  it('.tool() handlers see what earlier capabilities added to ctx', async () => {
    const worker = agent('worker', { instructions: 'work' });
    const boss = agent('boss', { instructions: 'delegate' })
      .subagents(worker)
      .tool({
        name: 'delegate_all',
        description: 'spawns the default child',
        params: { type: 'object' },
        handler: (_args, ctx) => ({ child: ctx.subagents.spawnDefault({ task: 'all' }).id, templates: [...ctx.subagents.templates] }),
      });
    const { host, effects } = fakeHost();
    const act = bundle({ app: 'x', roots: [boss] , session: { exposed: [boss] } }).activate('boss', host);
    expect((JSON.parse(act.tools()) as { name: string }[]).map((t) => t.name)).toEqual(['delegate_all']);
    expect(JSON.parse(await act.callTool('delegate_all', '{}'))).toEqual({ child: 'child-1', templates: ['worker'] });
    expect(effects).toEqual([{ kind: 'spawn', payload: { template: 'worker', args: { task: 'all' } } }]);
  });

  it('needsApproval reaches the host as the tool annotation the loop pauses on', () => {
    const wipe = {
      name: 'wipe',
      description: 'wipes a disk',
      params: { type: 'object' },
      needsApproval: true,
      handler: () => ({ wiped: true }),
    };
    const look = { name: 'look', description: 'looks', params: { type: 'object' }, handler: () => ({}) };
    const a = agent('a', { instructions: 'x' }).tool(wipe).tool(look);
    const act = bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', fakeHost().host);
    expect(JSON.parse(act.tools())).toEqual([
      { name: 'wipe', description: 'wipes a disk', params: { type: 'object' }, annotations: { needsApproval: true } },
      { name: 'look', description: 'looks', params: { type: 'object' } },
    ]);
  });

  it('.tool() chains: three tools register in definition order and every handler is callable', async () => {
    const mk = (name: string) => ({
      name,
      description: `tool ${name}`,
      params: { type: 'object' },
      handler: () => ({ ran: name }),
    });
    const a = agent('a', { instructions: 'x' }).tool(mk('first')).tool(mk('second')).tool(mk('third'));
    expect(a.modules.map((m) => m.name)).toEqual(['first', 'second', 'third']);
    expect(bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).manifest().agents['a']?.modules).toEqual({ first: {}, second: {}, third: {} });
    const act = bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', fakeHost().host);
    expect((JSON.parse(act.tools()) as { name: string }[]).map((t) => t.name)).toEqual(['first', 'second', 'third']);
    for (const name of ['first', 'second', 'third']) {
      expect(JSON.parse(await act.callTool(name, '{}'))).toEqual({ ran: name });
    }
  });

  it('spawn takes a name and a summary (model.md §7.3a) and leaves them out when not given', async () => {
    const worker = agent('worker');
    const a = agent('a')
      .subagents(worker)
      .hooks({
        beforeTurn: (ctx) => {
          ctx.spawn('worker', { task: 'dig' }, { name: 'digger', summary: 'Dig for the root cause' });
          ctx.spawn(worker, { task: 'plain' });
          ctx.subagents.spawnDefault({ task: 'by default' }, { name: 'fallback' });
        },
      });
    const { host, effects } = fakeHost();
    await bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host).receive(phase('turn', '[]'));
    expect(effects).toEqual([
      { kind: 'spawn', payload: { template: 'worker', args: { task: 'dig' }, name: 'digger', summary: 'Dig for the root cause' } },
      { kind: 'spawn', payload: { template: 'worker', args: { task: 'plain' } } },
      { kind: 'spawn', payload: { template: 'worker', args: { task: 'by default' }, name: 'fallback' } },
    ]);
  });

  it('terminate(child) stages a subtree terminate; spawn rejects unknown templates', async () => {
    const a = agent('a').hooks({
      beforeTurn: (ctx) => {
        ctx.terminate('child-9');
      },
    });
    const { host, effects } = fakeHost();
    await bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host).receive(phase('turn', '[]'));
    expect(effects).toEqual([{ kind: 'terminate', payload: { agent: 'child-9', subtree: true } }]);

    const ghost = agent('g').hooks({
      beforeTurn: (ctx) => {
        ctx.spawn('ghost', {});
      },
    });
    await expect(bundle({ app: 'x', roots: [ghost] , session: { exposed: [ghost] } }).activate('g', fakeHost().host).receive(phase('turn', '[]'))).rejects.toThrow(/no agent named "ghost"/);
  });

  it('routes scratch and llm through host.call', async () => {
    const a = agent('a').hooks({
      beforeTurn: async (ctx) => {
        const missing = await ctx.scratch.get('nope');
        await ctx.scratch.set('notes', ['n1'], { ttl: '1h' });
        const notes = await ctx.scratch.get('notes');
        await ctx.scratch.del('notes');
        const text = await ctx.llm.text('say hi');
        ctx.emit('status', { text, missing: missing === undefined, notes: notes ?? null });
      },
    });
    const store = new Map<string, Json>();
    const { host, effects, calls } = fakeHost({
      ops: {
        'scratch.get': (args) => {
          const key = (args as { key: string }).key;
          return store.has(key) ? { found: true, value: store.get(key)! } : { found: false, value: null };
        },
        'scratch.set': (args) => {
          const { key, value } = args as { key: string; value: Json };
          store.set(key, value);
          return {};
        },
        'scratch.del': (args) => {
          store.delete((args as { key: string }).key);
          return {};
        },
        'llm.text': () => ({ text: '[llm unavailable]' }),
      },
    });
    await bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host).receive(phase('turn', '[]'));
    expect(calls.map((c) => c.op)).toEqual(['loop.passes', 'scratch.get', 'scratch.set', 'scratch.get', 'scratch.del', 'llm.text', 'loop']);
    expect(calls[2]?.args).toEqual({ key: 'notes', value: ['n1'], ttl: '1h' });
    expect(effects).toEqual([{ kind: 'emit', payload: { kind: 'status', payload: { text: '[llm unavailable]', missing: true, notes: ['n1'] } } }]);
  });

  it('ctx.memory reads, writes, lists and deletes through ctx.use(\'memory\'): module.call, no host op of its own', async () => {
    type Row = { text: string; description?: string; version: number };
    const board = new Map<string, Row>();
    const seen: Json[] = [];
    const memoryCall = (args: Json): Json => {
      const { method, args: a } = args as { method: string; args: { key?: string; text?: string; description?: string; scope?: string } };
      const scope = a.scope ?? 'session/actor';
      switch (method) {
        case 'read': {
          const row = board.get(a.key!);
          return row
            ? { found: true, key: a.key!, text: row.text, ...(row.description ? { description: row.description } : {}), scope, across: 'session', among: 'actor', owner: 'a1', declared: false, by: 'a1', version: row.version, updated_at: '2026-10-04T12:00:00Z' }
            : { found: false, key: a.key! };
        }
        case 'write': {
          const version = (board.get(a.key!)?.version ?? 0) + 1;
          board.set(a.key!, { text: a.text!, ...(a.description ? { description: a.description } : {}), version });
          return { key: a.key!, scope, version, written: true };
        }
        case 'list':
          return { notes: [...board].map(([key, row]) => ({ key, text: row.text, scope, across: 'session', among: 'actor', declared: false, version: row.version, updated_at: '2026-10-04T12:00:00Z' })) };
        case 'delete':
          return { key: a.key!, scope, deleted: board.delete(a.key!) };
      }
      throw new Error(`unknown method ${method}`);
    };
    const a = agent('a').hooks({
      beforeTurn: async (ctx) => {
        const before: string | undefined = await ctx.memory.text('tone');
        const w = await ctx.memory.write('tone', 'be terse', { description: 'how to talk' });
        const note = await ctx.memory.read('tone');
        const all = await ctx.memory.list({ scope: 'session/actor' });
        const d = await ctx.memory.delete('tone', { id: 'del-1' });
        seen.push(before ?? null, w, note ?? null, all.map((n) => `${n.key}@${n.scope}=${n.text}`), d, (await ctx.memory.read('tone')) ?? null);
      },
    });
    const { host, calls, effects } = fakeHost({ ops: { 'module.call': memoryCall } });
    await bundle({ app: 'x', roots: [a], session: { exposed: [a] }, uses: { memory: {} } }).activate('a', host).receive(phase('turn', '[]'));
    expect(seen).toEqual([
      null,
      { key: 'tone', scope: 'session/actor', version: 1, written: true },
      { key: 'tone', text: 'be terse', description: 'how to talk', scope: 'session/actor', across: 'session', among: 'actor', owner: 'a1', declared: false, by: 'a1', version: 1, updated_at: '2026-10-04T12:00:00Z' },
      ['tone@session/actor=be terse'],
      { key: 'tone', scope: 'session/actor', deleted: true },
      null,
    ]);
    expect(calls.map((c) => c.op)).toEqual(['loop.passes', 'module.call', 'module.call', 'module.call', 'module.call', 'module.call', 'module.call', 'loop']);
    expect(calls.slice(1, 7).map((c) => c.args)).toEqual([
      { module: 'memory', method: 'read', args: { key: 'tone' }, label: '', n: 1 },
      { module: 'memory', method: 'write', args: { key: 'tone', text: 'be terse', description: 'how to talk' }, label: '', n: 2 },
      { module: 'memory', method: 'read', args: { key: 'tone' }, label: '', n: 3 },
      { module: 'memory', method: 'list', args: { scope: 'session/actor' }, label: '', n: 4 },
      { module: 'memory', method: 'delete', args: { key: 'tone' }, label: '', n: 5, id: 'del-1' },
      { module: 'memory', method: 'read', args: { key: 'tone' }, label: '', n: 6 },
    ]);
    expect(effects, 'a note write is the module\'s to record, not an effect the bundle stages').toEqual([]);

    const bad = agent('b').hooks({ boot: async (ctx) => { await ctx.memory.write('tone', 42 as unknown as string); } });
    await expect(bundle({ app: 'x', roots: [bad] , session: { exposed: [bad] } }).activate('b', fakeHost().host).receive(phase('boot', '[]'))).rejects.toThrow(/text must be a string/);
    const noKey = agent('k').hooks({ boot: async (ctx) => { await ctx.memory.read(''); } });
    await expect(bundle({ app: 'x', roots: [noKey] , session: { exposed: [noKey] } }).activate('k', fakeHost().host).receive(phase('boot', '[]'))).rejects.toThrow(/key is a non-empty string/);
  });

  it('ctx.memory in a tool handler: write takes a scope and an explicit id', async () => {
    const tool = {
      name: 'save',
      description: 'saves',
      params: { type: 'object' },
      handler: async (_args: Json, ctx: Ctx) => ctx.memory.write('lore', 'the keep fell', { scope: 'app/all', id: 'save-1' }) as unknown as Json,
    };
    const { host, calls } = fakeHost({ ops: { 'module.call': () => ({ key: 'lore', scope: 'app/all', version: 3, written: false }) } });
    const act = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(tool)], session: { exposed: [agent('a', { instructions: 'x' }).tool(tool)] }, uses: { memory: { scopes: ['app/all'] } } }).activate('a', host);
    expect(JSON.parse(await act.callTool('save', '{}'))).toEqual({ key: 'lore', scope: 'app/all', version: 3, written: false });
    expect(calls[0]?.args).toEqual({ module: 'memory', method: 'write', args: { key: 'lore', text: 'the keep fell', scope: 'app/all' }, label: '', n: 1, id: 'save-1' });
  });

  it('types payloads by kind: a wiretap observer needs no casts', async () => {
    const seen: string[] = [];
    const front = agent('front');
    const observer = agent('observer')
      .wiretap(front)
      .hooks({
        beforeTurn: (ctx) => {
          for (const m of ctx.messages) {
            if (m.kind === 'wiretap') seen.push(`${m.payload.direction}:${m.payload.kind}:${m.payload.depth}`);
            if (m.kind === 'wake') seen.push(`wake:${m.payload.kind ?? '-'}`);
          }
        },
      });
    const { host } = fakeHost();
    const tap: Message<'wiretap'> = {
      seq: 0,
      id: '',
      kind: 'wiretap',
      from: 'front-id',
      payload: { source: 'front-id', source_urn: 'care:front:1', depth: 0, direction: 'out', kind: 'reply', pos: 7, payload: { text: 'hello' } },
      deliverAt: '',
      createdAt: '',
      traceContext: '',
    };
    const wake: Message<'wake'> = { ...user('', 3), kind: 'wake', payload: { kind: 'wake', payload: { note: 'x' } } };
    await bundle({ app: 'care', roots: [front, observer] , session: { exposed: [front, observer] } }).activate('observer', host).receive(phase('turn', batch(tap, wake)));
    expect(seen).toEqual(['out:reply:0', 'wake:wake']);
  });

  it('hook errors reject the run', async () => {
    const a = agent('a').hooks({
      boot: () => {
        throw new Error('boom');
      },
    });
    const { host } = fakeHost();
    await expect(bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host).receive(phase('boot', '[]'))).rejects.toThrow('boom');
  });
});
