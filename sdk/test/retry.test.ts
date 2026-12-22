// Retry on a tool (docs/2026-10-04-design-agent.md "Retry on a tool", tasks item 9): declared beside the tool,
// recorded in the manifest (agents[name].tool_retry, checked at build), handed to the loop with the
// tool; a handler throws a ToolError to say whether the same call may succeed later.
import { describe, expect, it } from 'vitest';

import { agent, bundle, fromPrompt, skill, ToolError } from '../src/index';
import type { EffectKind, Host } from '../src/runtime';
import type { Json, ToolDef } from '../src/types';

function host(): Host {
  return {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'a1', urn: 'x:a:1', name: 'a', parentId: '', status: 'running', phase: '', state: {} }),
    effect(_kind: EffectKind, _payload: string) {
      return '{}';
    },
    async call() {
      return '{}';
    },
    log() {},
    journal() {},
  };
}

const fetchTool: ToolDef = {
  name: 'fetch_order',
  description: 'Fetches an order.',
  params: { type: 'object' },
  retry: { attempts: 3, backoff: { initial: '500ms', max: '4s', factor: 2 }, deadline: '20s' },
  handler: () => {
    throw new ToolError('the order service is busy', { retryable: true });
  },
};

const plain: ToolDef = { name: 'ping', description: 'Pings.', params: { type: 'object' }, handler: () => ({ pong: true }) };

describe('a tool retry', () => {
  it('is recorded in the manifest by tool name, a skill tool the agent may load included', () => {
    const lookup: ToolDef = { name: 'lookup', description: 'Looks up.', params: { type: 'object' }, retry: { attempts: 2 }, handler: () => null };
    const sk = skill('orders', { description: 'Orders.', prompt: fromPrompt('orders_skill'), tools: [lookup] });
    const m = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(fetchTool).tool(plain).skills([sk])] , session: { exposed: [agent('a', { instructions: 'x' }).tool(fetchTool).tool(plain).skills([sk])] } }).manifest();
    expect(m.agents['a']!.tool_retry).toEqual({
      fetch_order: { attempts: 3, backoff: { initial: '500ms', max: '4s', factor: 2 }, deadline: '20s' },
      lookup: { attempts: 2 },
    });
  });

  it('is absent from the manifest when no tool declares one', () => {
    const m = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(plain)] , session: { exposed: [agent('a', { instructions: 'x' }).tool(plain)] } }).manifest();
    expect('tool_retry' in m.agents['a']!).toBe(false);
  });

  it('reaches the host with the tool', () => {
    const act = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(fetchTool).tool(plain)] , session: { exposed: [agent('a', { instructions: 'x' }).tool(fetchTool).tool(plain)] } }).activate('a', host());
    const infos = JSON.parse(act.tools()) as { name: string; retry?: Json }[];
    expect(infos.find((t) => t.name === 'fetch_order')!.retry).toEqual(fetchTool.retry);
    expect('retry' in infos.find((t) => t.name === 'ping')!).toBe(false);
  });

  it('is refused when it is not { attempts, backoff?, deadline? }', () => {
    const bad = (retry: unknown) => () => agent('a', { instructions: 'x' }).tool({ ...plain, retry } as ToolDef);
    expect(bad('3')).toThrow(/retry is \{ attempts, backoff\?, deadline\? \}/);
    expect(bad({ attempts: 2.5 })).toThrow(/retry\.attempts is a whole number/);
    expect(bad({ attempts: 2, backoff: 'fast' })).toThrow(/retry\.backoff is \{ initial\?, max\?, factor\? \}/);
    expect(bad({ attempts: 2, tries: 3 })).toThrow(/unknown retry option "tries"/);
    expect(bad({ attempts: 2, backoff: { factor: '2' } })).toThrow(/retry\.backoff\.factor is a number/);
  });
});

describe('ToolError', () => {
  it('carries a code, a reason and whether the call may succeed later', () => {
    const e = new ToolError('the order service is busy', { retryable: true });
    expect(e).toBeInstanceOf(Error);
    expect(e.message).toBe('the order service is busy');
    expect(e.reason).toBe('the order service is busy');
    expect(e.code).toBe('tool.failed');
    expect(e.retryable).toBe(true);
    expect((e as unknown as Record<string, unknown>)['__arborToolError']).toBe(true);
    const n = new ToolError('no such order', { code: 'tool.not_found' });
    expect(n.code).toBe('tool.not_found');
    expect(n.retryable).toBe(false);
  });

  it('is thrown out of the handler as is, for the host to read', async () => {
    const act = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(fetchTool)] , session: { exposed: [agent('a', { instructions: 'x' }).tool(fetchTool)] } }).activate('a', host());
    await expect(act.callTool('fetch_order', '{}')).rejects.toMatchObject({ code: 'tool.failed', retryable: true, __arborToolError: true });
  });
});
