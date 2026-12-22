// What a definition says of itself (`.describe()`) and what an exposed root carries for an edge
// (`annotations`): protocol-neutral declarations the manifest carries and the kernel never reads
// (docs/scripting.md "Describe and annotations").
import { describe, expect, it } from 'vitest';

import { actor, agent, bundle, extend, CANCEL_EVENT, isCancel } from '../src/index';

describe('describe()', () => {
  it('lands on the manifest for an agent and an actor', () => {
    const front = agent('front', { instructions: 'help' }).describe({
      summary: 'The front desk', description: 'Answers questions about orders.', tags: ['support', 'orders'], examples: ['Where is my order?'],
    });
    const clock = actor('clock', { receive: () => {} }).describe({ summary: 'Keeps time' });
    const m = bundle({ app: 'desk', roots: [front, clock], session: { exposed: [front] } }).manifest();
    expect(m.agents['front']!.describe).toEqual({ summary: 'The front desk', description: 'Answers questions about orders.', tags: ['support', 'orders'], examples: ['Where is my order?'] });
    expect(m.agents['clock']!.describe).toEqual({ summary: 'Keeps time' });
  });

  it('is absent when not called, and survives extend()', () => {
    const plain = agent('plain', { instructions: 'x' });
    const said = plain.describe({ summary: 's' });
    const m = bundle({ app: 'desk', roots: [plain, extend(said, { name: 'copy' })], session: { exposed: [plain] } }).manifest();
    expect(m.agents['plain']!.describe).toBeUndefined();
    expect(m.agents['copy']!.describe).toEqual({ summary: 's' });
  });

  it('refuses a second call, an unknown field and a bad shape', () => {
    const a = agent('a', { instructions: 'x' }).describe({ summary: 's' });
    expect(() => a.describe({ summary: 't' })).toThrow(/called twice/);
    expect(() => agent('b').describe({ title: 'x' } as never)).toThrow(/unknown field "title"/);
    expect(() => agent('b').describe({ tags: 'x' } as never)).toThrow(/tags is a list of strings/);
    expect(() => agent('b').describe({ summary: 'one\ntwo' })).toThrow(/one line/);
    expect(() => actor('c').describe({ examples: [''] })).toThrow(/empty/);
  });
});

describe('exposed annotations', () => {
  it('land on the exposed entry as given', () => {
    const front = agent('front', { instructions: 'help' });
    const m = bundle({
      app: 'desk', roots: [front],
      session: { exposed: [{ root: front, annotations: { 'a2a.provider': { organization: 'Acme', url: 'https://acme.test' } } }] },
    }).manifest();
    expect(m.session!.exposed).toEqual([{ root: 'front', annotations: { 'a2a.provider': { organization: 'Acme', url: 'https://acme.test' } } }]);
  });

  it('refuse a key that is not namespaced, a value that is not JSON, and too much', () => {
    const front = agent('front', { instructions: 'help' });
    const open = (annotations: unknown) => bundle({ app: 'desk', roots: [front], session: { exposed: [{ root: front, annotations: annotations as never }] } });
    expect(() => open({ skills: [] })).toThrow(/<consumer>\.<key>/);
    expect(() => open({ 'a2a.x': undefined })).toThrow(/a JSON value/);
    expect(() => open({ 'a2a.x': 'y'.repeat(17 * 1024) })).toThrow(/16 KiB/);
    expect(() => open([])).toThrow(/annotations is an object/);
  });
});

describe('the cancel event', () => {
  it('is a reserved client event every root may receive', () => {
    expect(CANCEL_EVENT).toBe('cancel');
    expect(isCancel({ subtype: 'cancel', task: 's1:4' })).toBe(true);
    expect(isCancel({ subtype: 'other' })).toBe(false);
    expect(isCancel(null)).toBe(false);
  });
});
