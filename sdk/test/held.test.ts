// Held calls in the SDK (docs/model.md §7.3c): client tools, a handler's ctx.needsApproval and
// ctx.pending, ctx.approved, and wake({ immediate }).
import { describe, expect, it } from 'vitest';

import { agent, bundle, clientTool } from '../src/index';
import type { EffectKind, Host } from '../src/runtime';
import type { Json } from '../src/types';

function host(answers: Partial<Record<EffectKind, Json>> = {}) {
  const effects: { kind: EffectKind; payload: Json }[] = [];
  const h: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'a1', urn: 'x:a:1', name: 'a', parentId: '', status: 'running', phase: '', state: {} }),
    effect(kind, payload) {
      effects.push({ kind, payload: JSON.parse(payload) as Json });
      return JSON.stringify(answers[kind] ?? {});
    },
    async call() {
      return '{}';
    },
    log() {},
    journal() {},
  };
  return { host: h, effects };
}

const slot = clientTool({
  name: 'pick_delivery_slot',
  description: 'Ask the customer to pick a delivery slot.',
  params: { type: 'object', properties: { day: { type: 'string' } } },
  to: { role: 'customer' },
  timeout: '10m',
});

describe('client tools', () => {
  it('reach the host as runs_on client, with to and timeout', () => {
    const a = agent('a', { instructions: 'x' }).tool(slot);
    const act = bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host().host);
    expect(JSON.parse(act.tools())).toEqual([
      { name: 'pick_delivery_slot', description: 'Ask the customer to pick a delivery slot.', params: slot.params, runs_on: 'client', to: { role: 'customer' }, timeout: '10m' },
    ]);
  });

  it('are declared in the manifest for the contract: name, description, params', () => {
    const a = agent('a', { instructions: 'x' }).tool(slot);
    const m = bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).manifest();
    expect(m.agents['a']!.client_tools).toEqual([{ name: 'pick_delivery_slot', description: 'Ask the customer to pick a delivery slot.', params: slot.params }]);
    expect('client_tools' in bundle({ app: 'x', roots: [agent('b', { instructions: 'x' })] , session: { exposed: [agent('b', { instructions: 'x' })] } }).manifest().agents['b']!).toBe(false);
  });

  it('are never called in the sandbox', async () => {
    const act = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(slot)] , session: { exposed: [agent('a', { instructions: 'x' }).tool(slot)] } }).activate('a', host().host);
    await expect(act.callTool('pick_delivery_slot', '{}')).rejects.toThrow(/client tool/);
  });

  it('check their addressee', () => {
    expect(() => clientTool({ name: 't', description: 'd', params: { type: 'object' }, to: { role: 'a', participant: 'b' } as never })).toThrow(/exactly one/);
    expect(clientTool({ name: 't', description: 'd', params: { type: 'object' }, to: 'speaker' }).runsOn).toBe('client');
    expect(() => clientTool({ name: 't', description: 'd', params: { type: 'object' }, to: { role: 'a', arg: 'for' } as never })).toThrow(/exactly one/);
    expect(() => clientTool({ name: 't', description: 'd', params: { type: 'object' }, to: { arg: '' } })).toThrow(/exactly one/);
  });

  it('may be addressed per call by an argument: to { arg } reaches the host', () => {
    const roll = clientTool({
      name: 'player_roll',
      description: 'Ask a player to roll.',
      params: { type: 'object', properties: { expr: { type: 'string' }, for: { type: 'string' } } },
      to: { arg: 'for' },
    });
    const act = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(roll)] , session: { exposed: [agent('a', { instructions: 'x' }).tool(roll)] } }).activate('a', host().host);
    expect(JSON.parse(act.tools())[0]).toMatchObject({ name: 'player_roll', runs_on: 'client', to: { arg: 'for' } });
  });
});

