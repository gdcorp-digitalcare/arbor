// A typed final reply (docs/scripting.md "A typed reply"): `.reply(schema, { retries })` declares
// the JSON Schema of what the agent finally says; the manifest carries it (agents[name].reply),
// the loop holds the model to it, and the reply the hooks see and emit is { text, value }.
import { describe, expect, expectTypeOf, it } from 'vitest';

import { agent, bundle, extend } from '../src/index';
import type { EffectKind, Host, HostOp } from '../src/runtime';
import type { Json, JsonObject, Message } from '../src/types';

const triage = {
  type: 'object',
  properties: { category: { enum: ['billing', 'bug', 'other'] }, urgency: { type: 'integer' } },
  required: ['category', 'urgency'],
};

type Triage = { category: 'billing' | 'bug' | 'other'; urgency: number };

function fakeHost(ops: Partial<Record<HostOp, (args: Json) => Json>> = {}) {
  const effects: { kind: EffectKind; payload: Json }[] = [];
  const logs: { level: string; msg: string }[] = [];
  const host: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'a1', urn: 'desk:desk:1', name: 'desk', parentId: '', status: 'running', phase: '', state: {} }),
    effect(kind, payload) {
      if (kind !== 'journalFirst') effects.push({ kind, payload: JSON.parse(payload) as Json });
      return '{}';
    },
    async call(op, args) {
      const fn = ops[op];
      if (fn) return JSON.stringify(fn(JSON.parse(args) as Json));
      if (op === 'loop') return JSON.stringify({ reply: null, streamed: false });
      return '{}';
    },
    log(level, msg) {
      logs.push({ level, msg });
    },
    journal() {},
  };
  return { host, effects, logs };
}

const user = (text: string): Message<'user_msg'> => ({
  seq: 1, id: 'm1', kind: 'user_msg', from: '', payload: { text }, deliverAt: '2026-01-01T00:00:00Z', createdAt: '2026-01-01T00:00:00Z', traceContext: '',
});

const replies = (effects: { kind: EffectKind; payload: Json }[]) =>
  effects.filter((e) => e.kind === 'emit' && (e.payload as JsonObject)['kind'] === 'reply').map((e) => (e.payload as JsonObject)['payload']);

const loopSaid = (value: JsonObject) => ({ loop: () => ({ reply: JSON.stringify(value), value, streamed: false, ran: true }) });

