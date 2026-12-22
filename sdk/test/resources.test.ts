import { describe, expect, it } from 'vitest';

import { actor, agent, bundle } from '../src/index';
import type { Host, HostOp } from '../src/runtime';
import type { Json } from '../src/types';
import { phase } from './phase';

/** A host that answers module.call with the args it was given and replays one recorded call when asked. */
function fakeHost(recorded: { name: string; result: Json }[] = []) {
  const calls: { op: HostOp; args: Json }[] = [];
  const left = [...recorded];
  const host: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'a1', urn: 'app:counter:1', name: 'counter', parentId: '', status: 'running', phase: '', state: {} }),
    participants: '[]',
    effect(kind) {
      if (kind === 'replay') {
        const next = left.shift();
        return next ? JSON.stringify({ found: true, result: next.result }) : '{"found":false}';
      }
      return '{}';
    },
    async call(op, args) {
      const parsed = JSON.parse(args) as Json;
      calls.push({ op, args: parsed });
      return op === 'module.call' ? JSON.stringify({ value: 7 }) : '{}';
    },
    log() {},
    journal() {},
  };
  return { host, calls };
}

const wire = (seq: number, kind: string, payload: Json) => ({ seq, id: `m${seq}`, kind, from: '', payload, deliverAt: '2026-10-04T12:00:00Z' });

