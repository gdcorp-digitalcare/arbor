import { describe, expect, it } from 'vitest';

import { agent, bundle, supervisor, supervisorInstructions } from '../src/index';

describe('supervisor()', () => {
  it('emits the supervisor shape: marker, forest wiretap on events, batched wake, supervisor tools, a recall table; app notes come from uses.memory', () => {
    const r = supervisor();
    expect(r.name).toBe('supervisor');
    const m = bundle({ app: 'x', roots: [agent('front'), r], session: { exposed: [agent('front'), r] }, uses: { memory: { scopes: ['app/all'] } } }).manifest();
    expect(m.uses).toEqual({ memory: { scopes: ['app/all'] } });
    expect(m.roots).toEqual(['front', 'supervisor']);
    expect(m.agents['supervisor']).toEqual({
      instructions: supervisorInstructions,
      modules: {
        supervisor: {},
        wiretap: { source: '*', descendants: true, events: ['park', 'cap_reached', 'turn_crashed'], inbound: [], outbound: [] },
        wake: { on: ['wiretap'], batch: { count: 5, within: '5s' } },
        tools: { select: ['supervisor.*'] },
        context: { max_memory: 50 },
      },
    });
    expect(r.modules.find((x) => x.name === 'supervisor')?.host).toBe('supervisor');
  });

  it('the instructions say who it is, what to do, and what never to do', () => {
    for (const s of ['supervisor.inspect', 'supervisor.diagnosis', 'heal', 'observe', 'unpark', 'invent', 'Act first, then write the diagnosis; the diagnosis ends your turn.']) {
      expect(supervisorInstructions).toContain(s);
    }
  });

  it('takes a name, appended instructions, and a model role', () => {
    const r = supervisor({ name: 'warden', instructions: 'This app parks on long invoices; say so.', model: 'smart' });
    expect(r.name).toBe('warden');
    expect(r.config.instructions).toBe(`${supervisorInstructions}\n\nThis app parks on long invoices; say so.`);
    expect(r.config.model).toBe('smart');
    expect(r.config.defaults).toBeUndefined();
    expect(supervisor().config.model).toBeUndefined();
    expect(() => supervisor({ model: 'gemma4:26b' })).toThrow(/not a model role name/);
    expect(() => supervisor({ name: 'bad name' })).toThrow(/must be non-empty/);
  });

  it('is an ordinary definition: capabilities can still be added', () => {
    const r = supervisor().hooks({ boot: () => {} });
    expect(typeof r.hookSet.boot).toBe('function');
  });
});

describe("wiretap('*')", () => {
  it('taps the whole forest: no ref, no bundle lookup, allowed with or without events', () => {
    const w = agent('w').wiretap('*', { outbound: ['reply'] });
    expect(w.modules[0]?.config).toEqual({ source: '*', outbound: ['reply'] });
    expect(w.modules[0]?.refs).toEqual([]);
    expect(Object.keys(bundle({ app: 'x', roots: [w] , session: { exposed: [w] } }).manifest().agents)).toEqual(['w']);
  });

  it('events: ledger event kinds, copied; a bad one throws', () => {
    const kinds = ['park'];
    const w = agent('w').wiretap('*', { events: kinds });
    kinds.push('mutated');
    expect(w.modules[0]?.config).toEqual({ source: '*', events: ['park'] });
    expect(() => agent('w').wiretap('*', { events: [''] })).toThrow(/event kind/);
    expect(() => agent('w').wiretap('*', { events: ['Park!'] })).toThrow(/event kind/);
    expect(() => agent('w').wiretap('*', { events: 'park' as unknown as string[] })).toThrow(/events/);
  });

  it('a named source still has to be in the bundle', () => {
    expect(() => bundle({ app: 'x', roots: [agent('w').wiretap('ghost', { events: ['park'] })] , session: { exposed: [agent('w').wiretap('ghost', { events: ['park'] })] } })).toThrow(/wiretaps "ghost"/);
  });
});