describe('a typed reply', () => {
  it('is declared with its schema and retries, and the manifest carries both', () => {
    const desk = agent('desk', { instructions: 'Triage.' }).reply(triage, { retries: 3 });
    expect(desk.replyDecl).toEqual({ schema: triage, retries: 3 });
    const m = bundle({ app: 'desk', roots: [desk] , session: { exposed: [desk] } }).manifest();
    expect(m.agents['desk']!.reply).toEqual({ schema: triage, retries: 3 });
    expect(bundle({ app: 'desk', roots: [agent('d', { instructions: 'x' }).reply(triage)] , session: { exposed: [agent('d', { instructions: 'x' }).reply(triage)] } }).manifest().agents['d']!.reply).toEqual({ schema: triage, retries: 2 });
    expect('reply' in bundle({ app: 'x', roots: [agent('p', { instructions: 'x' })] , session: { exposed: [agent('p', { instructions: 'x' })] } }).manifest().agents['p']!).toBe(false);
    expect(extend(desk, { name: 'desk2' }).replyDecl, 'a template extended keeps it').toEqual({ schema: triage, retries: 3 });
  });

  it('refuses a schema that is not an object schema, retries out of range, and a second call', () => {
    const a = agent('a', { instructions: 'x' });
    expect(() => a.reply({ type: 'string' })).toThrow(/type: 'object'/);
    expect(() => a.reply([] as unknown as JsonObject)).toThrow(/JSON Schema object/);
    expect(() => a.reply(triage, { retries: 6 })).toThrow(/0 to 5/);
    expect(() => a.reply(triage, { retries: 1.5 })).toThrow(/0 to 5/);
    expect(() => a.reply(triage, { tries: 1 } as never)).toThrow(/unknown option/);
    expect(() => a.reply(triage).reply(triage)).toThrow(/twice/);
  });

  it('types afterTurn result.value as the declared type', () => {
    agent('a', { instructions: 'x' }).reply<Triage>(triage).hooks({
      afterTurn: (_ctx, result) => {
        expectTypeOf(result.value).toEqualTypeOf<Triage | undefined>();
      },
    });
    agent('b', { instructions: 'x' }).hooks({
      afterTurn: (_ctx, result) => {
        expectTypeOf(result.value).toEqualTypeOf<Json | undefined>();
      },
    });
  });

  it('emits the loop reply as { text, value }', async () => {
    const seen: (Triage | undefined)[] = [];
    const desk = agent('desk', { instructions: 'Triage.' }).reply<Triage>(triage).hooks({ afterTurn: (_ctx, r) => { seen.push(r.value); } });
    const { host, effects } = fakeHost(loopSaid({ category: 'bug', urgency: 2 }));
    await bundle({ app: 'desk', roots: [desk] , session: { exposed: [desk] } }).activate('desk', host).receive(JSON.stringify([user('it crashed')]));
    expect(seen).toEqual([{ category: 'bug', urgency: 2 }]);
    expect(replies(effects)).toEqual([{ text: '{"category":"bug","urgency":2}', value: { category: 'bug', urgency: 2 } }]);
  });

  it('lets afterTurn replace the value, the text following it', async () => {
    const desk = agent('desk', { instructions: 'Triage.' }).reply<Triage>(triage).hooks({
      afterTurn: (_ctx, r) => {
        r.value = { ...r.value!, urgency: 3 };
      },
    });
    const { host, effects } = fakeHost(loopSaid({ category: 'bug', urgency: 2 }));
    await bundle({ app: 'desk', roots: [desk] , session: { exposed: [desk] } }).activate('desk', host).receive(JSON.stringify([user('it crashed')]));
    expect(replies(effects)).toEqual([{ text: '{"category":"bug","urgency":3}', value: { category: 'bug', urgency: 3 } }]);
  });

  it('keeps the text the value says when afterTurn edits only the text', async () => {
    const desk = agent('desk', { instructions: 'Triage.' }).reply(triage).hooks({ afterTurn: (_ctx, r) => { r.reply = 'something else'; } });
    const { host, effects, logs } = fakeHost(loopSaid({ category: 'bug', urgency: 2 }));
    await bundle({ app: 'desk', roots: [desk] , session: { exposed: [desk] } }).activate('desk', host).receive(JSON.stringify([user('it crashed')]));
    expect(replies(effects)).toEqual([{ text: '{"category":"bug","urgency":2}', value: { category: 'bug', urgency: 2 } }]);
    expect(logs.some((l) => l.level === 'warn' && /follows its value/.test(l.msg))).toBe(true);
  });

  it('answers from beforeTurn with the value, never text', async () => {
    const desk = agent('desk', { instructions: 'Triage.' }).reply(triage).hooks({ beforeTurn: (ctx) => ctx.answer({ category: 'other', urgency: 1 }) });
    const { host, effects } = fakeHost();
    await bundle({ app: 'desk', roots: [desk] , session: { exposed: [desk] } }).activate('desk', host).receive(JSON.stringify([user('hello')]));
    expect(replies(effects)).toEqual([{ text: '{"category":"other","urgency":1}', value: { category: 'other', urgency: 1 } }]);

    const texty = agent('desk', { instructions: 'Triage.' }).reply(triage).hooks({ beforeTurn: (ctx) => ctx.answer('a bug, I think') });
    const second = fakeHost();
    await expect(bundle({ app: 'desk', roots: [texty] , session: { exposed: [texty] } }).activate('desk', second.host).receive(JSON.stringify([user('hello')]))).rejects.toThrow(/typed reply: answer with its value/);
    expect(replies(second.effects)).toEqual([]);
  });

  it('answers an untyped agent with text, as before, and refuses an object there', async () => {
    const plain = agent('p', { instructions: 'x' }).hooks({ beforeTurn: (ctx) => ctx.answer('hi') });
    const { host, effects } = fakeHost();
    await bundle({ app: 'x', roots: [plain] , session: { exposed: [plain] } }).activate('p', host).receive(JSON.stringify([user('hello')]));
    expect(replies(effects)).toEqual([{ text: 'hi' }]);
    const objecty = agent('p', { instructions: 'x' }).hooks({ beforeTurn: (ctx) => ctx.answer({ a: 1 }) });
    await expect(bundle({ app: 'x', roots: [objecty] , session: { exposed: [objecty] } }).activate('p', fakeHost().host).receive(JSON.stringify([user('hello')]))).rejects.toThrow(/text/);
  });

  it('answers in the model\'s place from onModelFailure with the value', async () => {
    const desk = agent('desk', { instructions: 'Triage.' }).reply(triage).hooks({ onModelFailure: (ctx) => ctx.answer({ category: 'other', urgency: 1 }) });
    const { host, effects } = fakeHost({ loop: () => ({ reply: null, streamed: false, failure: { code: 'unavailable', reason: 'down', retryable: true } }) });
    await bundle({ app: 'desk', roots: [desk] , session: { exposed: [desk] } }).activate('desk', host).receive(JSON.stringify([user('hello')]));
    expect(replies(effects)).toEqual([{ text: '{"category":"other","urgency":1}', value: { category: 'other', urgency: 1 } }]);
  });
});
