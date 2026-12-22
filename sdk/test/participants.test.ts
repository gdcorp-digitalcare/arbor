import { describe, expect, it } from 'vitest';

import { agent, bundle, implicitParticipantRole, type ParticipantInfo, type Speaker } from '../src/index';
import type { Host } from '../src/runtime';
import type { AnyMessage, Message } from '../src/types';
import { phase } from './phase';

describe('participants in the manifest (model.md §4 "Participants")', () => {
  it('emits the bundle roles with join spelled out, and a root\'s .participants() as agents[].participants', () => {
    const front = agent('front', { instructions: 'help' }).participants(['customer', 'staff']);
    const side = agent('side', { instructions: 'watch' });
    const b = bundle({
      app: 'support',
      roots: [front, side],
      session: { roles: { customer: { max: 1, principal: true }, staff: { max: 3, join: 'invite' } }, exposed: [front] },
    });
    const m = b.manifest();
    expect(m.session?.roles).toEqual({
      customer: { max: 1, principal: true, join: 'self' },
      staff: { max: 3, join: 'invite' },
    });
    expect(m.agents['front']!.participants).toEqual(['customer', 'staff']);
    expect(m.agents['side']).not.toHaveProperty('participants');
    expect(Object.keys(m)[2]).toBe('session');
  });

  it('omits the roles when the bundle declares none (the implicit user role)', () => {
    const m = bundle({ app: 'x', roots: [agent('a', { instructions: 'hi' })], session: { exposed: ['a'] } }).manifest();
    expect(m.session).not.toHaveProperty('roles');
    expect(m.agents['a']).not.toHaveProperty('participants');
    expect(implicitParticipantRole).toBe('user');
  });

  it('extend() keeps the roles of the definition it extends', () => {
    const base = agent('front', { instructions: 'a' }).participants(['customer', 'staff']);
    expect(base.participantRoles).toEqual(['customer', 'staff']);
    const m = bundle({
      app: 'x',
      roots: [base],
      session: { roles: { customer: { max: 1, principal: true }, staff: { max: 1 } } },
    }).manifest();
    expect(m.agents['front']!.participants).toEqual(['customer', 'staff']);
  });

  it.each([
    [{}, /declares no role/],
    [{ customer: { max: 1 } }, /exactly one principal role, got 0/],
    [{ a: { max: 1, principal: true }, b: { max: 1, principal: true } }, /exactly one principal role, got 2/],
    [{ customer: { max: 0, principal: true } }, /customer\.max must be a whole number, 1 or more/],
    [{ customer: { max: 1.5, principal: true } }, /customer\.max/],
    [{ customer: { max: 1, principal: true, join: 'door' } }, /customer\.join must be self or invite/],
    [{ 'bad role': { max: 1, principal: true } }, /"bad role" is not a valid role name/],
    [{ 'a:b': { max: 1, principal: true } }, /"a:b" is not a valid role name/],
    [{ Staff: { max: 1, principal: true } }, /"Staff" is not a valid role name/],
    [{ ['g'.repeat(33)]: { max: 1, principal: true } }, /is not a valid role name/],
  ])('refuses a bad session.roles declaration %j', (roles, re) => {
    const a = agent('a', { instructions: 'x' });
    expect(() => bundle({ app: 'x', roots: [a], session: { roles: roles as never } })).toThrow(re);
  });

  it('.participants() refuses an empty list, a bad or repeated role, and a second call', () => {
    const a = agent('a', { instructions: 'x' });
    expect(() => a.participants([])).toThrow(/at least one role/);
    expect(() => a.participants(['two words'])).toThrow(/not a valid role name/);
    expect(() => a.participants(['staff', 'staff'])).toThrow(/listed twice/);
    expect(() => a.participants(['staff']).participants(['customer'])).toThrow(/called twice/);
  });

  it('only a root may declare participants', () => {
    const child = agent('child', { instructions: 'x' }).participants(['user']);
    const root = agent('root', { instructions: 'y' }).subagents(child);
    expect(() => bundle({ app: 'x', roots: [root] , session: { exposed: [root] } })).toThrow(/only a root talks to participants/);
  });

  it('leaves an undeclared role to the linter (participants/undeclared-role)', () => {
    const a = agent('a', { instructions: 'x' }).participants(['staff']);
    expect(bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).manifest().agents['a']!.participants).toEqual(['staff']);
  });
});