describe('resource modules', () => {
  it('a bundle declares the modules it uses and grants their actions to roles', () => {
    const r = actor('r', { receive() {} });
    const m = bundle({
      app: 'm', roots: [r],
      uses: { counter: { start: 2 }, memory: null },
      session: { roles: { player: { max: 4, principal: true, may: ['counter.read', 'memory.*'] }, gm: { max: 1 } } },
    }).manifest();
    expect(m.uses).toEqual({ counter: { start: 2 }, memory: null });
    expect(m.session?.roles).toEqual({ player: { max: 4, principal: true, join: 'self', may: ['counter.read', 'memory.*'] }, gm: { max: 1, join: 'self' } });
  });

  it('refuses a malformed module name or grant', () => {
    const r = actor('r', { receive() {} });
    expect(() => bundle({ app: 'm', roots: [r], session: { exposed: [r] }, uses: { Counter: {} } })).toThrow(/not a module name/);
    expect(() => bundle({ app: 'm', roots: [r], session: { roles: { player: { max: 1, principal: true, may: ['counter'] } } } })).toThrow(/not an action/);
  });

  it("an actor reaches a module with ctx.use; a call's id names the recorded call it runs in", async () => {
    let got: Json = null;
    const a = actor('a', {
      async receive(ctx) {
        got = await ctx.use('counter').call('add', { by: 2 });
        await ctx.call('tally', async () => ctx.use('counter').call('get'));
        await ctx.use('counter').call('add', { by: 1 }, { id: 'mine' });
      },
    });
    const { host, calls } = fakeHost();
    await bundle({ app: 'm', roots: [a], session: { exposed: [a] }, uses: { counter: null } }).activate<'actor'>('a', host).receive(JSON.stringify([wire(1, 'user_msg', { text: 'hi' })]));
    expect(got).toEqual({ value: 7 });
    expect(calls.filter((c) => c.op === 'module.call').map((c) => c.args)).toEqual([
      { module: 'counter', method: 'add', args: { by: 2 }, label: '', n: 1 },
      { module: 'counter', method: 'get', args: null, label: 'tally#1', n: 1 },
      { module: 'counter', method: 'add', args: { by: 1 }, label: '', n: 2, id: 'mine' },
    ]);
  });

  it('a resumed turn names the same ids: a replayed recorded call still counts its occurrence', async () => {
    const a = actor('a', {
      async receive(ctx) {
        await ctx.call('tally', async () => ctx.use('counter').call('get'));
        await ctx.call('tally', async () => ctx.use('counter').call('get'));
      },
    });
    const { host, calls } = fakeHost([{ name: 'tally', result: { value: 1 } }]);
    await bundle({ app: 'm', roots: [a], session: { exposed: [a] }, uses: { counter: null } }).activate<'actor'>('a', host).receive(JSON.stringify([wire(1, 'user_msg', {})]));
    expect(calls.filter((c) => c.op === 'module.call').map((c) => (c.args as { label: string }).label)).toEqual(['tally#2']);
  });

  it('an actor reaches memory with ctx.memory: module.call under the recorded call it runs in', async () => {
    let got: Json = null;
    const a = actor('a', {
      async receive(ctx) {
        await ctx.call('note', async () => {
          await ctx.memory.write('world', 'the keep', { description: 'where we are' });
        });
        got = (await ctx.memory.list()) as unknown as Json;
      },
    });
    const { host, calls } = fakeHost();
    await bundle({ app: 'm', roots: [a], session: { exposed: [a] }, uses: { memory: { notes: { world: { across: 'partition' } } } } })
      .activate<'actor'>('a', host)
      .receive(JSON.stringify([wire(1, 'user_msg', { text: 'hi' })]));
    expect(calls.filter((c) => c.op === 'module.call').map((c) => c.args)).toEqual([
      { module: 'memory', method: 'write', args: { key: 'world', text: 'the keep', description: 'where we are' }, label: 'note#1', n: 1 },
      { module: 'memory', method: 'list', args: {}, label: '', n: 1 },
    ]);
    // the fake answers { value: 7 }: list reads `notes` and falls back to none
    expect(got).toEqual([]);
  });

  it("an agent's hooks reach a module with ctx.use too", async () => {
    const seen: Json[] = [];
    const g = agent('g', { instructions: 'x' }).hooks({
      beforeTurn: async (ctx) => {
        seen.push(await ctx.use('counter').call('get'));
        return ctx.answer('done');
      },
    });
    const { host, calls } = fakeHost();
    const act = bundle({ app: 'm', roots: [g], session: { exposed: [g] }, uses: { counter: null } }).activate('g', host);
    await act.receive(phase('turn', JSON.stringify([wire(1, 'user_msg', { text: 'hi' })])));
    expect(seen).toEqual([{ value: 7 }]);
    expect(calls.find((c) => c.op === 'module.call')?.args).toEqual({ module: 'counter', method: 'get', args: null, label: '', n: 1 });
  });

  const moduleCalls = (calls: { op: HostOp; args: Json }[]) => calls.filter((c) => c.op === 'module.call').map((c) => c.args as { method: string; label: string; n: number });

  it("overlapping recorded calls each stamp their own label through the handle's use", async () => {
    const a = actor('a', {
      async receive(ctx) {
        await Promise.all([
          ctx.call('a', async (c) => {
            await Promise.resolve();
            await c.use('counter').call('fa1');
            await c.use('counter').call('fa2');
          }),
          ctx.call('b', async (c) => {
            await c.use('counter').call('fb1');
          }),
        ]);
      },
    });
    const { host, calls } = fakeHost();
    await bundle({ app: 'm', roots: [a], session: { exposed: [a] }, uses: { counter: null } }).activate<'actor'>('a', host).receive(JSON.stringify([wire(1, 'user_msg', {})]));
    const got = moduleCalls(calls).map((c) => `${c.method}:${c.label}:${c.n}`).sort();
    expect(got).toEqual(['fa1:a#1:1', 'fa2:a#1:2', 'fb1:b#1:1']);
  });

  it('ctx.use inside overlapping recorded calls is refused as ambiguous, and nothing is stamped', async () => {
    let err = '';
    const a = actor('a', {
      async receive(ctx) {
        await Promise.all([
          ctx.call('a', async () => {
            await Promise.resolve(); // b has started by now
            try {
              ctx.use('counter');
            } catch (e) {
              err = (e as Error).message;
            }
            await Promise.resolve();
          }),
          ctx.call('b', async () => {
            await Promise.resolve();
          }),
        ]);
      },
    });
    const { host, calls } = fakeHost();
    await bundle({ app: 'm', roots: [a], session: { exposed: [a] }, uses: { counter: null } }).activate<'actor'>('a', host).receive(JSON.stringify([wire(1, 'user_msg', {})]));
    expect(err).toMatch(/two recorded calls are in flight.*c\.use/);
    expect(moduleCalls(calls)).toEqual([]);
  });

  it('ctx.use in a call started after the outer one awaited is refused; the handle stamps it', async () => {
    let err = '';
    const a = actor('a', {
      async receive(ctx) {
        await ctx.call('outer', async () => {
          await Promise.resolve();
          await ctx.call('inner', async (c) => {
            try {
              ctx.use('counter');
            } catch (e) {
              err = (e as Error).message;
            }
            await c.use('counter').call('i1');
          });
        });
      },
    });
    const { host, calls } = fakeHost();
    await bundle({ app: 'm', roots: [a], session: { exposed: [a] }, uses: { counter: null } }).activate<'actor'>('a', host).receive(JSON.stringify([wire(1, 'user_msg', {})]));
    expect(err).toMatch(/two recorded calls are in flight.*c\.use/);
    expect(moduleCalls(calls).map((c) => `${c.method}:${c.label}:${c.n}`)).toEqual(['i1:inner#1:1']);
  });

  it('ctx.use in one call and in a nested call stamps the enclosing one; the handle and ctx.use share the n counter', async () => {
    const a = actor('a', {
      async receive(ctx) {
        await ctx.call('outer', async (c) => {
          const inner = ctx.call('inner', async () => {
            await ctx.use('counter').call('i1');
          });
          await inner;
          await ctx.use('counter').call('o1');
          await c.use('counter').call('o2');
          await ctx.use('counter').call('o3');
        });
        await ctx.use('counter').call('after');
      },
    });
    const { host, calls } = fakeHost();
    await bundle({ app: 'm', roots: [a], session: { exposed: [a] }, uses: { counter: null } }).activate<'actor'>('a', host).receive(JSON.stringify([wire(1, 'user_msg', {})]));
    expect(moduleCalls(calls).map((c) => `${c.method}:${c.label}:${c.n}`)).toEqual(['i1:inner#1:1', 'o1:outer#1:1', 'o2:outer#1:2', 'o3:outer#1:3', 'after::1']);
  });
});
