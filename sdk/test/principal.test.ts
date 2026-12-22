import { describe, expect, it } from 'vitest';

import { actor, agent, bundle, extend } from '../src/index';

// Principals (docs/2026-11-10-design-connections.md §1): who a root's rows act for.

describe('.principal()', () => {
  it("emits a declared principal as agents[].principal; undeclared is the app's and omitted", () => {
    const desk = agent('desk', { instructions: 'x' }).principal('opener');
    const seat = actor('seat', { receive() {} }).instance('participant').principal('opener');
    const board = agent('board', { instructions: 'y' });
    const plain = agent('plain', { instructions: 'z' }).principal('app');
    const m = bundle({ app: 'x', roots: [desk, seat, board, plain], session: { exposed: [desk, seat, board, plain] } }).manifest();
    expect(m.agents['desk']!.principal).toBe('opener');
    expect(m.agents['seat']!.principal).toBe('opener');
    expect(m.agents['board']).not.toHaveProperty('principal');
    expect(m.agents['plain']!.principal).toBe('app');
    expect(desk.principalDecl).toBe('opener');
    expect(seat.principalDecl).toBe('opener');
  });

  it('refuses a value that is not one and a second call', () => {
    const a = agent('a', { instructions: 'x' });
    expect(() => a.principal('customer' as never)).toThrow(/'app' or 'opener'/);
    expect(() => a.principal('opener').principal('app')).toThrow(/called twice/);
    expect(() => actor('b', { receive() {} }).principal('app').principal('app')).toThrow(/called twice/);
  });

  it('extend() keeps the declaration', () => {
    const base = agent('desk', { instructions: 'x' }).principal('opener');
    expect(extend(base, { name: 'desk2' }).principalDecl).toBe('opener');
  });

  it('leaves "not a root" to the linter (principal/not-a-root): the SDK does not know the roots yet', () => {
    const child = agent('child', { instructions: 'x' }).principal('opener');
    const root = agent('root', { instructions: 'y' }).subagents(child);
    const m = bundle({ app: 'x', roots: [root], session: { exposed: [root] } }).manifest();
    expect(m.agents['child']!.principal).toBe('opener');
  });
});
