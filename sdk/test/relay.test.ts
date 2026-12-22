import { describe, expect, it } from 'vitest';

import { actor, agent, bundle, isRelayDef, relay } from '../src/index';
import type { RelayMessage } from '../src/index';
import type { EffectKind, Host, HostOp } from '../src/runtime';
import type { Json, LedgerEntry } from '../src/index';

interface FakeOptions {
  id?: string;
  urn?: string;
  name?: string;
  parentId?: string;
  state?: Json;
  ledger?: LedgerEntry[];
}

/** A host that records the effects a receive stages. */
function fakeHost(o: FakeOptions = {}) {
  const effects: { kind: EffectKind; payload: Json }[] = [];
  const calls: { op: HostOp; args: Json }[] = [];
  const host: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: o.id ?? 'r1', urn: o.urn ?? 'app:lobby:1', name: o.name ?? 'lobby', parentId: o.parentId ?? '', status: 'running', phase: '', state: o.state ?? {} }),
    participants: JSON.stringify([{ id: 'p1', role: 'customer', present: true }, { id: 'p2', role: 'employee', present: true }]),
    effect(kind, payload) {
      effects.push({ kind, payload: JSON.parse(payload) as Json });
      if (kind === 'inbox') return JSON.stringify({ refuse: ['customer'] });
      return '{}';
    },
    async call(op, args) {
      calls.push({ op, args: JSON.parse(args) as Json });
      if (op === 'ledger.read') {
        const { from, limit } = JSON.parse(args) as { from: number; limit: number };
        return JSON.stringify({ entries: (o.ledger ?? []).filter((e) => e.index >= from).slice(0, limit) });
      }
      if (op === 'loop') return JSON.stringify({ reply: null, streamed: false, ran: true });
      return '{}';
    },
    log() {},
    journal() {},
  };
  return { host, effects, calls };
}

const at = '2026-11-06T12:00:00Z';
const post = (seq: number, payload: Json, speaker = { participant: 'p1', role: 'customer' }) => ({
  seq, id: `m${seq}`, kind: 'user_msg', from: '', payload, speaker, deliverAt: at, createdAt: at, traceContext: '',
});
const sent = (seq: number, type: string, body: Json, from: string, fromDefinition?: string) => ({
  seq, id: `m${seq}`, kind: type, from, payload: body, deliverAt: at, createdAt: at, traceContext: '', ...(fromDefinition ? { fromDefinition } : {}),
});

const coach = agent('coach', { instructions: 'Keep a summary of what you hear.' });
const lobbyDef = () =>
  relay('lobby', {
    roles: ['customer', 'employee'],
    messages: {
      text: {},
      note: { for: { role: 'employee' } },
      whisper: { for: { participant: 'to' } },
    },
    readers: [coach],
    writers: [coach],
  });

const participants = { customer: { max: 2, principal: true }, employee: { max: 3 } };
const app = (lobby = lobbyDef()) => bundle({ app: 'relay', roots: [lobby, coach], session: { roles: participants, exposed: [lobby] } });

const emits = (effects: { kind: EffectKind; payload: Json }[]) => effects.filter((e) => e.kind === 'emit').map((e) => e.payload);

