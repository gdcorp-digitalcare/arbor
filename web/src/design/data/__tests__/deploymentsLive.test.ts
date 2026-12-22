// The Deployments mock: support's three ingresses with their targets, moves,
// entrances and the draft's pending move; the traffic counted from the Sessions
// mock's rows so the pages agree; latest's outbound target with the
// environment's dead letters; the schedules through latest at the clock's
// moment; and the whole of it ticking with the app and Sessions mocks.
import { beforeEach, describe, expect, it } from 'vitest';
import { appDeployments, appDeploymentsView, composeDeployments, scheduleAt, tickAtOrBefore } from '../mock/deployments';
import { appOverviewView, liveAppMock, resetLiveAppMocks, tickApp } from '../mock/app';
import { appSessionsView, composeSessions, resetLiveSessionsMocks, sessionsLayer, tickSessions } from '../mock/sessions';
import { envAttentionView } from '../mock/env';
import { revisionsView } from '../mock/revisions';
import { SESSION } from '../../story/pages/session-fixture';
import { SESSIONS_STATES } from '../sessionsViews';

function seeded(seed: number) {
  let s = seed >>> 0;
  return () => { s = (Math.imul(s, 1664525) + 1013904223) >>> 0; return s / 4294967296; };
}

const MINUTE = 60_000;
const EVERY = { states: [...SESSIONS_STATES], limit: 10_000 };

describe('the Deployments mock at the fixture\'s moment', () => {
  it('the head, and the three ingresses in their order, latest the system\'s', () => {
    const v = appDeploymentsView();
    expect(v.asOf).toBe(SESSION.now.toISOString());
    expect(v.head).toEqual({ name: 'support', environment: 'local', state: 'serving', live: { ingress: 'latest', revision: 'r2' }, revisions: 2 });
    expect(v.window).toBe('24h');
    expect(v.ingresses.map((i) => [i.name, i.kind, i.public, i.system])).toEqual([
      ['latest', 'http', true, true],
      ['canary', 'http', false, false],
      ['partners', 'a2a', true, false],
    ]);
    expect(v.ingresses.every((i) => i.note.length > 0)).toBe(true);
  });

  it('the targets: latest follows its label to r2, canary fixed on r2, partners fixed on r1; each with its release', () => {
    const [latest, canary, partners] = appDeploymentsView().ingresses;
    expect(latest!.target).toEqual({ kind: 'label', routes: [{ via: 'latest', revision: 'r2', release: SESSION.code }] });
    expect(canary!.target).toEqual({ kind: 'revision', routes: [{ revision: 'r2', release: SESSION.code }] });
    expect(partners!.target).toEqual({ kind: 'revision', routes: [{ revision: 'r1', release: '0.1.0-dev.0' }] });
  });

  it('the moves agree with the app mock\'s recent deployments; created is the first, moved the newest', () => {
    const app = appOverviewView();
    const v = appDeploymentsView();
    for (const d of app.deployments) {
      const ing = v.ingresses.find((i) => i.name === d.ingress)!;
      expect(ing.log.some((m) => m.at === d.at && m.by === d.by && m.after === d.revision)).toBe(true);
    }
    const [latest, canary, partners] = v.ingresses;
    expect(latest!.moved).toMatchObject({ by: 'richard', from: 'r1', to: 'r2' });
    expect(latest!.created!.by).toBe('local');
    expect(canary!.moved).toMatchObject({ from: 'r1', to: 'r2' });
    // partners has not moved since it was made
    expect(partners!.moved).toBeUndefined();
    expect(partners!.log.map((m) => m.seq)).toEqual([1]);
    expect(latest!.log.map((m) => m.seq)).toEqual([2, 1]);
  });

  it('the draft moves canary to r3, as the Revisions mock\'s draft says; the others untouched', () => {
    const draft = revisionsView().draft!;
    const v = appDeploymentsView();
    expect(v.ingresses.map((i) => i.pending?.to)).toEqual([undefined, 'r3', undefined]);
    expect(v.ingresses[1]!.pending).toEqual({ to: 'r3', stagedBy: draft.stagedBy, stagedAt: draft.stagedAt });
  });

  it('the entrances and the role map: latest exposes every root, partners the carrier at front', () => {
    const v = appDeploymentsView();
    expect(v.ingresses[0]!.entrances).toEqual({ all: true, roots: [
      { root: 'front', kind: 'agent', instanced: true, roles: [{ role: 'customer', admits: [{ audience: 'customer' }] }, { role: 'employee', admits: [{ audience: 'employee' }] }] },
      { root: 'archivist', kind: 'relay', roles: [] },
    ] });
    expect(v.ingresses[2]!.entrances.roots.map((e) => e.roles!.map((r) => r.role))).toEqual([['carrier']]);
    expect(v.roles.find((r) => r.role === 'carrier')!.admits).toEqual([{ audience: 'partner', attrs: { org: 'carrier' } }]);
  });

  it('latest pushes to the outbound target the environment\'s attention names, with its dead letters', () => {
    const hook = envAttentionView().items.find((i) => i.kind === 'webhook' && i.app === 'support')!;
    const v = appDeploymentsView();
    expect(v.ingresses[0]!.outbound).toEqual({ target: 'billing-hook', host: 'hooks.example.com', deadLetters: hook.count, since: hook.since });
    expect(v.ingresses.slice(1).every((i) => i.outbound === undefined)).toBe(true);
  });

  it('the traffic is the Sessions mock\'s rows by ingress: open now, opened today, steps per second shared out', () => {
    const v = appDeploymentsView();
    const rows = appSessionsView('support', EVERY).rows.filter((r) => r.kind === 'live');
    for (const ing of v.ingresses) {
      expect(ing.traffic.open).toBe(rows.filter((r) => r.ingress === ing.name && r.state !== 'closed' && r.state !== 'archived').length);
    }
    expect(v.ingresses.map((i) => i.traffic.open)).toEqual([10, 1, 1]);
    // the open ones opened today, and some of those since closed
    expect(v.ingresses[0]!.traffic.openedToday).toBeGreaterThanOrEqual(10);
    const total = v.ingresses.reduce((a, i) => a + i.traffic.stepsPerSecond, 0);
    expect(total).toBeCloseTo(appOverviewView().steps.perSecond, 0);
    // canary's one session runs; partners' is idle, so nothing steps through it
    expect(v.ingresses[1]!.traffic.stepsPerSecond).toBeGreaterThan(0);
    expect(v.ingresses[2]!.traffic.stepsPerSecond).toBe(0);
  });

  it('the schedules fire through latest only: the digest went through, the check fails tick after tick', () => {
    const v = appDeploymentsView();
    expect(v.ingresses.slice(1).every((i) => i.schedules.length === 0)).toBe(true);
    const [digest, check] = v.ingresses[0]!.schedules;
    expect(digest).toMatchObject({ name: 'daily-digest', spec: { cron: '0 6 * * *' }, root: 'archivist', paused: false, failing: 0, last: { outcome: 'ok' } });
    expect(new Date(digest!.next!).getUTCHours()).toBe(6);
    expect(check).toMatchObject({ name: 'stale-check', spec: { every: '15m' }, root: 'front', failing: 4, last: { outcome: 'failed' } });
    expect(Date.parse(check!.next!) - Date.parse(check!.last!.at)).toBe(15 * MINUTE);
    expect(Date.parse(check!.next!)).toBeGreaterThan(SESSION.now.getTime());
  });

  it('a schedule\'s run is its clock: the tick before, the streak growing a tick at a time, none failing before it began', () => {
    expect(tickAtOrBefore(61 * MINUTE, 15 * MINUTE, 0)).toBe(60 * MINUTE);
    expect(tickAtOrBefore(60 * MINUTE, 15 * MINUTE, 0)).toBe(60 * MINUTE);
    const s = { name: 'x', root: 'front', spec: { every: '15m' }, periodMs: 15 * MINUTE, phaseMs: 0, failingSinceAgo: 0 };
    const start = 100 * MINUTE;
    expect(scheduleAt(s, start, start).failing).toBe(0);
    // the streak began at 1:40: the ticks at 1:45 and 2:00 have failed
    expect(scheduleAt(s, start + 20 * MINUTE, start).failing).toBe(2);
    expect(scheduleAt(s, start + 50 * MINUTE, start).failing).toBe(4);
    const paused = scheduleAt({ ...s, paused: true, failingSinceAgo: undefined }, start, start);
    expect(paused.next).toBeUndefined();
    expect(paused.paused).toBe(true);
  });
});

