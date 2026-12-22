// The app Sessions mapper against bodies a real node sent (the design-kit
// node, 2026-11-09): care (three idle sessions on r2 and r3, four closed by
// their client), a page of its closed ones (limit 2, so it has a next), and
// seed-labels (one session parked on its steps cap).
import { afterEach, describe, expect, it, vi } from 'vitest';
import { appSessions, appSessionsOf, sessionsParams } from '../sessions';
import { handleOf } from '../words';
import type { WireAppSessions } from '../appWire';
import careJson from '../__fixtures__/view-app-sessions-care.json';
import pageJson from '../__fixtures__/view-app-sessions-care-page.json';
import labelsJson from '../__fixtures__/view-app-sessions-labels.json';

const CARE = careJson as unknown as WireAppSessions;
const PAGE = pageJson as unknown as WireAppSessions;
const LABELS = labelsJson as unknown as WireAppSessions;

describe('an app\'s view/sessions on the page', () => {
  const v = appSessionsOf(CARE);

  it('heads the app with the environment the view names, what latest runs, the retention and the first session', () => {
    expect(v.asOf).toBe(CARE.as_of);
    expect(v.head).toEqual({
      name: 'care', environment: 'local', state: 'serving',
      live: { ingress: 'latest', revision: 'r3' },
      retention: { archiveAfterDays: 14 },
      since: CARE.head.since,
    });
  });

  it('counts the states for the chips, and offers the revisions the sessions carry as rN', () => {
    expect(v.counts).toEqual({ running: 0, idle: 3, waiting: 0, parked: 0, closed: 4, archived: 0, needsMe: 0 });
    expect(v.facets).toEqual({ ingresses: ['latest'], revisions: ['r2', 'r3'], partitions: [] });
    expect(v.placements).toBe(1);
    expect(v.total).toBe(7);
    expect(v.next).toBeUndefined();
  });

  it('a row: no name of its own, no partition, the budget as its cap, the three who joined last', () => {
    const r = v.rows[0]!;
    const w = CARE.rows[0]!;
    expect(r).toEqual({
      id: w.id, label: '', state: 'idle', kind: 'live', outcome: null, needsMe: [],
      participants: { count: 1, first: ['p1'] },
      partition: '', ingress: 'latest', root: 'front', revision: 'r3', release: w.release, placement: 'care',
      spent: w.spent_micros, cap: 500000, steps: w.steps, opened: w.created_at, lastActivity: w.last_activity_at,
    });
    expect(r.externalId).toBeUndefined();
    expect(r.closedAt).toBeUndefined();
  });

  it('a closed row carries its outcome in the page\'s words and when it closed', () => {
    const closed = v.rows.filter((r) => r.state === 'closed');
    expect(closed).toHaveLength(4);
    expect(closed[0]!.outcome).toEqual({ status: 'cancelled', reason: 'closed_by_client' });
    expect(closed[0]!.closedAt).toBe(CARE.rows.find((r) => r.state === 'closed')!.closed_at);
  });

  it('a page short of the total answers its cursor as next', () => {
    const p = appSessionsOf(PAGE);
    expect(p.rows).toHaveLength(2);
    expect(p.total).toBe(4);
    expect(p.next).toBe(PAGE.next!.after);
    expect(p.next).toBe(PAGE.rows[1]!.id);
  });

  it('a parked session\'s needs-me item names its session, its reason in words and its verbs', () => {
    const l = appSessionsOf(LABELS);
    expect(l.counts.parked).toBe(1);
    expect(l.counts.needsMe).toBe(1);
    const parked = l.rows.find((r) => r.state === 'parked')!;
    expect(parked.needsMe).toEqual([{
      // its id beside its name, which the Operations page's link takes (keys.test.ts)
      kind: 'park', actor: 'front', agent: LABELS.rows.find((r) => r.state === 'parked')!.needs_me[0]!.agent, session: { id: parked.id },
      reason: 'cap reached: the session cap on steps was reached', since: LABELS.rows.find((r) => r.state === 'parked')!.needs_me[0]!.at,
      routes: { unpark: 'agent.unpark', caps: 'caps.set' },
    }]);
  });

  it('a replay names the session it replays and its fork point as a step of it; an archived fork has no step', () => {
    const w = { ...CARE, rows: [{ ...CARE.rows[0]!, kind: 'replay', forked_from: { session: 'care.origin', at: 12, step: 4 } }] };
    expect(appSessionsOf(w).rows[0]!.replayOf).toEqual({ session: 'care.origin', step: 4 });
    const archived = { ...CARE, rows: [{ ...CARE.rows[0]!, kind: 'replay', forked_from: { session: 'care.origin', at: 12 } }] };
    expect(appSessionsOf(archived).rows[0]!.replayOf).toEqual({ session: 'care.origin' });
  });

  it('an app with nothing published has no live revision and no first session', () => {
    const u = appSessionsOf({ ...CARE, head: { name: 'fresh', state: 'unpublished', retention: {} }, rows: [] });
    expect(u.head.live).toBeUndefined();
    expect(u.head.since).toBeUndefined();
    expect(u.head.retention).toEqual({});
    expect(u.head.environment).toBe(window.location.host);
  });
});

