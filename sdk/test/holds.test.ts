import { describe, expect, it } from 'vitest';

import { a2a, actor, bundle, decisionOf, relayHolds, TASK_STATE_KEY } from '../src/index';
import type { HoldAnswer } from '../src/index';
import type { EffectKind, Host, HostOp } from '../src/runtime';
import type { Json, JsonObject } from '../src/index';

// The foreman's side of a child's held approval: told by a child_event `held`, the task asks its caller
// (input-required), the caller's next message decides it, and the decision is passed on through the app's
// own `answer` (node.holds.answer in an app). docs/2026-12-19-design-child-holds.md.

function fakeHost(state: JsonObject = { seen: 0 }) {
  const effects: { kind: EffectKind; payload: Json }[] = [];
  let cur = state;
  const host: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'w.t1', urn: 'app:foreman:1', name: 'foreman', parentId: '', status: 'running', phase: '', state: cur }),
    participants: JSON.stringify([{ id: 'p1', role: 'customer', present: true }]),
    effect(kind, payload) {
      const p = JSON.parse(payload) as Json;
      effects.push({ kind, payload: p });
      if (kind === 'setState') cur = (p as { state: JsonObject }).state;
      return '{}';
    },
    async call() {
      return '{}';
    },
    log() {},
    journal() {},
  };
  return { host, effects, state: () => cur };
}

const at = '2026-12-19T12:00:00Z';
const msg = (seq: number, kind: string, payload: Json, from = '', speaker?: { participant: string; role: string }) => ({
  seq, id: `m${seq}`, kind, from, payload, deliverAt: at, createdAt: at, traceContext: '', ...(speaker ? { speaker } : {}),
});
const boot = () => msg(1, 'boot', {});
const customer = { participant: 'p1', role: 'customer' };
const post = (seq: number, body: Json) => msg(seq, 'user_msg', body, '', customer);
const held = (seq: number, child: string, callId: string, extra: JsonObject = {}) =>
  msg(seq, 'child_event', { child, event: 'held', hold: { call_id: callId, tool: 'ws_push', ...extra } }, child);

const statuses = (effects: { kind: EffectKind; payload: Json }[]) =>
  effects.filter((e) => e.kind === 'emit' && (e.payload as { kind: string }).kind === 'a2a.status').map((e) => ((e.payload as { payload: { state: string } }).payload.state));

function build(answers: HoldAnswer[], fail?: { code: string }, reads: { child: string; callId: string }[] = []) {
  const relay = relayHolds({
    hold: async (a) => {
      reads.push(a);
      return { call_id: a.callId, tool: 'ws_push', prompt: 'push branch b1 (3 files)', arguments: { branch: 'b1' } };
    },
    answer: async (a) => {
      answers.push(a);
      if (fail) throw Object.assign(new Error('no'), fail);
      return {};
    },
  });
  const foreman = actor('foreman', { state: { seen: 0 } })
    .a2aTask({ onCancel: async (ctx) => { await relay.denyAll(ctx, 'the task was canceled'); return true; } })
    .receive(async (ctx, batch) => {
      for (const m of batch) {
        if (await relay.told(ctx, m)) continue;
        const d = await relay.answered(ctx, m);
        if (d) {
          (ctx.state as { decided?: unknown }).decided = d === true ? 'asked again' : { call: d.hold.call_id, approved: d.approved, note: d.note ?? null };
          continue;
        }
        if (m.type === 'user_msg') (ctx.state as { seen: number }).seen += 1;
      }
    });
  const concierge = actor('concierge', { state: {} }).participants(['customer']).describe({ summary: 'Codes' }).receive(() => {});
  const desk = a2a({ context: concierge, task: foreman });
  return bundle({ app: 'coder', roots: [...desk.roots], session: { roles: { customer: { max: 1, principal: true } }, exposed: [...desk.exposed] } });
}

describe('decisionOf', () => {
  it('reads a data part or the first word, and nothing else', () => {
    expect(decisionOf({ data: { approve: true } })).toEqual({ approved: true });
    expect(decisionOf({ data: { approve: false, note: 'no tests' } })).toEqual({ approved: false, note: 'no tests' });
    expect(decisionOf({ text: 'Approve.' })).toEqual({ approved: true });
    expect(decisionOf({ text: 'reject: it touches main' })).toEqual({ approved: false, note: 'it touches main' });
    expect(decisionOf({ text: 'what does it push?' })).toBeUndefined();
    expect(decisionOf({ data: { approve: 'yes' } })).toBeUndefined();
    expect(decisionOf(undefined)).toBeUndefined();
  });
});

