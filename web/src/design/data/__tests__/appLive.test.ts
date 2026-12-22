// The app's live mock, driven with a given clock and random: events at 2.5 to
// 6 s, each 1 to 4 steps and 40 to 240 micro-dollars in a running session, the
// spend in today's last hour, the session to the top; the transient held call
// comes and goes, and its session's state with it.
import { describe, expect, it } from 'vitest';
import { appOverview, appOverviewView, liveAppMock, resetLiveAppMocks, tickApp } from '../mock/app';
import { SESSION } from '../../story/pages/session-fixture';

function seeded(seed: number) {
  let s = seed >>> 0;
  return () => { s = (Math.imul(s, 1664525) + 1013904223) >>> 0; return s / 4294967296; };
}

const TRANSIENT = 'call_31d9c4';
const held = (v: ReturnType<typeof appOverviewView>) => v.needsMe.some((n) => n.kind === 'held' && n.callId === TRANSIENT);

describe('the app mock', () => {
  it('is support at the fixture\'s moment, its busiest session the session mock\'s support-main with its two items', () => {
    const v = appOverviewView();
    expect(v.asOf).toBe(SESSION.now.toISOString());
    expect(v.head).toMatchObject({ name: 'support', environment: 'local', state: 'serving', revisions: 2, releases: 3 });
    expect(v.head.live).toMatchObject({ ingress: 'latest', revision: 'r2' });
    expect(v.sessions.count).toBe(v.sessions.rows.length);
    const main = v.sessions.rows[0]!;
    expect(main).toMatchObject({ id: SESSION.id, label: 'support-main', state: 'waiting', waiting: 2 });
    expect(v.needsMe.filter((n) => n.session.id === SESSION.id).map((n) => n.kind)).toEqual(['held', 'failed']);
    // oldest first
    expect(v.needsMe.map((n) => n.kind)).toEqual(['park', 'held', 'failed']);
    // the rows' waiting counts add up to the items
    expect(v.sessions.rows.reduce((a, r) => a + r.waiting, 0)).toBe(v.needsMe.length);
    // today's spend is its hours' sum, to the fixture's hour
    expect(v.spendToday.hourly).toHaveLength(SESSION.now.getHours() + 1);
    expect(v.spendToday.hourly.reduce((a, b) => a + b, 0)).toBe(v.spendToday.spent);
    expect(appOverviewView('cairn').head.name).toBe('cairn');
  });

  it('before its first event a read is the view moved to now', () => {
    const rnd = seeded(1);
    const m0 = liveAppMock('support', 1_000_000, rnd);
    const m1 = tickApp(m0, 1_002_000, rnd);
    expect(m1.view.steps.today).toBe(m0.view.steps.today);
    expect(Date.parse(m1.view.asOf) - Date.parse(m0.view.asOf)).toBe(2000);
  });

  it('a minute brings 10 to 24 events: steps, spend in the last hour, turns, the stepping session on top', () => {
    const rnd = seeded(7);
    const m0 = liveAppMock('support', 0, rnd);
    const m1 = tickApp(m0, 60_000, rnd);
    const events = m1.view.turnsToday.turns - m0.view.turnsToday.turns;
    expect(events).toBeGreaterThanOrEqual(10);
    expect(events).toBeLessThanOrEqual(24);
    const steps = m1.view.steps.today - m0.view.steps.today;
    expect(steps).toBeGreaterThanOrEqual(events);
    expect(steps).toBeLessThanOrEqual(events * 4);
    const spent = m1.view.spendToday.spent - m0.view.spendToday.spent;
    expect(spent).toBeGreaterThanOrEqual(events * 40);
    expect(spent).toBeLessThanOrEqual(events * 240);
    // a minute stays in the fixture's hour: the last bar carries it all
    expect(m1.view.spendToday.hourly).toHaveLength(m0.view.spendToday.hourly.length);
    expect(m1.view.spendToday.hourly.at(-1)! - m0.view.spendToday.hourly.at(-1)!).toBe(spent);
    // the session that stepped last is on top, at the last event's time; a parked or idle one never steps
    const top = m1.view.sessions.rows[0]!;
    expect(['running', 'waiting']).toContain(top.state);
    expect(Date.parse(top.lastActivity)).toBeLessThanOrEqual(Date.parse(m1.view.asOf));
    const moved = m1.view.sessions.rows.filter((r) => r.lastActivity !== m0.view.sessions.rows.find((o) => o.id === r.id)!.lastActivity);
    expect(moved.every((r) => r.state === 'running' || r.state === 'waiting')).toBe(true);
    expect(m1.view.sessions.rows.map((r) => r.id).sort()).toEqual(m0.view.sessions.rows.map((r) => r.id).sort());
    expect(m1.view.steps.perSecond).toBeGreaterThanOrEqual(0.4);
    expect(m1.view.steps.perSecond).toBeLessThanOrEqual(4);
  });

  it('a new hour starts a new bar', () => {
    const rnd = seeded(11);
    const m0 = liveAppMock('support', 0, rnd);
    const toNextHour = new Date(SESSION.now).setMinutes(60, 30, 0) - SESSION.now.getTime();
    const m1 = tickApp(m0, toNextHour + 60_000, rnd);
    expect(m1.view.spendToday.hourly).toHaveLength(m0.view.spendToday.hourly.length + 1);
    expect(m1.view.spendToday.hourly.reduce((a, b) => a + b, 0)).toBe(m1.view.spendToday.spent);
  });

  it('the transient held call comes and goes, its session waiting while it is there', () => {
    const rnd = seeded(3);
    let m = liveAppMock('support', 0, rnd);
    let came = 0;
    let went = 0;
    let was = held(m.view);
    for (let t = 5_000; t <= 20 * 60_000; t += 5_000) {
      m = tickApp(m, t, rnd);
      const is = held(m.view);
      if (is && !was) came++;
      if (!is && was) went++;
      was = is;
      const row = m.view.sessions.rows.find((r) => r.label === 'refund-request')!;
      expect(row.state).toBe(is ? 'waiting' : 'running');
      expect(row.waiting).toBe(is ? 1 : 0);
      expect(m.view.sessions.rows.reduce((a, r) => a + r.waiting, 0)).toBe(m.view.needsMe.length);
    }
    expect(came).toBeGreaterThan(0);
    expect(went).toBeGreaterThan(0);
  });

  it('the same clock and random give the same app', () => {
    const run = () => tickApp(liveAppMock('support', 0, seeded(9)), 30_000, seeded(9)).view;
    expect(run()).toEqual(run());
  });

  it('the loader keeps one live app a name, stepped on at each read', async () => {
    resetLiveAppMocks();
    const rnd = seeded(5);
    const a = await appOverview('support', 0, rnd);
    const b = await appOverview('support', 20_000, rnd);
    expect(b.steps.today).toBeGreaterThan(a.steps.today);
    const other = await appOverview('cairn', 20_000, rnd);
    expect(other.steps.today).toBe(a.steps.today);
    resetLiveAppMocks();
  });
});
