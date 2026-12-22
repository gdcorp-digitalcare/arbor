// A script tool's annotations (docs/model.md §3.3): what a call does to the world, which the resume
// rule reads for a call in flight when the node died. Declared beside the tool, recorded in the
// manifest (agents[name].tool_annotations, checked at build) and handed to the loop with the tool.
import { describe, expect, it } from 'vitest';

import { agent, bundle, clientTool, fromPrompt, skill } from '../src/index';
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

const book: ToolDef = { name: 'book', description: 'Books.', params: { type: 'object' }, annotations: { idempotent: true }, handler: () => null };
const plain: ToolDef = { name: 'ping', description: 'Pings.', params: { type: 'object' }, handler: () => ({ pong: true }) };

describe('a tool annotation', () => {
  it('is recorded in the manifest by tool name, a skill tool the agent may load included', () => {
    const lookup: ToolDef = { name: 'lookup', description: 'Looks up.', params: { type: 'object' }, annotations: { readOnly: true }, handler: () => null };
    const sk = skill('orders', { description: 'Orders.', prompt: fromPrompt('orders_skill'), tools: [lookup] });
    const m = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(book).tool(plain).skills([sk])] , session: { exposed: [agent('a', { instructions: 'x' }).tool(book).tool(plain).skills([sk])] } }).manifest();
    expect(m.agents['a']!.tool_annotations).toEqual({ book: { idempotent: true }, lookup: { readOnly: true } });
  });

  it('is absent from the manifest when no tool declares one, or every one it declares is false', () => {
    const off: ToolDef = { ...plain, name: 'off', annotations: { destructive: false } };
    const m = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(plain).tool(off)] , session: { exposed: [agent('a', { instructions: 'x' }).tool(plain).tool(off)] } }).manifest();
    expect('tool_annotations' in m.agents['a']!).toBe(false);
  });

  it('reaches the host with the tool, beside needsApproval', () => {
    const wipe: ToolDef = { name: 'wipe', description: 'Wipes.', params: { type: 'object' }, annotations: { destructive: true }, needsApproval: true, handler: () => null };
    const act = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(book).tool(plain).tool(wipe)] , session: { exposed: [agent('a', { instructions: 'x' }).tool(book).tool(plain).tool(wipe)] } }).activate('a', host());
    const infos = JSON.parse(act.tools()) as { name: string; annotations?: Json }[];
    expect(infos.find((t) => t.name === 'book')!.annotations).toEqual({ idempotent: true });
    expect(infos.find((t) => t.name === 'wipe')!.annotations).toEqual({ destructive: true, needsApproval: true });
    expect('annotations' in infos.find((t) => t.name === 'ping')!).toBe(false);
  });

  it('is refused when it is not readOnly, idempotent or destructive, or says readOnly and destructive', () => {
    const bad = (annotations: unknown) => () => agent('a', { instructions: 'x' }).tool({ ...plain, annotations } as ToolDef);
    expect(bad('idempotent')).toThrow(/annotations is \{ readOnly\?, idempotent\?, destructive\?, interrupted\? \}/);
    expect(bad({ endsTurn: true })).toThrow(/unknown annotation "endsTurn"/);
    expect(bad({ needsApproval: true })).toThrow(/unknown annotation "needsApproval"/);
    expect(bad({ readOnly: 'yes' })).toThrow(/annotations\.readOnly is true or false/);
    expect(bad({ readOnly: true, destructive: true })).toThrow(/cannot be both readOnly and destructive/);
    expect(bad({ readOnly: true, idempotent: true })).not.toThrow();
  });
});

describe('a tool\'s interrupted setting', () => {
  const charge: ToolDef = { name: 'charge', description: 'Charges.', params: { type: 'object' }, annotations: { destructive: true, interrupted: 'ask' }, handler: () => null };
  const pick = clientTool({ name: 'pick', description: 'Picks.', params: { type: 'object' }, interrupted: 'unknown' });

  it('is recorded in the manifest beside the annotations, a client tool\'s included', () => {
    const a = () => agent('a', { instructions: 'x' }).tool(charge).tool(pick).tool(plain);
    const m = bundle({ app: 'x', roots: [a()], session: { exposed: [a()] } }).manifest();
    expect(m.agents['a']!.tool_annotations).toEqual({ charge: { destructive: true, interrupted: 'ask' }, pick: { interrupted: 'unknown' } });
  });

  it('reaches the host with the tool', () => {
    const a = () => agent('a', { instructions: 'x' }).tool(charge).tool(pick);
    const act = bundle({ app: 'x', roots: [a()], session: { exposed: [a()] } }).activate('a', host());
    const infos = JSON.parse(act.tools()) as { name: string; annotations?: Json }[];
    expect(infos.find((t) => t.name === 'charge')!.annotations).toEqual({ destructive: true, interrupted: 'ask' });
    expect(infos.find((t) => t.name === 'pick')!.annotations).toEqual({ interrupted: 'unknown' });
  });

  it('is one of replay, unknown, ask or park', () => {
    const bad = (interrupted: unknown) => () => agent('a', { instructions: 'x' }).tool({ ...plain, annotations: { interrupted } } as ToolDef);
    for (const v of ['replay', 'unknown', 'ask', 'park']) expect(bad(v)).not.toThrow();
    expect(bad('retry')).toThrow(/annotations\.interrupted is 'replay', 'unknown', 'ask' or 'park'/);
    expect(bad(true)).toThrow(/annotations\.interrupted is 'replay', 'unknown', 'ask' or 'park'/);
    expect(() => clientTool({ name: 'p', description: 'P.', params: { type: 'object' }, interrupted: 'later' as never })).toThrow(/interrupted is 'replay', 'unknown', 'ask' or 'park'/);
  });
});
