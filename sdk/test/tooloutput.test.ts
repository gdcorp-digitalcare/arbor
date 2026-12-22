// A tool's output schema, its before and after hooks, and the mock tool (docs/2026-10-21-design-eval.md
// §5.6): declared beside the tool, recorded in the manifest (agents[name].tool_output and
// mock_tools), handed to the host with the tool; the host runs the hooks around the handler or
// around an answer in its place.
import { describe, expect, it } from 'vitest';

import { agent, bundle, clientTool, fromPrompt, skill } from '../src/index';
import type { EffectKind, Host } from '../src/runtime';
import type { Json, JsonObject, ToolDef } from '../src/types';

function host(effects: { kind: EffectKind; payload: Json }[] = []): Host {
  return {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'a1', urn: 'x:a:1', name: 'a', parentId: '', status: 'running', phase: '', state: {} }),
    effect(kind: EffectKind, payload: string) {
      effects.push({ kind, payload: JSON.parse(payload) as Json });
      return '{}';
    },
    async call() {
      return '{}';
    },
    log() {},
    journal() {},
  };
}

const order = { type: 'object', properties: { id: { type: 'string' }, status: { enum: ['open', 'shipped'] } }, required: ['id', 'status'] };

const lookup: ToolDef = {
  name: 'lookup_order',
  description: 'Looks an order up.',
  params: { type: 'object', properties: { id: { type: 'string' } } },
  output: order,
  before: (args) => ({ ...args, region: 'eu' }),
  handler: (args) => ({ id: args['id'] as string, status: 'open' }),
  after: (result, args, ctx) => {
    ctx.setState({ last: (result as JsonObject)['id'] as string });
    return { order: result, region: args['region'] as string };
  },
};

const mock: ToolDef = { name: 'ship_order', description: 'Ships an order.', params: { type: 'object' }, output: order };

describe('a tool output schema', () => {
  it('is recorded in the manifest by tool name, a skill tool and a client tool included', () => {
    const sk = skill('orders', { description: 'Orders.', prompt: fromPrompt('orders_skill'), tools: [mock] });
    const pick = clientTool({ name: 'pick', description: 'Picks.', params: { type: 'object' }, output: { type: 'string' } });
    const m = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(lookup).tool(pick).skills([sk])] , session: { exposed: [agent('a', { instructions: 'x' }).tool(lookup).tool(pick).skills([sk])] } }).manifest();
    expect(m.agents['a']!.tool_output).toEqual({ lookup_order: order, pick: { type: 'string' }, ship_order: order });
    expect(m.agents['a']!.mock_tools).toEqual(['ship_order']);
    expect(m.agents['a']!.client_tools).toEqual([{ name: 'pick', description: 'Picks.', params: { type: 'object' }, output: { type: 'string' } }]);
  });

  it('names every own tool and its parameters in the manifest (tool_params), for the tool.<name> keys', () => {
    const sk = skill('orders', { description: 'Orders.', prompt: fromPrompt('orders_skill'), tools: [mock] });
    const pick = clientTool({ name: 'pick', description: 'Picks.', params: { type: 'object', properties: { b: {}, a: {} } } });
    const m = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(lookup).tool(pick).skills([sk])] , session: { exposed: [agent('a', { instructions: 'x' }).tool(lookup).tool(pick).skills([sk])] } }).manifest();
    expect(m.agents['a']!.tool_params).toEqual({ lookup_order: ['id'], pick: ['a', 'b'], ship_order: [] });
    expect('tool_params' in bundle({ app: 'x', roots: [agent('b', { instructions: 'x' })] , session: { exposed: [agent('b', { instructions: 'x' })] } }).manifest().agents['b']!).toBe(false);
  });

  it('is absent from the manifest when no tool declares one', () => {
    const plain: ToolDef = { name: 'ping', description: 'Pings.', params: { type: 'object' }, handler: () => null };
    const m = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(plain)] , session: { exposed: [agent('a', { instructions: 'x' }).tool(plain)] } }).manifest();
    expect('tool_output' in m.agents['a']!).toBe(false);
    expect('mock_tools' in m.agents['a']!).toBe(false);
  });

  it('reaches the host with the tool, with its hooks and whether it is a mock', () => {
    const act = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(lookup).tool(mock)] , session: { exposed: [agent('a', { instructions: 'x' }).tool(lookup).tool(mock)] } }).activate('a', host());
    const infos = JSON.parse(act.tools()) as { name: string; output?: Json; hooks?: string[]; mock?: boolean }[];
    const l = infos.find((t) => t.name === 'lookup_order')!;
    expect(l.output).toEqual(order);
    expect(l.hooks).toEqual(['before', 'after']);
    expect('mock' in l).toBe(false);
    const s = infos.find((t) => t.name === 'ship_order')!;
    expect(s.mock).toBe(true);
    expect('hooks' in s).toBe(false);
  });
});

describe('the hooks', () => {
  it('run apart from the handler, so the host can run them around an answer', async () => {
    const effects: { kind: EffectKind; payload: Json }[] = [];
    const act = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(lookup)] , session: { exposed: [agent('a', { instructions: 'x' }).tool(lookup)] } }).activate('a', host(effects));
    const args = await act.beforeTool('lookup_order', '{"id":"o-1"}');
    expect(JSON.parse(args)).toEqual({ id: 'o-1', region: 'eu' });
    expect(JSON.parse(await act.callTool('lookup_order', args))).toEqual({ id: 'o-1', status: 'open' });
    expect(effects).toEqual([]); // neither before nor the handler kept state
    const shown = await act.afterTool('lookup_order', '{"id":"o-9","status":"shipped"}', args);
    expect(JSON.parse(shown)).toEqual({ order: { id: 'o-9', status: 'shipped' }, region: 'eu' });
    expect(effects.map((e) => e.kind)).toEqual(['setState']); // after keeps the state, over whatever answered
  });

  it('are refused when the tool has none', async () => {
    const act = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(mock)] , session: { exposed: [agent('a', { instructions: 'x' }).tool(mock)] } }).activate('a', host());
    await expect(act.beforeTool('ship_order', '{}')).rejects.toThrow(/no before hook/);
    await expect(act.afterTool('ship_order', '{}', '{}')).rejects.toThrow(/no after hook/);
    await expect(act.callTool('ship_order', '{}')).rejects.toThrow(/mock tool; the model answers its calls/);
  });
});

describe('a mock tool', () => {
  it('is a tool with an output schema and no handler', () => {
    expect(() => agent('a', { instructions: 'x' }).tool(mock)).not.toThrow();
  });

  it('is refused at build without an output schema', () => {
    const bare = { name: 'ship_order', description: 'Ships.', params: { type: 'object' } } as ToolDef;
    expect(() => agent('a', { instructions: 'x' }).tool(bare)).toThrow(/needs a handler function, or an output schema to be a mock tool/);
    // a module's tools are checked by bundle() too
    const a = agent('a', { instructions: 'x' }).use({ name: 'mine', tools: [bare] });
    expect(() => bundle({ app: 'x', roots: [a] , session: { exposed: [a] } })).toThrow(/needs a handler function, or an output schema to be a mock tool/);
  });

  it('is refused when its output or hooks are not what they say', () => {
    const bad = (t: Partial<ToolDef>) => () => agent('a', { instructions: 'x' }).tool({ ...lookup, ...t } as ToolDef);
    expect(bad({ output: [] as never })).toThrow(/output must be a JSON Schema object/);
    expect(bad({ before: 'x' as never })).toThrow(/before must be a function/);
    expect(bad({ after: 1 as never })).toThrow(/after must be a function/);
  });
});
