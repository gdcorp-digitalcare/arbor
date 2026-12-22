import { describe, expect, it } from 'vitest';

import { actor, bundle } from '../src/index';
import type { ScheduleDecl } from '../src/index';

const front = actor('front', { receive() {} });
const web = actor('web', { receive() {} });

describe('bundle({ schedules }) (docs/scripting.md "Schedules")', () => {
  it('writes the declared schedules into the manifest, after everything else, each root by name', () => {
    const m = bundle({
      app: 'brief',
      roots: [front, web],
      inputs: { customer: 'string' },
      session: { partition: { by: 'customer', mode: 'one' }, exposed: [front] },
      schedules: {
        morning: { text: 'brief me', description: 'the morning brief', root: 'front' },
        tick: { kind: 'client_event', payload: { type: 'tick' }, root: web, partition: 'acme' },
        'night-run': { payload: { text: 'night' }, root: front },
      },
    }).manifest();
    expect(m.schedules).toEqual({
      morning: { text: 'brief me', description: 'the morning brief', root: 'front' },
      tick: { kind: 'client_event', payload: { type: 'tick' }, root: 'web', partition: 'acme' },
      'night-run': { payload: { text: 'night' }, root: 'front' },
    });
    expect(Object.keys(m).slice(-1)).toEqual(['schedules']);
  });

  it('writes no schedules key without schedules', () => {
    expect('schedules' in bundle({ app: 'brief', roots: [front] , session: { exposed: [front] } }).manifest()).toBe(false);
    expect('schedules' in bundle({ app: 'brief', roots: [front], session: { exposed: [front] }, schedules: {} }).manifest()).toBe(false);
  });

  it('refuses a schedule that names a gateway, naming the root instead', () => {
    expect(() => bundle({ app: 'brief', roots: [front], session: { exposed: [front] }, schedules: { m: { text: 'x', gateway: 'front' } as never } })).toThrow(
      'schedules.m.gateway is gone: a schedule names the root it posts to (root)',
    );
  });

  it('throws on a declaration the manifest would refuse', () => {
    const refused: [string, Record<string, ScheduleDecl>][] = [
      ['a schedule name is', { Morning: { text: 'x', root: 'front' } }],
      ['a text or a payload, not both', { m: { text: 'x', payload: { a: 1 }, root: 'front' } }],
      ['posts something', { m: { root: 'front' } }],
      ['payload is an object', { m: { payload: [1] as never, root: 'front' } }],
      ['kind is user_msg or client_event', { m: { kind: 'wake' as never, payload: {}, root: 'front' } }],
      ['a text is a user message', { m: { text: 'x', kind: 'client_event', root: 'front' } }],
      ['a root of the bundle', { m: { text: 'x', root: 42 as never } }],
      ['declares no partition', { m: { text: 'x', partition: 'acme', root: 'front' } }],
    ];
    for (const [msg, schedules] of refused) {
      expect(() => bundle({ app: 'brief', roots: [front], session: { exposed: [front] }, schedules }), JSON.stringify(schedules)).toThrow(msg);
    }
    expect(() =>
      bundle({ app: 'brief', roots: [front], inputs: { customer: 'string' }, session: { partition: 'customer' }, schedules: { m: { text: 'x', partition: 'no spaces', root: 'front' } } }),
    ).toThrow('a partition is');
  });
});
