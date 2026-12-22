// The Sessions mock: the app mock's twelve live sessions with what the list
// adds, a page of closed ones with outcomes (the oldest archived), two replays;
// filtered, counted and paged as the view says; and its own opens and closes
// as it ticks, on top of the app mock's.
import { beforeEach, describe, expect, it } from 'vitest';
import { appSessions, appSessionsView, composeSessions, matchesText, resetLiveSessionsMocks, sessionsLayer, tickSessions } from '../mock/sessions';
import { appOverviewView, liveAppMock, resetLiveAppMocks, tickApp } from '../mock/app';
import { SESSION } from '../../story/pages/session-fixture';
import { SESSIONS_PAGE } from '../sessionsViews';

function seeded(seed: number) {
  let s = seed >>> 0;
  return () => { s = (Math.imul(s, 1664525) + 1013904223) >>> 0; return s / 4294967296; };
}

describe('the Sessions mock at the fixture\'s moment', () => {
  it('the default list: no replays, no archived rows, newest first, a page of 25 and a next', () => {
    const v = appSessionsView();
    expect(v.asOf).toBe(SESSION.now.toISOString());
    expect(v.head).toMatchObject({ name: 'support', environment: 'local', state: 'serving', live: { ingress: 'latest', revision: 'r2' }, retention: { archiveAfterDays: 7 } });
    expect(v.rows).toHaveLength(SESSIONS_PAGE);
    expect(v.rows.every((r) => r.kind === 'live' && r.state !== 'archived')).toBe(true);
    const opened = v.rows.map((r) => r.opened);
    expect(opened).toEqual([...opened].sort().reverse());
    expect(v.rows[0]!.id).toBe(SESSION.id);
    // 12 live and 21 closed
    expect(v.total).toBe(33);
    expect(v.next).toBeDefined();
    expect(v.placements).toBe(1);
  });

  it('the live rows are the app mock\'s, with their items, the caller\'s key and the rest', () => {
    const app = appOverviewView();
    const v = appSessionsView();
    const live = v.rows.filter((r) => r.closedAt === undefined);
    expect(live.map((r) => r.id).sort()).toEqual(app.sessions.rows.map((r) => r.id).sort());
    const main = live.find((r) => r.id === SESSION.id)!;
    expect(main).toMatchObject({ label: 'support-main', state: 'waiting', externalId: 'TCK-48213', partition: 'default', ingress: 'latest', root: 'front', revision: 'r2', steps: SESSION.steps, outcome: null });
    expect(main.needsMe.map((n) => n.kind)).toEqual(['held', 'failed']);
    expect(main.participants.count).toBe(15);
    expect(main.participants.first).toHaveLength(3);
    const parked = live.find((r) => r.label === 'billing-dispute')!;
    expect(parked.state).toBe('parked');
    expect(parked.needsMe.map((n) => n.kind)).toEqual(['park']);
    expect(live.find((r) => r.label === 'address-change')!.externalId).toBeUndefined();
  });

  it('the counts: every state but under the other filters, needs me the sessions with an item', () => {
    const v = appSessionsView();
    expect(v.counts).toEqual({ running: 4, waiting: 1, parked: 1, idle: 6, closed: 21, archived: 6, needsMe: 2 });
  });

  it('archived rows come only when asked for, each with its archive time', () => {
    const v = appSessionsView('support', { states: ['archived'] });
    expect(v.rows).toHaveLength(6);
    expect(v.rows.every((r) => r.state === 'archived' && r.archivedAt !== undefined && r.outcome !== null)).toBe(true);
  });

  it('replays: hidden by default, shown when asked, the running one and the closed one, each naming its origin', () => {
    expect(appSessionsView('support', { text: 'support-main' }).rows.map((r) => r.kind)).toEqual(['live']);
    const shown = appSessionsView('support', { replays: true, limit: 100 });
    const replays = shown.rows.filter((r) => r.kind === 'replay');
    expect(replays.map((r) => [r.label, r.state])).toEqual([['support-main', 'running'], ['billing-dispute', 'closed']]);
    expect(replays[0]!.replayOf).toEqual({ session: SESSION.id, step: 20 });
    expect(shown.total).toBe(35);
  });

  it('the text matches a label, an id prefix and an external id', () => {
    expect(appSessionsView('support', { text: 'TCK-4815' }).rows.map((r) => r.externalId)).toEqual(['TCK-48151']);
    expect(appSessionsView('support', { text: 'tck-48213' }).rows.map((r) => r.id)).toEqual([SESSION.id]);
    expect(appSessionsView('support', { text: '0ee431' }).rows.map((r) => r.label)).toEqual(['support-main']);
    expect(appSessionsView('support', { text: 'carrier:' }).rows.map((r) => r.ingress)).toEqual(['partners', 'partners', 'partners']);
    expect(appSessionsView('support', { text: 'GIFT' }).rows.every((r) => r.label === 'gift-card')).toBe(true);
    const row = appSessionsView().rows[0]!;
    // an id matches from its start only
    expect(matchesText(row, row.id.slice(4, 12))).toBe(false);
  });

  it('the filters: states, needs me, ingress, revision, partition, outcome, time range', () => {
    expect(appSessionsView('support', { states: ['running', 'waiting'] }).rows.every((r) => r.state === 'running' || r.state === 'waiting')).toBe(true);
    expect(appSessionsView('support', { needsMe: true }).rows.map((r) => r.label)).toEqual(['support-main', 'billing-dispute']);
    expect(appSessionsView('support', { ingress: 'partners' }).rows.every((r) => r.ingress === 'partners')).toBe(true);
    expect(appSessionsView('support', { revision: 'r1', limit: 100 }).rows.every((r) => r.revision === 'r1')).toBe(true);
    expect(appSessionsView('support', { partition: 'acme', limit: 100 }).rows.every((r) => r.partition === 'acme')).toBe(true);
    const failed = appSessionsView('support', { outcome: 'failed' });
    expect(failed.rows.map((r) => r.label)).toEqual(['billing-question', 'damaged-item']);
    const day = appSessionsView('support', { openedWithin: '24h', limit: 100 });
    expect(day.rows.every((r) => SESSION.now.getTime() - Date.parse(r.opened) <= 86_400_000)).toBe(true);
    expect(day.total).toBe(22);
    // the counts follow the other filters
    expect(appSessionsView('support', { ingress: 'partners' }).counts).toMatchObject({ idle: 1, closed: 2, running: 0 });
  });

  it('paging: after the cursor, no row twice, none lost, the last page has no next', () => {
    const first = appSessionsView('support', { limit: 10 });
    const second = appSessionsView('support', { limit: 10, after: first.next! });
    const third = appSessionsView('support', { limit: 10, after: second.next! });
    const fourth = appSessionsView('support', { limit: 10, after: third.next! });
    const ids = [first, second, third, fourth].flatMap((p) => p.rows.map((r) => r.id));
    expect(new Set(ids).size).toBe(33);
    expect(fourth.rows).toHaveLength(3);
    expect(fourth.next).toBeUndefined();
  });

  it('one session by id, whatever the filters say (the drawer\'s read)', () => {
    const replay = appSessionsView('support', { replays: true, limit: 100 }).rows.find((r) => r.kind === 'replay')!;
    expect(appSessionsView('support', { id: replay.id }).rows.map((r) => r.id)).toEqual([replay.id]);
    expect(appSessionsView('support', { id: 'nope' }).rows).toEqual([]);
  });
});

