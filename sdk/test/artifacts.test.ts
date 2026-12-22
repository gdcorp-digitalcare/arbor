import { describe, expect, it } from 'vitest';

import { agent, bundle, isReservedToolName } from '../src/index';
import type { Host } from '../src/runtime';

const sheet = {
  schema: { type: 'object', properties: { name: { type: 'string' }, hp: { type: 'integer', minimum: 0 } }, required: ['name', 'hp'] },
  across: 'partition' as const,
};

describe('artifacts', () => {
  it('emits uses.artifacts and the agent module', () => {
    const table = agent('table', { instructions: 'Run the table.' }).artifacts(['sheet', 'handout'], { write: ['sheet'], maxPins: 1 });
    const m = bundle({
      app: 'rpg',
      roots: [table],
      uses: { artifacts: { kinds: { sheet, handout: { across: 'partition', search: 'lexical', agents: [table] } } } },
      session: { roles: { gm: { max: 1, principal: true, may: ['artifacts.*'] }, player: { max: 4, may: ['artifacts.read:handout', 'artifacts.create:sheet'] } } },
    }).manifest();
    expect(m.uses?.['artifacts']).toEqual({
      kinds: {
        sheet: { schema: sheet.schema, across: 'partition' },
        handout: { across: 'partition', agents: ['table'], search: 'lexical' },
      },
    });
    expect((m as unknown as { artifacts?: unknown }).artifacts).toBeUndefined();
    expect(m.agents['table']!.modules['artifacts']).toEqual({ kinds: ['sheet', 'handout'], write: ['sheet'], max_pins: 1 });
  });

  it('refuses what the runtime would', () => {
    expect(() => agent('a').artifacts([])).toThrow(/at least one kind/);
    expect(() => agent('a').artifacts(['docs'])).toThrow(/not an artifact kind/);
    expect(() => agent('a').artifacts(['sheet'], { write: ['handout'] })).toThrow(/does not list/);
    expect(() => agent('a').artifacts(['sheet', 'sheet'])).toThrow(/twice/);
    const a = agent('a', { instructions: 'x' }).artifacts(['map']);
    const kinds = (k: object) => ({ uses: { artifacts: { kinds: k as never } } });
    expect(() => bundle({ app: 'x', roots: [a], session: { exposed: [a] }, ...kinds({ sheet: {} }) })).toThrow(/does not declare/);
    expect(() => bundle({ app: 'x', roots: [a] , session: { exposed: [a] } })).toThrow(/does not declare/);
    expect(() => bundle({ app: 'x', roots: [agent('b')], session: { exposed: [agent('b')] }, ...kinds({ Bad: {} }) })).toThrow(/lower-case/);
    expect(() => bundle({ app: 'x', roots: [agent('b')], session: { exposed: [agent('b')] }, ...kinds({ s: { across: 'partition', agents: 'self' } }) })).toThrow(/cannot cross/);
    expect(() => bundle({ app: 'x', roots: [agent('b')], session: { exposed: [agent('b')] }, ...kinds({ s: { participants: { read: 'all' } } }) })).toThrow(/participants is gone/);
    expect(() => bundle({ app: 'x', roots: [agent('b')], session: { exposed: [agent('b')] }, ...kinds({ s: { owner: true } }) })).toThrow(/owner is gone: .*grant artifacts\.create \(optionally :s\)/);
    expect(() => bundle({ app: 'x', roots: [agent('b')], session: { exposed: [agent('b')] }, ...kinds({ s: { agents: 'narrator' } }) })).toThrow(/list of definitions/);
    expect(() => bundle({ app: 'x', roots: [agent('b')], session: { exposed: [agent('b')] }, ...kinds({ s: { agents: ['ghost'] } }) })).toThrow(/not a definition/);
    expect(() => bundle({ app: 'x', roots: [agent('b')], session: { exposed: [agent('b')] }, artifacts: {} } as never)).toThrow(/moved under uses.artifacts/);
    for (const name of ['search', 'read', 'artifact_list', 'artifact_write', 'artifact_patch', 'artifact_delete', 'artifact_pin', 'artifact_unpin']) {
      expect(isReservedToolName(name)).toBe(true);
    }
  });

  it('gives hooks ctx.artifacts over ctx.use("artifacts")', async () => {
    const calls: [string, unknown][] = [];
    const host: Host = {
      session: JSON.stringify({ id: 's1', vars: {}, inputs: {}, labels: {} }),
      agent: JSON.stringify({ id: 'a1', urn: 'rpg:table:1', name: 'table', parentId: '', status: 'running', phase: '', state: {} }),
      effect: () => '{}',
      call: async (op, args) => {
        const a = JSON.parse(args) as { module: string; method: string; args: unknown };
        calls.push([op, { module: a.module, method: a.method, args: a.args }]);
        switch (a.method) {
          case 'get':
            return JSON.stringify({ found: true, content: { name: 'Ana', hp: 7 }, info: { ref: 'sheet/ana@2', kind: 'sheet', name: 'ana', version: 2 } });
          case 'list':
            return JSON.stringify({ artifacts: [{ ref: 'sheet/ana@2' }] });
          default:
            return JSON.stringify({ ref: 'sheet/ana@3', version: 3 });
        }
      },
      log: () => {},
      journal: () => {},
    };
    const seen: unknown[] = [];
    const table = agent('table', { instructions: 'x' })
      .artifacts(['sheet'], { write: ['sheet'] })
      .tool({
        name: 'hurt',
        description: 'Lowers hp.',
        params: { type: 'object' },
        handler: async (_args, ctx) => {
          const got = await ctx.artifacts.get('sheet', 'ana');
          seen.push(got?.content, (await ctx.artifacts.list({ kind: 'sheet' })).length);
          await ctx.artifacts.patch('sheet', 'ana', { hp: 6 }, { ifVersion: 2 });
          return ctx.artifacts.put('sheet', 'bo', { name: 'Bo', hp: 9 }, { owner: 'p3' });
        },
      });
    const act = bundle({ app: 'rpg', roots: [table], session: { exposed: [table] }, uses: { artifacts: { kinds: { sheet } } } }).activate('table', host);
    expect(JSON.parse(await act.callTool('hurt', '{}'))).toEqual({ ref: 'sheet/ana@3', version: 3 });
    expect(seen).toEqual([{ name: 'Ana', hp: 7 }, 1]);
    expect(calls).toEqual([
      ['module.call', { module: 'artifacts', method: 'get', args: { kind: 'sheet', name: 'ana' } }],
      ['module.call', { module: 'artifacts', method: 'list', args: { kind: 'sheet', prefix: '' } }],
      ['module.call', { module: 'artifacts', method: 'patch', args: { kind: 'sheet', name: 'ana', patch: { hp: 6 }, ifVersion: 2 } }],
      ['module.call', { module: 'artifacts', method: 'write', args: { kind: 'sheet', name: 'bo', content: { name: 'Bo', hp: 9 }, owner: 'p3' } }],
    ]);
  });
});
