// The run tool (docs/scripting.md "The run tool"): `.run()` gives an agent the runtime's `run`, whose
// argument is a program over the agent's tools. Declared in the manifest as the run module; off unless
// declared; `run` is a reserved tool name.
import { describe, expect, it } from 'vitest';

import { agent, bundle, isReservedToolName } from '../src/index';
import type { ToolDef } from '../src/types';

const plain: ToolDef = { name: 'ping', description: 'Pings.', params: { type: 'object' }, handler: () => ({ pong: true }) };

describe('the run tool', () => {
  it('is the run module in the manifest, with the limits it was given', () => {
    const m = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(plain).run({ maxCalls: 20, timeout: '30s' })] , session: { exposed: [agent('a', { instructions: 'x' }).tool(plain).run({ maxCalls: 20, timeout: '30s' })] } }).manifest();
    expect(m.agents['a']!.modules['run']).toEqual({ max_calls: 20, timeout: '30s' });
    const d = bundle({ app: 'x', roots: [agent('b', { instructions: 'x' }).run()] , session: { exposed: [agent('b', { instructions: 'x' }).run()] } }).manifest();
    expect(d.agents['b']!.modules['run']).toEqual({});
  });

  it('is absent unless declared', () => {
    const m = bundle({ app: 'x', roots: [agent('a', { instructions: 'x' }).tool(plain)] , session: { exposed: [agent('a', { instructions: 'x' }).tool(plain)] } }).manifest();
    expect('run' in m.agents['a']!.modules).toBe(false);
  });

  it('refuses limits out of range and options it does not know', () => {
    const a = agent('a', { instructions: 'x' });
    expect(() => a.run({ maxCalls: 0 })).toThrow(/maxCalls is a whole number from 1 to 500/);
    expect(() => a.run({ maxCalls: 501 })).toThrow(/maxCalls is a whole number from 1 to 500/);
    expect(() => a.run({ timeout: true as never })).toThrow(/timeout is a duration/);
    expect(() => a.run({ steps: 3 } as never)).toThrow(/unknown option "steps"/);
    expect(() => a.run().run()).toThrow(/attached twice/);
  });

  it('is a reserved tool name: no script tool may take it', () => {
    expect(isReservedToolName('run')).toBe(true);
    expect(() => agent('a', { instructions: 'x' }).tool({ ...plain, name: 'run' })).toThrow(/run is a platform tool/);
  });
});