describe('the Sessions mock, ticking', () => {
  beforeEach(() => { resetLiveSessionsMocks(); resetLiveAppMocks(); });

  it('opens sessions now and then and closes its oldest, never more than three of its own open', () => {
    const rnd = seeded(4);
    let l = sessionsLayer(0, rnd);
    let opens = 0;
    let closes = 0;
    for (let t = 10_000; t <= 20 * 60_000; t += 10_000) {
      const before = l;
      l = tickSessions(l, t, rnd);
      opens += l.seq - before.seq;
      closes += l.closed.length - before.closed.length;
      expect(l.opened.length).toBeLessThanOrEqual(3);
    }
    expect(opens).toBeGreaterThan(5);
    expect(closes).toBeGreaterThan(3);
    expect(l.closed.every((r) => r.state === 'closed' && r.closedAt !== undefined && r.outcome !== null)).toBe(true);
    // an open one of its own steps and spends
    const opened = l.opened.find((r) => r.steps > 1);
    if (opened) expect(opened.spent).toBeGreaterThan(0);
  });

  it('its opens are newest, on the first page, with the app mock\'s live rows ticking under them', () => {
    const rnd = seeded(8);
    const app = tickApp(liveAppMock('support', 0, rnd), 120_000, rnd).view;
    const l = tickSessions(sessionsLayer(0, rnd), 120_000, rnd);
    const v = composeSessions(app, l, {});
    expect(v.asOf).toBe(app.asOf);
    const mine = [...l.opened].reverse().map((r) => r.id);
    expect(v.rows.slice(0, mine.length).map((r) => r.id)).toEqual(mine);
    // the live rows carry the app mock's spend now
    for (const r of app.sessions.rows) expect(v.rows.concat(composeSessions(app, l, { after: v.next! }).rows).find((x) => x.id === r.id)?.spent).toBe(r.spent);
  });

  it('the same clock and random give the same layer', () => {
    const run = () => tickSessions(sessionsLayer(0, seeded(2)), 300_000, seeded(2));
    expect(run()).toEqual(run());
  });

  it('the loader reads the app mock\'s live state and its own, stepped on at each read', async () => {
    const rnd = seeded(5);
    const a = await appSessions('support', {}, 0, rnd);
    const b = await appSessions('support', {}, 90_000, rnd);
    expect(Date.parse(b.asOf) - Date.parse(a.asOf)).toBe(90_000);
    expect(b.total).toBeGreaterThan(a.total);
  });
});
