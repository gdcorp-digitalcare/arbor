import { describe, expect, it } from 'vitest';

import { actor, agent, bundle, isActorDef, isMessage, isStepsCap, loopReceive } from '../src/index';
import type { ActorMessage, LedgerEntry } from '../src/index';
import type { EffectKind, Host, HostOp } from '../src/runtime';
import type { Json } from '../src/types';
import { phase } from './phase';

interface FakeOptions {
  state?: Json;
  parentId?: string;
  /** The recorded results replay hands back, in order (a resumed turn). */
  recorded?: { name: string; result: Json }[];
  ledger?: LedgerEntry[];
  ops?: Partial<Record<HostOp, (args: Json) => Json>>;
}

/** A host that records effects and async ops, and plays the replay protocol from a list. */
function fakeHost(o: FakeOptions = {}) {
  const effects: { kind: EffectKind; payload: Json }[] = [];
  const calls: { op: HostOp; args: Json }[] = [];
  const recorded = [...(o.recorded ?? [])];
  let spawned = 0;
  const host: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'a1', urn: 'app:counter:1', name: 'counter', parentId: o.parentId ?? '', status: 'running', phase: '', state: o.state ?? {} }),
    participants: JSON.stringify([{ id: 'p1', role: 'player', name: 'Wren', present: true }]),
    effect(kind, payload) {
      const p = JSON.parse(payload) as Json;
      effects.push({ kind, payload: p });
      if (kind === 'spawn') return JSON.stringify({ id: `child-${++spawned}`, name: `worker-${spawned}` });
      if (kind === 'replay') {
        const next = recorded[0];
        if (!next) return '{"found":false}';
        recorded.shift();
        return JSON.stringify({ found: true, result: next.result });
      }
      return '{}';
    },
    async call(op, args) {
      const parsed = JSON.parse(args) as Json;
      calls.push({ op, args: parsed });
      const fn = o.ops?.[op];
      if (fn) return JSON.stringify(fn(parsed));
      if (op === 'ledger.head') return JSON.stringify({ head: o.ledger?.length ?? 0 });
      if (op === 'ledger.read') {
        const { from, backward, limit } = parsed as { from: number; backward: boolean; limit: number };
        const all = o.ledger ?? [];
        const start = from <= 0 ? all.length : from;
        const out = backward ? all.filter((e) => e.index <= start).reverse() : all.filter((e) => e.index >= start);
        return JSON.stringify({ entries: out.slice(0, limit) });
      }
      if (op === 'llm.text') return JSON.stringify({ text: 'a summary' });
      return '{}';
    },
    log() {},
    journal() {},
  };
  return { host, effects, calls };
}

const wire = (seq: number, kind: string, payload: Json, from = '') => ({
  seq,
  id: `m${seq}`,
  kind,
  from,
  payload,
  deliverAt: '2026-10-04T12:00:00Z',
  createdAt: '2026-10-04T12:00:00Z',
  traceContext: '',
});

