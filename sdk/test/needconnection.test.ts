import { describe, expect, it } from 'vitest';

import { actor, agent, bundle, isConnectionNeeded, type ConnectionsDecl } from '../src/index';
import type { Host } from '../src/runtime';
import type { Json } from '../src/types';

// ctx.needConnection and ctx.connections.status (docs/2026-11-10-design-connections.md §6): host calls on both
// ctx kinds, typed against the names an app registers.

const connections = { jira: { provider: 'atlassian' }, drive: { provider: 'google', as: ['participant', 'app'] } } as const satisfies ConnectionsDecl;

declare module '../src/index' {
  interface Register {
    connections: typeof connections;
  }
}

function hostFor(answer: (op: string, args: Json) => Json | Error): { host: Host; calls: { op: string; args: Json }[] } {
  const calls: { op: string; args: Json }[] = [];
  const host: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'a1', urn: 'support:worker:1', name: 'worker', parentId: '', status: 'running', phase: '', state: {} }),
    participants: '[]',
    effect() {
      return '{}';
    },
    async call(op, args) {
      calls.push({ op, args: JSON.parse(args) as Json });
      const out = answer(op, JSON.parse(args) as Json);
      if (out instanceof Error) throw out;
      return JSON.stringify(out);
    },
    log() {},
    journal() {},
  };
  return { host, calls };
}

describe('ctx.needConnection', () => {
  it('asks the host, and resolves with the status when connected', async () => {
    const { host, calls } = hostFor((op) => (op === 'connection.need' ? { name: 'jira', holder: 'participant', connected: true } : { name: 'drive', holder: 'app', connected: false }));
    let got: unknown;
    let status: unknown;
    const worker = actor('worker', {
      async receive(ctx) {
        got = await ctx.needConnection('jira');
        status = await ctx.connections.status('drive');
      },
    });
    await bundle({ app: 'support', roots: [worker], session: { exposed: [worker] }, uses: { connections } }).activate<'actor'>('worker', host).receive('[]');
    expect(calls).toEqual([{ op: 'connection.need', args: { name: 'jira' } }, { op: 'connection.status', args: { name: 'drive' } }]);
    expect(got).toEqual({ name: 'jira', holder: 'participant', connected: true });
    expect(status).toEqual({ name: 'drive', holder: 'app', connected: false });
  });

  it('throws what the host refuses, a ConnectionNeeded among them', async () => {
    const needed = Object.assign(new Error('connection jira is not connected'), { code: 'unavailable.connection_needed', connection: 'jira', url: 'https://auth.example/a' });
    const { host } = hostFor(() => needed);
    let caught: unknown;
    const worker = actor('worker', {
      async receive(ctx) {
        try {
          await ctx.needConnection('jira');
        } catch (e) {
          caught = e;
        }
      },
    });
    await bundle({ app: 'support', roots: [worker], session: { exposed: [worker] }, uses: { connections } }).activate<'actor'>('worker', host).receive('[]');
    expect(isConnectionNeeded(caught)).toBe(true);
    expect((caught as { url: string }).url).toBe('https://auth.example/a');
  });

  it('is on an agent too, and accepts only registered names', () => {
    const desk = agent('desk', { instructions: 'help' }).tool({
      name: 'me', description: 'Who am I.', params: { type: 'object' as const },
      handler: async (_args, ctx) => {
        await ctx.needConnection('jira');
        // @ts-expect-error github is not a registered connection
        await ctx.needConnection('github');
        // @ts-expect-error nor here
        await ctx.connections.status('github');
        return {};
      },
    });
    const worker = actor('worker', {
      async receive(ctx) {
        // @ts-expect-error github is not a registered connection
        await ctx.needConnection('github');
      },
    });
    expect([desk.name, worker.name]).toEqual(['desk', 'worker']);
  });

  it('refuses a name that is no connection name before asking', async () => {
    const { host, calls } = hostFor(() => ({}));
    let caught: unknown;
    const worker = actor('worker', {
      async receive(ctx) {
        try {
          await ctx.needConnection('Not A Name' as never);
        } catch (e) {
          caught = e;
        }
      },
    });
    await bundle({ app: 'support', roots: [worker], session: { exposed: [worker] }, uses: { connections } }).activate<'actor'>('worker', host).receive('[]');
    expect(String(caught)).toContain('name a connection the bundle declares');
    expect(calls).toEqual([]);
  });
});
