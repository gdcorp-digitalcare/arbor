import { describe, expect, it } from 'vitest';

import { actor, agent, bundle } from '../src/index';
import type { EffectKind, Host } from '../src/runtime';
import type { Json } from '../src/types';

const front = agent('front', { instructions: 'answer' });
const assistant = agent('assistant', { instructions: 'steer' });
const wiretap = agent('wiretap', { instructions: 'watch' });
const helper = agent('helper', { instructions: 'help' });
const lead = agent('lead', { instructions: 'lead' }).subagents(helper);

describe('bundle({ peers }) (docs/model.md §2.1)', () => {
  it('writes each edge as { from, to }; between is two edges; ends are definitions or names', () => {
    const m = bundle({
      app: 'support',
      roots: [front, assistant, wiretap],
      session: { exposed: [front, assistant, wiretap] },
      peers: [{ from: assistant, to: front }, { between: ['front', wiretap] }],
    }).manifest();
    expect(m.peers).toEqual([
      { from: 'assistant', to: 'front' },
      { from: 'front', to: 'wiretap' },
      { from: 'wiretap', to: 'front' },
    ]);
    expect(Object.keys(m).slice(-1)).toEqual(['peers']);
  });

  it('writes no peers key without edges', () => {
    expect('peers' in bundle({ app: 'support', roots: [front] , session: { exposed: [front] } }).manifest()).toBe(false);
    expect('peers' in bundle({ app: 'support', roots: [front], session: { exposed: [front] }, peers: [] }).manifest()).toBe(false);
  });

  it('accepts an instanced root at either end (field report 2026-10-28, decision 18)', () => {
    const desk = agent('desk', { instructions: 'x' }).instance('participant');
    const m = bundle({ app: 'support', roots: [front, desk], session: { exposed: [front, desk] }, peers: [{ from: desk, to: front }, { from: 'front', to: desk }] }).manifest();
    expect(m.peers).toEqual([
      { from: 'desk', to: 'front' },
      { from: 'front', to: 'desk' },
    ]);
    expect(bundle({ app: 'support', roots: [front, desk], session: { exposed: [front, desk] }, peers: [{ between: [front, desk] }] }).manifest().peers).toHaveLength(2);
  });

  it('throws on an end that is not a root, an edge to itself, a duplicate', () => {
    const desk = agent('desk', { instructions: 'x' }).instance('participant');
    const roots = [front, assistant, lead, desk];
    const refused: [string, unknown][] = [
      ['not a root of this bundle', [{ from: assistant, to: helper }]],
      ['not a root of this bundle', [{ from: 'nobody', to: front }]],
      ['to itself', [{ from: front, to: front }]],
      ['to itself', [{ between: [front, 'front'] }]],
      ['to itself', [{ from: desk, to: 'desk' }]],
      ['twice', [{ from: assistant, to: front }, { between: [front, assistant] }]],
      ['twice', [{ from: desk, to: front }, { between: [front, desk] }]],
      ['{ from, to } or { between', [{ to: front }]],
      ['{ from, to } or { between', [{ between: [front] }]],
    ];
    for (const [msg, peers] of refused) {
      expect(() => bundle({ app: 'support', roots, peers: peers as never }), msg).toThrow(msg);
    }
  });
});

describe('ctx.send to a peer root', () => {
  it('takes a definition and sends to its name', async () => {
    const effects: { kind: EffectKind; payload: Json }[] = [];
    const host: Host = {
      session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
      agent: JSON.stringify({ id: 'a1', urn: 'support:steerer:1', name: 'steerer', parentId: '', status: 'running', phase: '', state: {} }),
      participants: '[]',
      effect(kind, payload) {
        effects.push({ kind, payload: JSON.parse(payload) as Json });
        return '{}';
      },
      async call() {
        return '{}';
      },
      log() {},
      journal() {},
    };
    const steerer = actor('steerer', {
      receive(ctx) {
        ctx.send(front, 'steer', { hint: 'ask for the order id' });
      },
    });
    await bundle({ app: 'support', roots: [front, steerer], session: { exposed: [front, steerer] }, peers: [{ from: steerer, to: front }] }).activate<'actor'>('steerer', host).receive('[]');
    expect(effects).toEqual([{ kind: 'send', payload: { to: 'front', kind: 'steer', payload: { hint: 'ask for the order id' } } }]);
  });

  it('passes an instance spelling through, and ctx.instances asks the host', async () => {
    const effects: { kind: EffectKind; payload: Json }[] = [];
    const calls: { op: string; args: Json }[] = [];
    const host: Host = {
      session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
      agent: JSON.stringify({ id: 'a1', urn: 'support:bot:1', name: 'bot', parentId: '', status: 'running', phase: '', state: {} }),
      participants: '[]',
      effect(kind, payload) {
        effects.push({ kind, payload: JSON.parse(payload) as Json });
        return '{}';
      },
      async call(op, args) {
        calls.push({ op, args: JSON.parse(args) as Json });
        return JSON.stringify([{ id: 'r-p1', key: 'p1' }]);
      },
      log() {},
      journal() {},
    };
    const desk = actor('desk', { receive() {} }).instance('participant');
    let listed: unknown;
    const bot = actor('bot', {
      async receive(ctx) {
        ctx.send('desk[*]', 'steer', { hint: 'all' });
        ctx.send('desk[p1]', 'steer', { hint: 'one' });
        listed = await ctx.instances(desk);
      },
    });
    await bundle({ app: 'support', roots: [bot, desk], session: { exposed: [bot, desk] }, peers: [{ between: [bot, desk] }] }).activate<'actor'>('bot', host).receive('[]');
    expect(effects.map((e) => (e.payload as { to: string }).to)).toEqual(['desk[*]', 'desk[p1]']);
    expect(calls).toEqual([{ op: 'instances', args: { definition: 'desk' } }]);
    expect(listed).toEqual([{ id: 'r-p1', key: 'p1' }]);
  });
});