describe('relay()', () => {
  it('is an actor definition the manifest flags, with its kinds, its readers wiretapped and its writers on a peer edge', () => {
    const lobby = lobbyDef();
    expect(isRelayDef(lobby)).toBe(true);
    expect(lobby.kind).toBe('actor');
    expect(lobby.participantRoles).toEqual(['customer', 'employee']);
    const m = app(lobby).manifest();
    expect(m.agents['lobby']).toEqual({
      kind: 'actor',
      relay: true,
      relay_kinds: { text: {}, note: { for: [{ role: 'employee' }] }, whisper: { for: [{ participant: 'to' }] } },
      modules: {},
      participants: ['customer', 'employee'],
    });
    expect(m.agents['coach']!.modules['wiretap']).toEqual({ source: 'lobby', outbound: ['text', 'note', 'whisper'] });
    expect(m.peers).toEqual([{ from: 'coach', to: 'lobby' }]);
  });

  it('keeps every capability of an actor after it', () => {
    const lobby = lobbyDef().wake('chat').labels({ topic: { type: 'string', mutable: true } });
    expect(isRelayDef(lobby)).toBe(true);
    const m = app(lobby as never).manifest();
    expect(Object.keys(m.agents['lobby']!.modules).sort()).toEqual(['labels', 'wake']);
    expect(m.agents['lobby']!.relay).toBe(true);
    expect(() => (lobby as unknown as { receive: (f: unknown) => unknown }).receive(() => {})).toThrow(/receive is the SDK's/);
  });

  it('refuses a kind of the platform, an undeclared hook, and readers or writers the wiring cannot reach', () => {
    expect(() => relay('r', { messages: { reply: {} } })).toThrow(/platform's kind/);
    expect(() => relay('r', { messages: {} })).toThrow(/at least one kind/);
    expect(() => relay('r', { messages: { text: { for: { role: 'Staff' } } } })).toThrow(/not a role name/);
    expect(() => relay('r', { messages: { text: {} } }).hooks({ onPost: () => {} } as never)).toThrow(/unknown hook/);
    const child = relay('breakout', { messages: { text: {} }, readers: [coach] });
    const desk = actor('desk', { receive() {} }).subagents(child);
    expect(() => bundle({ app: 'x', roots: [desk, coach] , session: { exposed: [desk, coach] } })).toThrow(/has readers, so it is a root/);
    const tapped = agent('tapped', { instructions: 'x' }).wiretap('desk');
    expect(() => bundle({ app: 'x', roots: [relay('r', { messages: { text: {} }, readers: [tapped] }), tapped, desk] , session: { exposed: [relay('r', { messages: { text: {} }, readers: [tapped] }), tapped, desk] } })).toThrow(/a reader taps one source/);
  });

  it('may be a child that admits roles, which a plain actor child may not', () => {
    const breakout = relay('breakout', { roles: ['customer', 'employee'], messages: { text: {} } });
    const desk = actor('desk', { receive() {} }).subagents(breakout);
    const m = bundle({ app: 'x', roots: [desk], session: { roles: participants } }).manifest();
    expect(m.agents['breakout']).toMatchObject({ relay: true, participants: ['customer', 'employee'] });
    const plain = actor('plain', { receive() {} }).participants(['customer']);
    expect(() => bundle({ app: 'x', roots: [actor('d', { receive() {} }).subagents(plain)], session: { roles: participants } })).toThrow(/only a root talks to participants/);
  });

  it('re-emits each kind to its declared audience, with who said it and the message it was', async () => {
    const { host, effects } = fakeHost();
    const out = JSON.parse(await app().activate<'actor'>('lobby', host).receive(JSON.stringify([
      post(1, { kind: 'text', text: 'hello' }),
      post(2, { kind: 'note', text: 'vip' }, { participant: 'p2', role: 'employee' }),
      post(3, { kind: 'whisper', text: 'psst', to: 'p2' }),
      post(4, { text: 'no kind: the first declared' }),
      post(5, { kind: 'shout', text: 'undeclared: dropped' }),
      post(6, { kind: 'whisper', text: 'nobody named: nobody' }),
      sent(7, 'note', { text: 'from the coach' }, 'c1', 'coach'),
    ])));
    expect(out).toEqual({ state: {} });
    const p1 = { participant: 'p1', role: 'customer' };
    expect(emits(effects)).toEqual([
      { kind: 'text', payload: { text: 'hello', from: p1, message_id: 'm1', message_pos: 1 }, },
      { kind: 'note', payload: { text: 'vip', from: { participant: 'p2', role: 'employee' }, message_id: 'm2', message_pos: 2 }, for_role: 'employee' },
      { kind: 'whisper', payload: { text: 'psst', to: 'p2', from: p1, message_id: 'm3', message_pos: 3 }, for: 'p2' },
      { kind: 'text', payload: { text: 'no kind: the first declared', from: p1, message_id: 'm4', message_pos: 4 } },
      { kind: 'note', payload: { text: 'from the coach', from: { actor: 'c1', definition: 'coach' }, message_id: 'm7', message_pos: 7 }, for_role: 'employee' },
    ]);
    expect(effects.some((e) => e.kind === 'heard')).toBe(false);
  });

  it('runs its hooks in order per message: admit, audience, present, the emit, onMessage', async () => {
    const order: string[] = [];
    const lobby = lobbyDef().hooks({
      admit: (_ctx, m) => {
        order.push(`admit ${m.id}`);
        return m.body['text'] !== 'drop me' && m.kind !== 'shout' ? true : m.kind === 'shout';
      },
      audience: (_ctx, m) => {
        order.push(`audience ${m.id}`);
        return m.kind === 'shout' ? { role: 'employee' } : 'everyone';
      },
      present: (_ctx, m): RelayMessage => {
        order.push(`present ${m.id}`);
        return { ...m, body: { ...m.body, text: String(m.body['text']).toUpperCase() } };
      },
      onMessage: (ctx, m) => {
        order.push(`onMessage ${m.id} after ${emits(effects).length} emits`);
        if (m.body['text'] === 'close it') ctx.refuse(['customer']);
      },
    });
    const { host, effects } = fakeHost();
    await app(lobby).activate<'actor'>('lobby', host).receive(JSON.stringify([
      post(1, { kind: 'text', text: 'drop me' }),
      post(2, { kind: 'shout', text: 'taken by admit' }),
      post(3, { kind: 'text', text: 'close it' }),
    ]));
    expect(order).toEqual([
      'admit m1',
      'admit m2', 'audience m2', 'present m2', 'onMessage m2 after 1 emits',
      'admit m3', 'audience m3', 'present m3', 'onMessage m3 after 2 emits',
    ]);
    expect(emits(effects)).toEqual([
      { kind: 'shout', payload: { text: 'TAKEN BY ADMIT', from: { participant: 'p1', role: 'customer' }, message_id: 'm2', message_pos: 2 }, for_role: 'employee' },
      { kind: 'text', payload: { text: 'CLOSE IT', from: { participant: 'p1', role: 'customer' }, message_id: 'm3', message_pos: 3 } },
    ]);
    expect(effects.filter((e) => e.kind === 'inbox')).toHaveLength(1);
  });

  it("drops a message whose audience is nobody, and onMessage still sees it", async () => {
    const seen: string[] = [];
    const lobby = lobbyDef().hooks({ audience: () => 'nobody', onMessage: (_c, m) => void seen.push(m.id) });
    const { host, effects } = fakeHost();
    await app(lobby).activate<'actor'>('lobby', host).receive(JSON.stringify([post(1, { kind: 'text', text: 'x' })]));
    expect(emits(effects)).toEqual([]);
    expect(seen).toEqual(['m1']);
  });

  it('re-emits to a list audience once per member, each with its own for and the same body; a duplicate once; the poster never', async () => {
    const lobby = lobbyDef().hooks({
      audience: (_ctx, m) =>
        m.body['text'] === 'empty' ? [] : [{ participant: 'p2' }, { role: 'employee' }, { participant: 'p2' }, { participant: 'p1' }, { role: 'employee' }],
    });
    const { host, effects } = fakeHost();
    await app(lobby).activate<'actor'>('lobby', host).receive(JSON.stringify([
      post(1, { kind: 'text', text: 'to the members' }),
      post(2, { kind: 'text', text: 'empty' }),
    ]));
    const body = { text: 'to the members', from: { participant: 'p1', role: 'customer' }, message_id: 'm1', message_pos: 1 };
    expect(emits(effects)).toEqual([
      { kind: 'text', payload: body, for: 'p2' },
      { kind: 'text', payload: body, for_role: 'employee' },
    ]);
  });

  it('refuses an audience list that is not one, or names a role the relay does not declare', async () => {
    const answering = (a: unknown) => lobbyDef().hooks({ audience: () => a as never });
    for (const [a, re] of [
      [[{ role: 'staff' }], /role "staff" is not one of the relay's roles \(customer, employee\)/],
      [{ role: 'staff' }, /role "staff" is not one of the relay's roles/],
      [[{ role: 'employee' }, 'everyone'], /is not an audience/],
      [[{ participant: '' }], /is not an audience/],
      [[{ role: 'employee', participant: 'p1' }], /is not an audience/],
    ] as const) {
      const { host } = fakeHost();
      await expect(app(answering(a)).activate<'actor'>('lobby', host).receive(JSON.stringify([post(1, { kind: 'text', text: 'x' })]))).rejects.toThrow(re);
    }
    // declared: the shape at once; whether a role is the relay's and the bundle's is the linter's (relay/undeclared-role)
    expect(() => relay('r', { roles: ['customer'], messages: { text: { for: [{ role: 'customer' }, { role: 'Staff' }] } } })).toThrow(/messages\.text\.for\[1\]\.role: "Staff" is not a role name/);
    expect(() => relay('r', { roles: ['customer'], messages: { text: { for: [{ role: 'employee' }] } } })).not.toThrow();
    expect(() => relay('r', { messages: { text: { for: [{ role: 'a', participant: 'b' }] } } } as never)).toThrow(/\{ role \} or \{ participant/);
  });

  it('declares a kind for a list: the manifest carries it, and each message reaches each member it names', async () => {
    const lobby = relay('lobby', {
      roles: ['customer', 'employee'],
      messages: { text: {}, aside: { for: [{ role: 'employee' }, { participant: 'to' }, { participant: 'cc' }] }, hush: { for: [] } },
    });
    expect(app(lobby).manifest().agents['lobby']!.relay_kinds).toEqual({
      text: {}, aside: { for: [{ role: 'employee' }, { participant: 'to' }, { participant: 'cc' }] }, hush: { for: [] },
    });
    const { host, effects } = fakeHost();
    await app(lobby).activate<'actor'>('lobby', host).receive(JSON.stringify([
      post(1, { kind: 'aside', text: 'a', to: 'p3' }),
      post(2, { kind: 'hush', text: 'b' }),
    ]));
    const body = { text: 'a', to: 'p3', from: { participant: 'p1', role: 'customer' }, message_id: 'm1', message_pos: 1 };
    expect(emits(effects)).toEqual([
      { kind: 'aside', payload: body, for_role: 'employee' },
      { kind: 'aside', payload: body, for: 'p3' },
    ]);
  });

  it("counts messages, not entries, in a child's default summary", async () => {
    const terminate = { seq: 9, id: 'm9', kind: 'terminate', from: '', payload: { reason: 'terminated' }, deliverAt: at, createdAt: at, traceContext: '' };
    const breakout = relay('breakout', { messages: { text: {} } });
    const desk = actor('desk', { receive() {} }).subagents(breakout);
    const ledger: LedgerEntry[] = [
      { index: 1, kind: 'sent', type: 'text', body: { text: 'a', message_id: 'm1' }, from: 'r1', to: '', at, epoch: 1, step: 1 },
      { index: 2, kind: 'sent', type: 'text', body: { text: 'a', message_id: 'm1' }, from: 'r1', to: '', at, epoch: 1, step: 1 },
      { index: 3, kind: 'sent', type: 'text', body: { text: 'b', message_id: 'm2' }, from: 'r1', to: '', at, epoch: 1, step: 2 },
    ];
    const h = fakeHost({ parentId: 'd1', name: 'breakout', urn: 'x:breakout:1', ledger });
    await bundle({ app: 'x', roots: [desk], session: { exposed: [desk] } }).activate<'actor'>('breakout', h.host).receive(JSON.stringify([terminate]));
    expect(emits(h.effects)).toEqual([{ kind: 'child_report', payload: { text: JSON.stringify({ messages: 2, closed_at: at }), value: { messages: 2, closed_at: at } }, nobody: true }]);
  });

  it('reports to its parent when closed: the summary hook, or how many it re-emitted and when', async () => {
    const terminate = { seq: 9, id: 'm9', kind: 'terminate', from: '', payload: { reason: 'terminated' }, deliverAt: at, createdAt: at, traceContext: '' };
    const breakout = relay('breakout', { messages: { text: {} } });
    const desk = actor('desk', { receive() {} }).subagents(breakout);
    const b = bundle({ app: 'x', roots: [desk] , session: { exposed: [desk] } });
    const ledger: LedgerEntry[] = [
      { index: 1, kind: 'sent', type: 'text', body: { text: 'a', message_id: 'm1' }, from: 'r1', to: '', at, epoch: 1, step: 1 },
      { index: 2, kind: 'sent', type: 'text', body: { text: 'b', message_id: 'm2' }, from: 'r1', to: '', at, epoch: 1, step: 2 },
      { index: 3, kind: 'received', type: 'user_msg', body: {}, from: '', to: 'r1', at, epoch: 1, step: 2 },
    ];
    const plain = fakeHost({ parentId: 'd1', name: 'breakout', urn: 'x:breakout:1', ledger });
    await b.activate<'actor'>('breakout', plain.host).receive(JSON.stringify([terminate]));
    const value = { messages: 2, closed_at: at };
    expect(emits(plain.effects)).toEqual([{ kind: 'child_report', payload: { text: JSON.stringify(value), value }, nobody: true }]);

    const summed = bundle({ app: 'x', roots: [actor('desk', { receive() {} }).subagents(breakout.hooks({ summary: (ctx) => ({ said: ctx.state['n'] ?? 0 }) }))] , session: { exposed: [actor('desk', { receive() {} }).subagents(breakout.hooks({ summary: (ctx) => ({ said: ctx.state['n'] ?? 0 }) }))] } });
    const h = fakeHost({ parentId: 'd1', name: 'breakout', urn: 'x:breakout:1', state: { n: 3 } });
    await summed.activate<'actor'>('breakout', h.host).receive(JSON.stringify([terminate]));
    expect(emits(h.effects)).toEqual([{ kind: 'child_report', payload: { text: '{"said":3}', value: { said: 3 } }, nobody: true }]);

    // a root has no parent to report to
    const root = fakeHost();
    await app().activate<'actor'>('lobby', root.host).receive(JSON.stringify([terminate]));
    expect(emits(root.effects)).toEqual([]);
  });

  it('is spawned exposed unless the parent says expose: false, which goes on the wire for a relay alone', async () => {
    const breakout = relay('breakout', { messages: { text: {} } });
    const worker = actor('worker', { receive() {} });
    const desk = actor('desk', {
      receive(ctx) {
        ctx.spawn(breakout, {});
        ctx.spawn(breakout, {}, { expose: false });
        ctx.spawn(worker, {}, { expose: false });
      },
    }).subagents(breakout, worker);
    const h = fakeHost({ id: 'd1', name: 'desk' });
    await bundle({ app: 'x', roots: [desk] , session: { exposed: [desk] } }).activate<'actor'>('desk', h.host).receive('[]');
    expect(h.effects.filter((e) => e.kind === 'spawn').map((e) => e.payload)).toEqual([
      { template: 'breakout', args: {} },
      { template: 'breakout', args: {}, expose: false },
      { template: 'worker', args: {} },
    ]);
  });

  it('hands the boot input to its boot hook', async () => {
    let input: Json = null;
    const breakout = relay('breakout', { messages: { text: {} } }).hooks({ boot: (ctx, i) => { input = i; ctx.state['members'] = (i as { members: Json }).members; } });
    const b = bundle({ app: 'x', roots: [actor('desk', { receive() {} }).subagents(breakout)] , session: { exposed: [actor('desk', { receive() {} }).subagents(breakout)] } });
    const h = fakeHost({ parentId: 'd1', name: 'breakout' });
    const out = JSON.parse(await b.activate<'actor'>('breakout', h.host).receive(JSON.stringify([{ seq: 1, id: 'b', kind: 'boot', from: 'd1', payload: { members: ['p1', 'p2'] }, deliverAt: at, createdAt: at, traceContext: '' }])));
    expect(input).toEqual({ members: ['p1', 'p2'] });
    expect(out).toEqual({ state: { members: ['p1', 'p2'] } });
  });
});

describe('a reader of a relay', () => {
  const tap = (seq: number, kind: string, from: Json) => ({
    seq, id: `bind:t:${seq}`, kind, from: 'r1', payload: { text: 'x', from, message_id: `m${seq}`, message_pos: seq },
    deliverAt: at, createdAt: at, traceContext: '', via: { made: 'definition', entry: 'outbox', pos: seq, sourceUrn: 'relay:lobby:1' },
  });

  it('never hears its own words back: its sends re-emitted are consumed unseen', async () => {
    const seen: string[] = [];
    const listening = agent('coach', { instructions: 'x' }).hooks({ beforeTurn: (ctx) => void seen.push(...ctx.messages.map((m) => `${m.kind}:${(m.payload as { pos?: number }).pos}`)) });
    const lobby = relay('lobby', { messages: { text: {} }, readers: [listening], writers: [listening] });
    const b = bundle({ app: 'relay', roots: [lobby, listening] , session: { exposed: [lobby, listening] } });
    const h = fakeHost({ id: 'c1', name: 'coach', urn: 'relay:coach:1' });
    await b.activate('coach', h.host).receive(JSON.stringify([tap(1, 'text', { participant: 'p1', role: 'customer' }), tap(2, 'text', { actor: 'c1', definition: 'coach' })]));
    expect(seen).toEqual(['wiretap:1']);
    const loop = h.calls.find((c) => c.op === 'loop')!.args as { messages: { payload: { pos: number } }[] };
    expect(loop.messages.map((m) => m.payload.pos)).toEqual([1]);

    // a batch of nothing but its own echoes runs nothing
    const only = fakeHost({ id: 'c1', name: 'coach', urn: 'relay:coach:1' });
    expect(await b.activate('coach', only.host).receive(JSON.stringify([tap(3, 'text', { actor: 'c1', definition: 'coach' })]))).toBe('{}');
    expect(only.calls).toEqual([]);
    expect(only.effects).toEqual([]);
  });
});

describe('emit for a role', () => {
  it('addresses every participant in a role, from an actor and from an agent alike', async () => {
    const a = actor('a', {
      receive(ctx) {
        ctx.emit('note', { text: 'staff' }, { for: { role: 'employee' } });
        ctx.emit('whisper', { text: 'psst' }, { for: { participant: 'p1' } });
        expect(() => ctx.emit('x', {}, { for: { role: '' } })).toThrow(/participant id, \{ participant \} or \{ role \}/);
      },
    });
    const h = fakeHost();
    await bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate<'actor'>('a', h.host).receive('[]');
    expect(emits(h.effects)).toEqual([
      { kind: 'note', payload: { text: 'staff' }, for_role: 'employee' },
      { kind: 'whisper', payload: { text: 'psst' }, for: 'p1' },
    ]);

    const g = agent('g', { instructions: 'x' }).hooks({ beforeTurn: (ctx) => { ctx.emit('note', { text: 'staff' }, { for: { role: 'employee' } }); } });
    const gh = fakeHost({ id: 'g1', name: 'g' });
    await bundle({ app: 'x', roots: [g] , session: { exposed: [g] } }).activate('g', gh.host).receive(JSON.stringify([post(1, { text: 'hi' })]));
    expect(emits(gh.effects)).toEqual([{ kind: 'note', payload: { text: 'staff' }, for_role: 'employee' }]);
  });
});