describe('route modes (.instance(), model.md §4 "Route modes")', () => {
  it('emits .instance() as agents[].instance; singleton and undefined are omitted', () => {
    const table = agent('table', { instructions: 'x' });
    const whisper = agent('whisper', { instructions: 'y' }).instance('participant');
    const byRole = agent('byRole', { instructions: 'z' }).instance('role');
    const byLabel = agent('byLabel', { instructions: 'w' }).instance('label:chapter');
    const explicitSingleton = agent('single', { instructions: 'v' }).instance('singleton');
    const m = bundle({ app: 'x', roots: [table, whisper, byRole, byLabel, explicitSingleton], session: { exposed: [table, whisper, byRole, byLabel, explicitSingleton] }, labels: { chapter: 'string' } }).manifest();
    expect(m.agents['table']).not.toHaveProperty('instance');
    expect(m.agents['whisper']!.instance).toBe('participant');
    expect(m.agents['byRole']!.instance).toBe('role');
    expect(m.agents['byLabel']!.instance).toBe('label:chapter');
    expect(m.agents['single']).not.toHaveProperty('instance');
  });

  it('.instance() refuses a malformed mode, an empty label key, and a second call', () => {
    const a = agent('a', { instructions: 'x' });
    expect(() => a.instance('bogus' as never)).toThrow(/singleton.*participant.*role.*label/);
    expect(() => a.instance('label:' as never)).toThrow(/singleton.*participant.*role.*label/);
    expect(() => a.instance('label:has space' as never)).toThrow(/singleton.*participant.*role.*label/);
    expect(() => a.instance('participant').instance('role')).toThrow(/called twice/);
  });

  it('extend() keeps the instance mode of the definition it extends', () => {
    const base = agent('whisper', { instructions: 'a' }).instance('participant');
    expect(base.instanceMode).toBe('participant');
    const m = bundle({ app: 'x', roots: [base] , session: { exposed: [base] } }).manifest();
    expect(m.agents['whisper']!.instance).toBe('participant');
  });

  it('leaves "not a root" and "unknown label" to the linter (instance/not-a-root, instance/unknown-label)', () => {
    const child = agent('child', { instructions: 'x' }).instance('participant');
    const root = agent('root', { instructions: 'y' }).subagents(child);
    const m = bundle({ app: 'x', roots: [root] , session: { exposed: [root] } }).manifest();
    expect(m.agents['child']!.instance).toBe('participant');

    const labeled = agent('labeled', { instructions: 'z' }).instance('label:nope');
    const m2 = bundle({ app: 'x', roots: [labeled] , session: { exposed: [labeled] } }).manifest();
    expect(m2.agents['labeled']!.instance).toBe('label:nope');
  });
});

describe('ctx.participants', () => {
  const host = (participants?: ParticipantInfo[]): Host => ({
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'a1', urn: 'x:a:1', name: 'a', parentId: '', status: 'running', phase: '', state: {} }),
    ...(participants ? { participants: JSON.stringify(participants) } : {}),
    effect: () => '{}',
    call: async () => JSON.stringify({ reply: null, streamed: false }),
    log: () => {},
    journal: () => {},
  });
  const said = (text: string, speaker?: Speaker): Message<'user_msg'> => ({
    seq: 1,
    id: 'm1',
    kind: 'user_msg',
    from: '',
    payload: { text },
    deliverAt: '2026-01-01T00:00:00Z',
    createdAt: '2026-01-01T00:00:00Z',
    traceContext: '',
    ...(speaker ? { speaker } : {}),
  });

  it('lists the present participants the host hands over, and the speaker of each user message', async () => {
    const seen: { participants: readonly ParticipantInfo[]; speakers: (Speaker | undefined)[] }[] = [];
    const a = agent('a', { instructions: 'x' })
      .participants(['customer', 'staff'])
      .hooks({
        beforeTurn: (ctx) => {
          const speakers = ctx.messages.map((m: AnyMessage) => (m.kind === 'user_msg' ? m.speaker : undefined));
          seen.push({ participants: ctx.participants, speakers });
        },
      });
    const b = bundle({ app: 'x', roots: [a], session: { roles: { customer: { max: 1, principal: true }, staff: { max: 2 } } } });
    const ps: ParticipantInfo[] = [
      { id: 'p1', role: 'customer', present: true },
      { id: 'p2', role: 'staff', name: 'Sam', present: true },
    ];
    await b.activate('a', host(ps)).receive(phase('turn', JSON.stringify([said('hi', { participant: 'p2', role: 'staff' }), said('op')])));
    expect(seen).toEqual([{ participants: ps, speakers: [{ participant: 'p2', role: 'staff' }, undefined] }]);
    expect(Object.isFrozen(seen[0]!.participants)).toBe(true);
  });

  it('is empty when the host hands none', async () => {
    let n = -1;
    const a = agent('a', { instructions: 'x' }).hooks({ beforeTurn: (ctx) => void (n = ctx.participants.length) });
    await bundle({ app: 'x', roots: [a] , session: { exposed: [a] } }).activate('a', host()).receive(phase('turn', '[]'));
    expect(n).toBe(0);
  });
});
