// ctx.withdraw (docs/scripting.md "Timers and withdrawal"): a send to oneself and a wake return
// the message's handle, and withdraw hands it to the host's withdraw effect, answering what the
// host says; on an actor's ctx and an agent's alike.
import { describe, expect, it } from 'vitest';

import { actor, agent, bundle } from '../src/index';
import type { EffectKind, Host } from '../src/runtime';
import type { JsonObject } from '../src/types';

function fakeHost() {
  const effects: { kind: EffectKind; payload: JsonObject }[] = [];
  let n = 0;
  const pending = new Set<string>();
  const host: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'a1', urn: 'desk:desk:1', name: 'desk', parentId: '', status: 'running', phase: '', state: {} }),
    effect(kind, payload) {
      const p = JSON.parse(payload) as JsonObject;
      if (kind !== 'journalFirst') effects.push({ kind, payload: p });
      if (kind === 'send' || kind === 'wake') {
        const id = `m${++n}`;
        pending.add(id);
        return JSON.stringify({ id });
      }
      if (kind === 'withdraw') return JSON.stringify({ withdrawn: pending.delete(p['id'] as string) });
      return '{}';
    },
    async call(op) {
      if (op === 'loop') return JSON.stringify({ reply: null, streamed: false });
      return '{}';
    },
    log() {},
    journal() {},
  };
  return { host, effects };
}

const user = (text: string) => ({
  seq: 1, id: 'u1', kind: 'user_msg', from: '', payload: { text }, deliverAt: '2026-01-01T00:00:00Z', createdAt: '2026-01-01T00:00:00Z', traceContext: '',
});

describe('withdraw', () => {
  it("an actor's send returns its handle and withdraw takes it back once", async () => {
    const seen: unknown[] = [];
    const desk = actor('desk').receive((ctx) => {
      const h = ctx.send(ctx.self, 'settled', {}, { in: '10s' });
      seen.push(h, ctx.withdraw(h), ctx.withdraw(h));
      expect(() => ctx.withdraw('')).toThrow(/handle/);
    });
    const { host, effects } = fakeHost();
    await bundle({ app: 'desk', roots: [desk], session: { exposed: [desk] } }).activate('desk', host).receive(JSON.stringify([user('hi')]));
    expect(seen).toEqual(['m1', { withdrawn: true }, { withdrawn: false }]);
    expect(effects.filter((e) => e.kind === 'withdraw').map((e) => e.payload)).toEqual([{ id: 'm1' }, { id: 'm1' }]);
  });

  it("an agent's wake returns its handle, and its hook withdraws it", async () => {
    const seen: unknown[] = [];
    const desk = agent('desk', { instructions: 'Help.' }).hooks({
      beforeTurn: (ctx) => {
        const h = ctx.wake({ in: '1h' });
        const s = ctx.send('a1', 'note', {});
        seen.push(h, s, ctx.withdraw(h));
        return ctx.answer('ok');
      },
    });
    const { host } = fakeHost();
    await bundle({ app: 'desk', roots: [desk], session: { exposed: [desk] } }).activate('desk', host).receive(JSON.stringify([user('hi')]));
    expect(seen).toEqual(['m1', 'm2', { withdrawn: true }]);
  });

  it('a host that answers no id makes an empty handle', async () => {
    let h: string | undefined;
    const desk = actor('desk').receive((ctx) => {
      h = ctx.send(ctx.self, 'x', {});
    });
    const { host } = fakeHost();
    host.effect = () => '{}';
    await bundle({ app: 'desk', roots: [desk], session: { exposed: [desk] } }).activate('desk', host).receive(JSON.stringify([user('hi')]));
    expect(h).toBe('');
  });
});
