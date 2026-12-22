// The inbox control (docs/model.md §2.2 "The inbox control"): ctx.refuse and ctx.accept on an
// agent's ctx and an actor's, each a host effect the step commits, and the getter (ctx.agent.inbox,
// ctx.actor.inbox) asking the host, so a verb earlier in the step is reflected.
import { describe, expect, it } from 'vitest';

import { actor, agent, bundle } from '../src/index';
import type { InboxInfo } from '../src/index';
import type { EffectKind, Host } from '../src/runtime';
import type { Json, JsonObject } from '../src/types';

const declared = ['customer', 'employee'];

/** A host whose inbox effect keeps the list as the Go host does (script/inbox.go), roles checked. */
function fakeHost() {
  const effects: { kind: EffectKind; payload: JsonObject }[] = [];
  let refuse: string[] = [];
  let words: { reason?: string; message?: string } = {};
  const host: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'a1', urn: 'desk:desk:1', name: 'desk', parentId: '', status: 'running', phase: '', state: { n: 0 } }),
    effect(kind, payload) {
      const p = JSON.parse(payload) as JsonObject;
      if (kind !== 'journalFirst') effects.push({ kind, payload: p });
      if (kind !== 'inbox') return '{}';
      const roles = (p['roles'] as string[] | null | undefined) ?? null;
      for (const r of roles ?? []) if (!declared.includes(r)) throw new Error(`req.invalid.params: "${r}" is not a role the app declares`);
      if (p['op'] === 'refuse') {
        for (const r of roles ?? declared) if (!refuse.includes(r)) refuse.push(r);
        if (p['reason'] !== undefined) words.reason = p['reason'] as string;
        if (p['message'] !== undefined) words.message = p['message'] as string;
      }
      if (p['op'] === 'accept') refuse = roles === null ? [] : refuse.filter((r) => !roles.includes(r));
      if (refuse.length === 0) words = {};
      refuse.sort();
      return JSON.stringify(refuse.length === 0 ? { refuse: [] } : { refuse, ...words, by: 'self', at: '2026-11-06T12:00:00Z' });
    },
    async call(op) {
      if (op === 'loop') return JSON.stringify({ reply: null, streamed: false });
      return '{}';
    },
    log() {},
    journal() {},
  };
  const inboxOps = () => effects.filter((e) => e.kind === 'inbox').map((e) => e.payload);
  return { host, effects, inboxOps };
}

const user = (text: string) => ({
  seq: 1, id: 'm1', kind: 'user_msg', from: '', payload: { text }, deliverAt: '2026-01-01T00:00:00Z', createdAt: '2026-01-01T00:00:00Z', traceContext: '',
});

describe("an agent's inbox control", () => {
  it('refuses, adds, accepts and reads back within the step', async () => {
    const seen: InboxInfo[] = [];
    const desk = agent('desk', { instructions: 'Help.' }).hooks({
      beforeTurn: (ctx) => {
        seen.push(ctx.agent.inbox);
        const r = ctx.refuse(['customer'], { reason: 'resolved', message: 'Closed.' });
        seen.push(r, ctx.agent.inbox);
        ctx.refuse(['employee']);
        seen.push(ctx.agent.inbox);
        ctx.accept(['employee']);
        seen.push(ctx.agent.inbox);
        ctx.refuse(undefined, { message: 'All closed.' });
        ctx.accept();
        seen.push(ctx.agent.inbox);
        return ctx.answer('done');
      },
    });
    const { host, inboxOps } = fakeHost();
    await bundle({ app: 'desk', roots: [desk] , session: { exposed: [desk] } }).activate('desk', host).receive(JSON.stringify([user('hi')]));
    expect(seen.map((s) => s.refuse)).toEqual([[], ['customer'], ['customer'], ['customer', 'employee'], ['customer'], []]);
    expect(seen[1]).toEqual({ refuse: ['customer'], reason: 'resolved', message: 'Closed.', by: 'self', at: '2026-11-06T12:00:00Z' });
    expect(Object.isFrozen(seen[1]) && Object.isFrozen(seen[1]!.refuse), 'read-only').toBe(true);
    expect(inboxOps()).toContainEqual({ op: 'refuse', roles: ['customer'], reason: 'resolved', message: 'Closed.' });
    expect(inboxOps(), 'no roles: every declared role, which the host expands').toContainEqual({ op: 'refuse', roles: null, message: 'All closed.' });
    expect(inboxOps()).toContainEqual({ op: 'accept', roles: null });
  });

  it('checks its arguments before the host is asked, and the host refuses an undeclared role', async () => {
    const errors: string[] = [];
    const desk = agent('desk', { instructions: 'Help.' }).hooks({
      beforeTurn: (ctx) => {
        for (const f of [
          () => ctx.refuse('customer' as unknown as string[]),
          () => ctx.refuse([''] as string[]),
          () => ctx.refuse(['customer'], { why: 'x' } as never),
          () => ctx.refuse(['customer'], { message: 3 } as never),
          () => ctx.accept([7] as unknown as string[]),
          () => ctx.refuse(['admin']),
        ]) {
          try {
            f();
          } catch (e) {
            errors.push((e as Error).message);
          }
        }
        return ctx.answer('done');
      },
    });
    const { host, inboxOps } = fakeHost();
    await bundle({ app: 'desk', roots: [desk] , session: { exposed: [desk] } }).activate('desk', host).receive(JSON.stringify([user('hi')]));
    expect(errors).toHaveLength(6);
    expect(errors[5]).toMatch(/"admin" is not a role the app declares/);
    expect(inboxOps(), 'only the undeclared role reached the host').toEqual([{ op: 'refuse', roles: ['admin'] }]);
  });
});

describe("an actor's inbox control", () => {
  it('has the same verbs, and ctx.actor.inbox reads back within the step', async () => {
    const seen: Json[] = [];
    const counter = actor('counter', { state: { n: 0 } }).receive((ctx) => {
      seen.push(ctx.actor.inbox as unknown as Json);
      ctx.refuse(['customer'], { message: 'Closed.' });
      seen.push(ctx.actor.inbox as unknown as Json);
      ctx.accept(['customer']);
      seen.push(ctx.actor.inbox as unknown as Json);
      expect(Object.keys(ctx.state), 'the control is not the actor state').toEqual(['n']);
      expect(Object.isFrozen(ctx.actor)).toBe(true);
    });
    const { host, inboxOps } = fakeHost();
    const out = await bundle({ app: 'desk', roots: [counter] , session: { exposed: [counter] } }).activate('counter', host).receive(JSON.stringify([user('hi')]));
    expect(seen).toEqual([{ refuse: [] }, { refuse: ['customer'], message: 'Closed.', by: 'self', at: '2026-11-06T12:00:00Z' }, { refuse: [] }]);
    expect(inboxOps()).toEqual([{ op: 'get' }, { op: 'refuse', roles: ['customer'], message: 'Closed.' }, { op: 'get' }, { op: 'accept', roles: ['customer'] }, { op: 'get' }]);
    expect(JSON.parse(out as string)).toEqual({ state: { n: 0 } });
  });
});