describe('the page\'s query as the view\'s parameters', () => {
  it('writes nothing for the default list', () => {
    expect(sessionsParams({})).toBe('');
  });

  it('writes every filter by its served name, a revision by its number', () => {
    const p = new URLSearchParams(sessionsParams({
      states: ['closed', 'archived'], needsMe: true, replays: true, ingress: 'latest', revision: 'r3', partition: 'acme',
      outcome: 'failed', openedWithin: '7d', text: 'TCK 1', id: 'care.x', limit: 10, after: 'care.y',
    }));
    expect(Object.fromEntries(p)).toEqual({
      state: 'closed,archived', needs_me: 'true', replays: 'true', ingress: 'latest', revision: '3', partition: 'acme',
      outcome: 'failed', opened_within: '7d', text: 'TCK 1', id: 'care.x', limit: '10', after: 'care.y',
    });
  });
});

describe('the loader', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('reads the app\'s view through the operator\'s door with the query', async () => {
    const fetch = vi.fn(async () => new Response(JSON.stringify(PAGE), { status: 200, headers: { 'content-type': 'application/json' } }));
    vi.stubGlobal('fetch', fetch);
    const v = await appSessions('care', { states: ['closed'], limit: 2 });
    expect(v.next).toBe(PAGE.next!.after);
    expect(String((fetch.mock.calls[0] as unknown[])[0])).toBe(`/v1/admin/apps/${'care'}/view/sessions?state=closed&limit=2`);
  });
});

describe('what a person calls a session', () => {
  it('its name label, by convention; without one, nothing (the page shows the short id)', () => {
    expect(handleOf([{ key: 'name', value: 'Ana, late parcel' }, { key: 'tier', value: 'gold' }])).toBe('Ana, late parcel');
    expect(handleOf([{ key: 'tier', value: 'gold' }])).toBeUndefined();
    expect(handleOf([{ key: 'name', value: '' }])).toBeUndefined();
    expect(handleOf()).toBeUndefined();
  });

  it('a row is named by its name label when it has one, never by its external id', () => {
    const named: WireAppSessions = { ...CARE, rows: [{ ...CARE.rows[0]!, external_id: 'ticket-4411', labels: [{ key: 'ingress', value: 'latest' }, { key: 'name', value: 'Ana, late parcel' }] }] };
    expect(appSessionsOf(named).rows[0]!).toMatchObject({ label: 'Ana, late parcel', externalId: 'ticket-4411' });
    const plain: WireAppSessions = { ...CARE, rows: [{ ...CARE.rows[0]!, external_id: 'ticket-4411', labels: [{ key: 'ingress', value: 'latest' }] }] };
    expect(appSessionsOf(plain).rows[0]!).toMatchObject({ label: '', externalId: 'ticket-4411' });
  });
});