describe('relayHolds over a task actor', () => {
  it('asks the caller when a child holds a call, passes the decision on, and goes on working', async () => {
    const answers: HoldAnswer[] = [];
    const b = build(answers);
    let f = fakeHost();
    let act = b.activate<'actor'>('foreman', f.host);
    let out = JSON.parse(await act.receive(JSON.stringify([boot(), post(2, { text: 'Fix Add' }), held(3, 'w.kid', 'c1')]))) as { state: JsonObject };
    expect(statuses(f.effects)).toEqual(['submitted', 'working', 'input-required']);
    const asked = f.effects.filter((e) => e.kind === 'show').pop()!.payload as { key: string; value: { state: string; message: { parts: { text?: string; data?: Json }[] } } };
    expect(asked.value.state).toBe('input-required');
    expect(asked.value.message.parts[0]!.text).toContain('push branch b1 (3 files)');
    expect(asked.value.message.parts[1]!.data).toEqual({ call_id: 'c1', tool: 'ws_push', arguments: { branch: 'b1' } });
    expect(answers).toEqual([]);
    expect(out.state['seen']).toBe(1);

    f = fakeHost(out.state);
    act = b.activate<'actor'>('foreman', f.host);
    out = JSON.parse(await act.receive(JSON.stringify([post(4, { text: 'approve looks right' })]))) as { state: JsonObject };
    expect(statuses(f.effects)).toEqual(['working']);
    expect(answers).toEqual([{ child: 'w.kid', callId: 'c1', approved: true, note: 'looks right', decision: 'm4' }]);
    expect(out.state['seen']).toBe(1);
    expect(out.state['relay_holds']).toEqual([]);
    expect(out.state['decided']).toEqual({ call: 'c1', approved: true, note: 'looks right' });
    expect(out.state[TASK_STATE_KEY]).toBeDefined();
  });

  it('asks again when the reply is no decision, and queues a second hold behind the first', async () => {
    const answers: HoldAnswer[] = [];
    const b = build(answers);
    let f = fakeHost();
    let act = b.activate<'actor'>('foreman', f.host);
    let out = JSON.parse(await act.receive(JSON.stringify([boot(), post(2, { text: 'go' }), held(3, 'w.kid', 'c1'), held(4, 'w.kid', 'c2')]))) as { state: JsonObject };
    expect(statuses(f.effects)).toEqual(['submitted', 'working', 'input-required']);
    expect((out.state['relay_holds'] as unknown[]).length).toBe(2);

    f = fakeHost(out.state);
    act = b.activate<'actor'>('foreman', f.host);
    out = JSON.parse(await act.receive(JSON.stringify([post(5, { text: 'what is it?' })]))) as { state: JsonObject };
    expect(statuses(f.effects)).toEqual(['working', 'input-required']);
    expect(answers).toEqual([]);
    expect(out.state['decided']).toBe('asked again');

    f = fakeHost(out.state);
    act = b.activate<'actor'>('foreman', f.host);
    out = JSON.parse(await act.receive(JSON.stringify([post(6, { data: { approve: false, note: 'not that branch' } })]))) as { state: JsonObject };
    expect(answers).toEqual([{ child: 'w.kid', callId: 'c1', approved: false, note: 'not that branch', decision: 'm6' }]);
    expect(statuses(f.effects)).toEqual(['working', 'input-required']);
    expect((out.state['relay_holds'] as { call_id: string }[]).map((h) => h.call_id)).toEqual(['c2']);
  });

  it('is told of a hold once, and drops one that is no longer waiting', async () => {
    const answers: HoldAnswer[] = [];
    const b = build(answers, { code: 'conflict.no_pending_approval' });
    let f = fakeHost();
    let act = b.activate<'actor'>('foreman', f.host);
    let out = JSON.parse(await act.receive(JSON.stringify([boot(), post(2, { text: 'go' }), held(3, 'w.kid', 'c1'), held(4, 'w.kid', 'c1')]))) as { state: JsonObject };
    expect((out.state['relay_holds'] as unknown[]).length).toBe(1);
    f = fakeHost(out.state);
    act = b.activate<'actor'>('foreman', f.host);
    out = JSON.parse(await act.receive(JSON.stringify([post(5, { text: 'approve' })]))) as { state: JsonObject };
    expect(answers.length).toBe(1);
    expect(out.state['relay_holds']).toEqual([]);
  });

  it('a failure that is not a conflict is the turn\'s', async () => {
    const b = build([], { code: 'unavailable.store' });
    let f = fakeHost();
    let act = b.activate<'actor'>('foreman', f.host);
    const out = JSON.parse(await act.receive(JSON.stringify([boot(), post(2, { text: 'go' }), held(3, 'w.kid', 'c1')]))) as { state: JsonObject };
    f = fakeHost(out.state);
    act = b.activate<'actor'>('foreman', f.host);
    await expect(act.receive(JSON.stringify([post(4, { text: 'approve' })]))).rejects.toBeDefined();
  });

  it('denies every hold waiting when the task is canceled', async () => {
    const answers: HoldAnswer[] = [];
    const b = build(answers);
    let f = fakeHost();
    let act = b.activate<'actor'>('foreman', f.host);
    const out = JSON.parse(await act.receive(JSON.stringify([boot(), post(2, { text: 'go' }), held(3, 'w.kid', 'c1')]))) as { state: JsonObject };
    f = fakeHost(out.state);
    act = b.activate<'actor'>('foreman', f.host);
    await act.receive(JSON.stringify([msg(5, 'client_event', { subtype: 'cancel', task: 'w.t1' }, '', customer)]));
    expect(statuses(f.effects)).toEqual(['canceled']);
    expect(answers).toEqual([{ child: 'w.kid', callId: 'c1', approved: false, note: 'the task was canceled' }]);
  });
});