describe('actor()', () => {
  it('is a function over state and a batch: receive runs, its state is what commits', async () => {
    let seen: ActorMessage[] = [];
    const counter = actor('counter', {
      state: { n: 0 },
      receive(ctx, batch) {
        seen = batch;
        ctx.state.n += batch.length;
        ctx.emit('count', { n: ctx.state.n });
      },
    });
    expect(isActorDef(counter)).toBe(true);
    const b = bundle({ app: 'seed', roots: [counter] , session: { exposed: [counter] } });
    expect(b.manifest().agents['counter']).toEqual({ kind: 'actor', modules: {}, initial_state: { n: 0 } });

    const { host, effects } = fakeHost({ state: { n: 2 } });
    const act = b.activate<'actor'>('counter', host);
    expect(act.kind).toBe('actor');
    const out = JSON.parse(await act.receive(JSON.stringify([{ ...wire(1, 'user_msg', { text: 'hi' }), speaker: { participant: 'p1', role: 'player' } }, wire(2, 'child_report', { text: 'done' }, 'c-1')])));
    expect(out).toEqual({ state: { n: 4 } });
    expect(effects).toEqual([{ kind: 'emit', payload: { kind: 'count', payload: { n: 4 } } }]);
    expect(seen.map((m) => [m.type, m.from, m.sender])).toEqual([
      ['user_msg', '', { principal: 'participant', participant: 'p1', role: 'player' }],
      ['child_report', 'c-1', { principal: 'actor', actor: 'c-1' }],
    ]);
  });

  it('reads a delivered entry with the binding that brought it, and narrows bodies by type', async () => {
    const texts: string[] = [];
    let via: unknown;
    const listener = actor('listener', {
      receive(_ctx, batch) {
        for (const m of batch) {
          if (isMessage(m, 'user_msg')) texts.push(m.body.text);
          if (m.type === 'reply') via = m.via;
        }
      },
    });
    const { host } = fakeHost();
    await bundle({ app: 'x', roots: [listener] , session: { exposed: [listener] } }).activate<'actor'>('listener', host).receive(JSON.stringify([
      wire(1, 'user_msg', { text: 'hello' }),
      { ...wire(2, 'reply', { text: 'The ice groans.' }, 'table-1'), via: { made: 'definition', entry: 'outbox', sourceUrn: 'rpg:table:1' } },
    ]));
    expect(texts).toEqual(['hello']);
    expect(via).toEqual({ made: 'definition', entry: 'outbox', sourceUrn: 'rpg:table:1' });
  });

  it('reads the artifacts a user message references, typed by isMessage', async () => {
    const refs: string[][] = [];
    const reader = actor('reader', {
      receive(_ctx, batch) {
        for (const m of batch) {
          if (isMessage(m, 'user_msg')) {
            const named: string[] | undefined = m.body.artifacts;
            refs.push(named ?? []);
          }
        }
      },
    });
    const { host } = fakeHost();
    await bundle({ app: 'x', roots: [reader] , session: { exposed: [reader] } }).activate<'actor'>('reader', host).receive(JSON.stringify([
      wire(1, 'user_msg', { text: 'read this', artifacts: ['art_a', 'art_b'] }),
      wire(2, 'user_msg', { text: 'no refs' }),
    ]));
    expect(refs).toEqual([['art_a', 'art_b'], []]);
  });

  it('sends to an address, later, and emits for one participant', async () => {
    const a = actor('a', {
      receive(ctx) {
        ctx.send(ctx.self, 'tick', { n: 1 }, { in: '5m' });
        ctx.send('c-1', 'task', { q: 'x' }, { at: new Date('2026-10-04T13:00:00Z') });
        ctx.emit('whisper', { text: 'psst' }, { for: 'p1' });
        expect(() => ctx.send('c-1', 'task', {}, { at: 'whenever' })).toThrow(/not an instant/);
      },
    });
    const { host, effects } = fakeHost();
    await bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate<'actor'>('a', host).receive('[]');
    expect(effects).toEqual([
      { kind: 'send', payload: { to: 'a1', kind: 'tick', payload: { n: 1 }, in: '5m' } },
      { kind: 'send', payload: { to: 'c-1', kind: 'task', payload: { q: 'x' }, at: '2026-10-04T13:00:00.000Z' } },
      { kind: 'emit', payload: { kind: 'whisper', payload: { text: 'psst' }, for: 'p1' } },
    ]);
  });

  it('records a call once, and on resume returns the recorded result without running it', async () => {
    let runs = 0;
    const summarizer = actor('summarizer', {
      async receive(ctx) {
        const text = await ctx.call('summarize', async () => {
          runs++;
          return ctx.llm.text('summarize the evening');
        });
        ctx.emit('recap', { text });
      },
    });
    const b = bundle({ app: 'x', roots: [summarizer] , session: { exposed: [summarizer] } });

    const first = fakeHost();
    await b.activate<'actor'>('summarizer', first.host).receive('[]');
    expect(runs).toBe(1);
    expect(first.calls.map((c) => c.op)).toEqual(['llm.text', 'record']);
    expect(first.calls[1]!.args).toEqual({ name: 'summarize', result: 'a summary' });

    // The node crashed after the call committed: the resumed turn replays it.
    const resumed = fakeHost({ recorded: [{ name: 'summarize', result: 'a summary' }] });
    await b.activate<'actor'>('summarizer', resumed.host).receive('[]');
    expect(runs).toBe(1); // fn did not run again
    expect(resumed.calls).toEqual([]);
    expect(resumed.effects.filter((e) => e.kind === 'emit')).toEqual([{ kind: 'emit', payload: { kind: 'recap', payload: { text: 'a summary' } } }]);
  });

  it('declares what a call counts on the meter: asked before it runs, committed with its result', async () => {
    const looker = actor('looker', {
      async receive(ctx) {
        await ctx.call('lookup', () => 'found', { meter: { api_calls: 1 } });
      },
    });
    const b = bundle({ app: 'x', roots: [looker] , session: { exposed: [looker] } });
    const h = fakeHost();
    await b.activate<'actor'>('looker', h.host).receive('[]');
    expect(h.effects.filter((e) => e.kind === 'replay')).toEqual([{ kind: 'replay', payload: { name: 'lookup', meter: { api_calls: 1 }, label: 'lookup#1' } }]);
    expect(h.calls.map((c) => c.args)).toEqual([{ name: 'lookup', meter: { api_calls: 1 }, result: 'found' }]);

    const bad = actor('bad', {
      async receive(ctx) {
        await ctx.call('lookup', () => 'found', { meter: { api_calls: 1.5 } });
      },
    });
    await expect(bundle({ app: 'y', roots: [bad] , session: { exposed: [bad] } }).activate<'actor'>('bad', fakeHost().host).receive('[]')).rejects.toThrow(/whole count/);
  });

  it('spawns with addresses and wants, subscribes, and sets a label', async () => {
    const worker = actor('worker', { receive() {} });
    const boss = actor('boss')
      .subagents(worker)
      .labels({ phase: { type: 'string', mutable: true } })
      .receive((ctx) => {
        const child = ctx.spawn(worker, { task: 'dig' }, { name: 'digger', addresses: ['sib-1'], wants: ['reply', 'found'] });
        expect(child).toEqual({ id: 'child-1', name: 'worker-1' });
        ctx.subscribe(child.id, ['found']);
        ctx.setLabel('phase', 'digging');
        expect(ctx.session.labels['phase']).toBe('digging');
        expect(ctx.subagents.templates).toEqual(['worker']);
      });
    const b = bundle({ app: 'x', roots: [boss] , session: { exposed: [boss] } });
    expect([...b.agents.keys()]).toEqual(['boss', 'worker']);
    const { host, effects } = fakeHost();
    await b.activate<'actor'>('boss', host).receive('[]');
    expect(effects).toEqual([
      { kind: 'spawn', payload: { template: 'worker', args: { task: 'dig' }, name: 'digger', addresses: ['sib-1'], wants: ['reply', 'found'] } },
      { kind: 'subscribe', payload: { source: { kind: 'actor', actor: 'child-1' }, types: ['found'] } },
      { kind: 'setLabel', payload: { key: 'phase', value: 'digging' } },
    ]);
  });

  it('spawns an exposed child: its replies go to the clients as its own', async () => {
    const worker = agent('worker', { instructions: 'dig' });
    const boss = actor('boss')
      .subagents(worker)
      .receive((ctx) => {
        ctx.spawn(worker, { task: 'dig' }, { name: 'digger', expose: true, wants: ['found'] });
        ctx.spawn(worker, { task: 'rest' }, { name: 'rester', expose: false });
        expect(() => ctx.spawn(worker, {}, { expose: 'yes' as never })).toThrow(/expose is true or false/);
      });
    const { host, effects } = fakeHost();
    await bundle({ app: 'x', roots: [boss] , session: { exposed: [boss] } }).activate<'actor'>('boss', host).receive('[]');
    expect(effects).toEqual([
      { kind: 'spawn', payload: { template: 'worker', args: { task: 'dig' }, name: 'digger', wants: ['found'], expose: true } },
      { kind: 'spawn', payload: { template: 'worker', args: { task: 'rest' }, name: 'rester' } },
    ]);
  });

  it('closes a child by its address, its handle or its name', async () => {
    const worker = actor('worker', { receive() {} });
    const boss = actor('boss')
      .subagents(worker)
      .receive((ctx) => {
        const child = ctx.spawn(worker, { task: 'dig' });
        ctx.close(child);
        ctx.close('child-7');
        ctx.close('digger');
        expect(() => ctx.close('')).toThrow(/close\(child\): child is a child's address, its handle or its name/);
        expect(() => ctx.close({ id: 3 } as never)).toThrow(/close\(child\)/);
      });
    const { host, effects } = fakeHost();
    await bundle({ app: 'x', roots: [boss] , session: { exposed: [boss] } }).activate<'actor'>('boss', host).receive('[]');
    expect(effects.filter((e) => e.kind === 'close')).toEqual([
      { kind: 'close', payload: { child: 'child-1' } },
      { kind: 'close', payload: { child: 'child-7' } },
      { kind: 'close', payload: { child: 'digger' } },
    ]);
  });

  it('subscribes to a source by kind: an actor and its subtree, a root definition, the forest, the session', async () => {
    const scout = actor('scout', { receive() {} });
    const watcher = actor('watcher').receive((ctx) => {
      ctx.subscribe({ actor: 'kid-1', descendants: true }, ['found']);
      ctx.subscribe({ definition: scout, descendants: true });
      ctx.subscribe({ definition: 'scout' }, ['reply']);
      ctx.subscribe({ forest: true }, ['park']);
      ctx.subscribe({ session: true }, ['participant_joined']);
    });
    const { host, effects } = fakeHost();
    await bundle({ app: 'x', roots: [watcher, scout] , session: { exposed: [watcher, scout] } }).activate<'actor'>('watcher', host).receive('[]');
    expect(effects).toEqual([
      { kind: 'subscribe', payload: { source: { kind: 'actor', actor: 'kid-1', descendants: true }, types: ['found'] } },
      { kind: 'subscribe', payload: { source: { kind: 'definition', definition: 'scout', descendants: true }, types: [] } },
      { kind: 'subscribe', payload: { source: { kind: 'definition', definition: 'scout' }, types: ['reply'] } },
      { kind: 'subscribe', payload: { source: { kind: 'forest' }, types: ['park'] } },
      { kind: 'subscribe', payload: { source: { kind: 'session' }, types: ['participant_joined'] } },
    ]);
  });

  it('refuses a source that names nothing it can watch', async () => {
    const helper = actor('helper', { receive() {} });
    const tries: Array<[string, unknown]> = [
      ['empty', ''],
      ['two kinds', { actor: 'a1', forest: true }],
      ['not a root', { definition: 'helper' }],
      ['forest not true', { forest: 'yes' }],
      ['session with descendants', { session: true, descendants: true }],
    ];
    const refused: string[] = [];
    const watcher = actor('watcher')
      .subagents(helper)
      .receive((ctx) => {
        for (const [what, source] of tries) {
          try {
            ctx.subscribe(source as never);
          } catch (e) {
            refused.push(what + ': ' + String(e));
          }
        }
      });
    const { host, effects } = fakeHost();
    await bundle({ app: 'x', roots: [watcher] , session: { exposed: [watcher] } }).activate<'actor'>('watcher', host).receive('[]');
    expect(effects).toEqual([]);
    expect(refused).toHaveLength(tries.length);
    expect(refused[2]).toMatch(/not a root definition/);
  });

  it('reads its own ledger forward and backward with for await', async () => {
    const entry = (index: number): LedgerEntry => ({ index, kind: 'received', type: 'user_msg', body: { n: index }, from: '', to: 'a1', at: '', epoch: 1, step: 1 });
    const ledger = Array.from({ length: 250 }, (_, i) => entry(i + 1));
    const fwd: number[] = [];
    const back: number[] = [];
    let head = 0;
    const reader = actor('reader', {
      async receive(ctx) {
        head = await ctx.ledger.head();
        for await (const e of ctx.ledger.from(240)) fwd.push(e.index);
        for await (const e of ctx.ledger.back(3)) back.push(e.index);
        let n = 0;
        for await (const _ of ctx.ledger.from()) n++;
        fwd.push(n);
      },
    });
    const { host } = fakeHost({ ledger });
    await bundle({ app: 'x', roots: [reader] , session: { exposed: [reader] } }).activate<'actor'>('reader', host).receive('[]');
    expect(head).toBe(250);
    expect(fwd).toEqual([240, 241, 242, 243, 244, 245, 246, 247, 248, 249, 250, 250]);
    expect(back).toEqual([3, 2, 1]);
  });

  it('declares only what makes sense without a loop', () => {
    const a = actor('a', { receive() {} }) as unknown as Record<string, unknown>;
    for (const m of ['tools', 'tool', 'skills', 'docs', 'context', 'prompts', 'hooks']) expect(a[m]).toBeUndefined();
    expect(() => actor('a', { instructions: 'think' } as never)).toThrow(/unknown config "instructions"/);
    expect(() => actor('a b')).toThrow(/must be non-empty and contain no whitespace/);
    expect(() => actor('a').use({ name: 'm', tools: [{ name: 't', description: 'd', params: { type: 'object' }, handler: () => null }] })).toThrow(/only an agent's loop runs/);
    expect(() => bundle({ app: 'x', roots: [actor('quiet')] , session: { exposed: [actor('quiet')] } })).toThrow(/actor quiet has no receive/);
  });
});

describe('agent() is an actor whose receive is the loop', () => {
  it('shares the definition core and keeps its hooks', async () => {
    const front = agent('front', { instructions: 'be brief' }).hooks({ beforeTurn: (ctx) => ctx.answer('hi') });
    expect(front.kind).toBe('agent');
    expect(front.handler).toBe(loopReceive);
    expect(isActorDef(front)).toBe(false);
    const b = bundle({ app: 'x', roots: [front, actor('tally', { receive() {} })] , session: { exposed: [front, actor('tally', { receive() {} })] } });
    expect(b.manifest().agents['front']).toEqual({ instructions: 'be brief', modules: {} });
    const { host, effects } = fakeHost();
    const act = b.activate('front', host);
    expect(act.kind).toBe('agent');
    expect(JSON.parse(await act.receive(phase('turn', '[]')))).toEqual({});
    expect(effects).toEqual([{ kind: 'emit', payload: { kind: 'reply', payload: { text: 'hi' } } }]);
  });
});

describe('a root that ends its own session (docs/model.md §7.5)', () => {
  it('declares it on the definition, a root only, and the manifest carries it', () => {
    const helper = actor('helper', { receive() {} });
    const desk = actor('desk', { endsSession: true, receive() {} }).subagents(helper);
    const host = agent('host', { instructions: 'run it', endsSession: true });
    const guest = agent('guest', { instructions: 'play' });
    const m = bundle({ app: 'x', roots: [desk, host, guest] , session: { exposed: [desk, host, guest] } }).manifest();
    expect(m.agents['desk']!.ends_session).toBe(true);
    expect(m.agents['host']!.ends_session).toBe(true);
    expect(m.agents['guest']!.ends_session).toBeUndefined();
    expect(m.agents['helper']!.ends_session).toBeUndefined();

    const child = actor('child', { endsSession: true, receive() {} });
    expect(() => bundle({ app: 'x', roots: [actor('boss', { receive() {} }).subagents(child)] , session: { exposed: [actor('boss', { receive() {} }).subagents(child)] } })).toThrow(/only a root may end its session/);
    expect(() => actor('a', { endsSession: 'yes' as never })).toThrow(/endsSession is true or false/);
    expect(() => agent('a', { endsSession: 1 as never })).toThrow(/endsSession is true or false/);
  });

  it('stages endSession with the outcome it states; the host checks the declaration', async () => {
    const desk = actor('desk', {
      endsSession: true,
      receive(ctx) {
        ctx.endSession({ summary: 'ticket filed' });
        ctx.endSession();
        expect(() => ctx.endSession([] as never)).toThrow(/outcome is/);
      },
    });
    const { host, effects } = fakeHost();
    await bundle({ app: 'x', roots: [desk] , session: { exposed: [desk] } }).activate<'actor'>('desk', host).receive('[]');
    expect(effects).toEqual([
      { kind: 'endSession', payload: { outcome: { summary: 'ticket filed' } } },
      { kind: 'endSession', payload: {} },
    ]);
  });

  it('stages endSession naming a successor: the next session\'s inputs and labels (docs/model.md §2.1)', async () => {
    const desk = actor('desk', {
      endsSession: true,
      receive(ctx) {
        ctx.endSession({ summary: 'chapter one', successor: { params: { chapter: 2 }, labels: { arc: 'two' } } });
      },
    });
    const { host, effects } = fakeHost();
    await bundle({ app: 'x', roots: [desk] , session: { exposed: [desk] } }).activate<'actor'>('desk', host).receive('[]');
    expect(effects).toEqual([
      { kind: 'endSession', payload: { outcome: { summary: 'chapter one', successor: { params: { chapter: 2 }, labels: { arc: 'two' } } } } },
    ]);
  });

  it('tells the steps cap\'s notice from any other cap_reached', () => {
    const msg = (type: string, body: Json) => ({ id: 'm', seq: 1, type, body, from: '', sender: { kind: 'kernel' }, at: '' }) as unknown as ActorMessage<unknown>;
    expect(isStepsCap(msg('cap_reached', { counter: 'steps', scope: 'session', at: 200, spent: 200, action: 'tell' }))).toBe(true);
    expect(isStepsCap(msg('cap_reached', { counter: 'cost_micros', scope: 'session', at: 9, spent: 9, action: 'notify' }))).toBe(false);
    expect(isStepsCap(msg('cap_reached', { counter: 'steps', scope: 'subtree', at: 9, spent: 9, action: 'notify' }))).toBe(false);
    expect(isStepsCap(msg('user_msg', { text: 'steps' }))).toBe(false);
  });
});