describe('the Deployments mock, ticking', () => {
  beforeEach(() => { resetLiveSessionsMocks(); resetLiveAppMocks(); });

  it('the traffic follows the app and Sessions mocks as they tick; the schedules follow the clock', () => {
    const rnd = seeded(8);
    const app = tickApp(liveAppMock('support', 0, rnd), 40 * MINUTE, rnd).view;
    const layer = tickSessions(sessionsLayer(0, rnd), 40 * MINUTE, rnd);
    const v = composeDeployments(app, composeSessions(app, layer, EVERY).rows);
    expect(v.asOf).toBe(app.asOf);
    const before = appDeploymentsView();
    // the Sessions mock opens its own through latest
    expect(v.ingresses[0]!.traffic.openedToday).toBeGreaterThan(before.ingresses[0]!.traffic.openedToday);
    // forty minutes on, the check has failed more ticks
    expect(v.ingresses[0]!.schedules[1]!.failing).toBeGreaterThan(before.ingresses[0]!.schedules[1]!.failing);
  });

  it('the same clock and random give the same view', async () => {
    const run = async () => {
      resetLiveSessionsMocks(); resetLiveAppMocks();
      const rnd = seeded(3);
      await appDeployments('support', 0, rnd);
      return appDeployments('support', 300_000, rnd);
    };
    expect(await run()).toEqual(await run());
  });

  it('the loader steps the shared mocks on at each read', async () => {
    const rnd = seeded(5);
    const a = await appDeployments('support', 0, rnd);
    const b = await appDeployments('support', 90_000, rnd);
    expect(Date.parse(b.asOf) - Date.parse(a.asOf)).toBe(90_000);
  });
});