describe('a handler that holds its call', () => {
  const refund = agent('a', { instructions: 'x' }).tool({
    name: 'refund',
    description: 'refund',
    params: { type: 'object' },
    handler: (args, ctx) => {
      const amount = args['amount'] as number;
      if (amount > 100 && !ctx.approved) return ctx.needsApproval('refund over $100');
      return { refunded: amount, by: ctx.approved?.by ?? null };
    },
  });

  it('returns needsApproval: the host records the hold and the result is null', async () => {
    const { host: h, effects } = host({ callInfo: { approved: null } });
    const act = bundle({ app: 'x', roots: [refund] , session: { exposed: [refund] } }).activate('a', h);
    expect(await act.callTool('refund', '{"amount":250}')).toBe('null');
    expect(effects.filter((e) => e.kind === 'hold')).toEqual([{ kind: 'hold', payload: { reason: 'approval', prompt: 'refund over $100' } }]);
  });

  it('runs on the re-invocation that carries the approval', async () => {
    const { host: h, effects } = host({ callInfo: { approved: { by: 'op-1', note: '' } } });
    const act = bundle({ app: 'x', roots: [refund] , session: { exposed: [refund] } }).activate('a', h);
    expect(JSON.parse(await act.callTool('refund', '{"amount":250}'))).toEqual({ refunded: 250, by: 'op-1' });
    expect(effects.filter((e) => e.kind === 'hold')).toEqual([]);
  });

  // A tool call's idempotency key (docs/model.md §3.3): the call's id, as the host says it.
  it('reads its idempotency key from the call', async () => {
    const book = agent('a', { instructions: 'x' }).tool({
      name: 'book',
      description: 'book',
      params: { type: 'object' },
      handler: (_args, ctx) => ({ key: ctx.idempotencyKey }),
    });
    const { host: h } = host({ callInfo: { approved: null, idempotency_key: 'call-3-1' } });
    const act = bundle({ app: 'x', roots: [book] , session: { exposed: [book] } }).activate('a', h);
    expect(JSON.parse(await act.callTool('book', '{}'))).toEqual({ key: 'call-3-1' });
    const { host: hook } = host({ callInfo: { approved: null, idempotency_key: null } });
    const none = bundle({ app: 'x', roots: [book] , session: { exposed: [book] } }).activate('a', hook);
    expect(JSON.parse(await none.callTool('book', '{}'))).toEqual({ key: null });
  });

  // Approvals are addressed (tasks 26): who answers is declared where the approval is.
  it('needsApproval names who answers: a role, a participant or the operators', async () => {
    const ask = (to: unknown) =>
      agent('a', { instructions: 'x' }).tool({
        name: 'reveal',
        description: 'reveal',
        params: { type: 'object' },
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        handler: (_args, ctx) => ctx.needsApproval('show the map?', { to: to as any }),
      });
    for (const [to, wire] of [
      [{ role: 'gm' }, { role: 'gm' }],
      [{ participant: 'p1' }, { participant: 'p1' }],
      ['operators', { operators: true }],
    ] as const) {
      const { host: h, effects } = host({ callInfo: { approved: null } });
      const act = bundle({ app: 'x', roots: [ask(to)] , session: { exposed: [ask(to)] } }).activate('a', h);
      expect(await act.callTool('reveal', '{}')).toBe('null');
      expect(effects.filter((e) => e.kind === 'hold')).toEqual([{ kind: 'hold', payload: { reason: 'approval', prompt: 'show the map?', to: wire } }]);
    }
    for (const bad of ['gm', { role: 'gm', participant: 'p1' }, { arg: 'who' }, {}]) {
      const { host: h } = host({ callInfo: { approved: null } });
      const act = bundle({ app: 'x', roots: [ask(bad)] , session: { exposed: [ask(bad)] } }).activate('a', h);
      await expect(act.callTool('reveal', '{}')).rejects.toThrow(/needsApproval\(reason, \{ to \}\)/);
    }
  });

  it('a needsApproval tool names who answers in its declaration', () => {
    const tool = (needsApproval: unknown) => ({
      name: 'refund',
      description: 'refund',
      params: { type: 'object' },
      needsApproval: needsApproval as boolean,
      handler: () => ({}),
    });
    const act = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(tool({ to: { role: 'gm' } }))] , session: { exposed: [agent('a', { instructions: 'x' }).tool(tool({ to: { role: 'gm' } }))] } }).activate('a', host().host);
    expect(JSON.parse(act.tools())[0].annotations).toEqual({ needsApproval: true, approvalTo: { role: 'gm' } });
    const ops = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(tool({ to: 'operators' }))] , session: { exposed: [agent('a', { instructions: 'x' }).tool(tool({ to: 'operators' }))] } }).activate('a', host().host);
    expect(JSON.parse(ops.tools())[0].annotations).toEqual({ needsApproval: true, approvalTo: { operators: true } });
    expect(() => agent('a', { instructions: 'x' }).tool(tool({ to: 'everyone' }))).toThrow(/needsApproval/);
  });

  it('returns pending with a correlation and a timeout', async () => {
    const exp = agent('a', { instructions: 'x' }).tool({
      name: 'start_export',
      description: 'export',
      params: { type: 'object' },
      handler: (_args, ctx) => {
        const token = ctx.completionToken();
        return ctx.pending({ correlation: `job-${token}`, timeout: '30m' });
      },
    });
    const { host: h, effects } = host({ callToken: { token: 't0k' } });
    const act = bundle({ app: 'x', roots: [exp] , session: { exposed: [exp] } }).activate('a', h);
    expect(await act.callTool('start_export', '{}')).toBe('null');
    expect(effects.filter((e) => e.kind === 'hold')).toEqual([{ kind: 'hold', payload: { reason: 'external', correlation: 'job-t0k', timeout: '30m' } }]);
  });
});

describe('wake immediate', () => {
  it('is carried in the wake config and checked', () => {
    const a = agent('a', { instructions: 'x' }).wake({ batch: { count: 5, within: '1m' }, immediate: ['end_evening'] });
    const m = bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).manifest();
    expect(m.agents['a']!.modules['wake']).toEqual({ batch: { count: 5, within: '1m' }, immediate: ['end_evening'] });
    expect(() => agent('b', { instructions: 'x' }).wake({ immediate: [''] })).toThrow(/immediate/);
  });
});
