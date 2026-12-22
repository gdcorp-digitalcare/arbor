import { describe, expect, it } from 'vitest';
import { actor, bundle } from '../src/index';
import type { BundleUses } from '../src/index';

// `uses` is typed for every module Arbor ships (docs/configuration-model.md §6), and keeps the index
// signature for a module a deployment adds.
describe('bundle({ uses }) typing', () => {
  const a = actor('a', { state: {} }).receive(async () => {});

  it('takes the shipped modules by their declarations, and another by its JSON', () => {
    const uses: BundleUses = { memory: {}, artifacts: {}, coding: {}, console: null, tickets: { queue: 'support' } };
    const b = bundle({ app: 'x', roots: [a], session: { exposed: [a] }, uses });
    expect(Object.keys(b.manifest().uses ?? {}).sort()).toEqual(['artifacts', 'console', 'coding', 'memory', 'tickets'].sort());
  });

  it('refuses a declaration the type says a module never takes', () => {
    // @ts-expect-error coding takes no configuration
    const coding: BundleUses = { coding: { repo: 'app' } };
    // @ts-expect-error the schedules are bundle({ schedules }), never uses
    const schedules: BundleUses = { schedules: {} };
    // @ts-expect-error an ingress names the outbound target
    const outbound: BundleUses = { outbound: {} };
    // @ts-expect-error quality is the operator's
    const quality: BundleUses = { quality: {} };
    expect([coding, schedules, outbound, quality]).toHaveLength(4);
  });
});
