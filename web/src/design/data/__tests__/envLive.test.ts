// The environment's live mock, driven with a given clock and random: events at
// 2.5 to 6 s, each 1 to 4 steps and 40 to 240 micro-dollars to one app and to
// today's last hour; rpg's schedule fails and recovers; anthropic's breaker is
// open for 30 s of every two minutes.
import { describe, expect, it } from 'vitest';
import {
  envAppsOf, envAppsView, envAttention, envAttentionView, envHome, envHomeView, envNodes, envNodesOf, envNodesView, liveEnvMock, resetLiveEnvMock, tickEnv,
} from '../mock/env';
import { appOverviewView } from '../mock/app';
import { SESSION } from '../../story/pages/session-fixture';

function seeded(seed: number) {
  let s = seed >>> 0;
  return () => { s = (Math.imul(s, 1664525) + 1013904223) >>> 0; return s / 4294967296; };
}

describe('the environment mock', () => {
  it('is local at the fixture\'s moment: two apps, support as the app mock has it, three nodes, three stores', () => {
    const v = envHomeView();
    expect(v.asOf).toBe(SESSION.now.toISOString());
    expect(v.head).toMatchObject({ name: 'local', version: '0.1.0-dev.1', health: 'healthy' });
    expect(v.head.stores.map((s) => s.backend)).toEqual(['postgres', 'redis', 'fs']);
    expect(v.apps.map((a) => a.name)).toEqual(['rpg', 'support']);
    const support = appOverviewView('support');
    expect(v.apps.find((a) => a.name === 'support')).toMatchObject({ live: support.sessions.count, needsMe: 3, spentToday: support.spendToday.spent, ingress: 'latest', revision: 'r2' });
    // the sessions' items are support's, each naming its app; oldest first
    expect(v.needsMe.map((n) => [n.app, n.kind])).toEqual([['support', 'park'], ['support', 'held'], ['support', 'failed']]);
    // the hours are the apps' hours summed, and add up to today
    expect(v.spendToday.hourly).toHaveLength(SESSION.now.getHours() + 1);
    expect(v.spendToday.hourly.reduce((a, b) => a + b, 0)).toBe(v.spendToday.spent);
    expect(v.apps.reduce((a, r) => a + r.spentToday, 0)).toBe(v.spendToday.spent);
    expect(v.nodes.map((n) => n.id)).toEqual(['local-1', 'local-2', 'local-3']);
    expect(v.nodes.reduce((a, n) => a + n.sessions, 0)).toBe(v.sessions.live);
    // newest first
    expect([...v.recent].sort((a, b) => b.at.localeCompare(a.at))).toEqual(v.recent);
  });

  it('attention at the fixture\'s moment: the dev secret and the webhook, oldest first, each to the page that owns it', () => {
    const a = envAttentionView();
    expect(a.items.map((i) => [i.kind, i.app, i.routes.open])).toEqual([
      ['node', undefined, '/nodes'],
      ['webhook', 'support', '/apps/support/deployments'],
    ]);
    expect(a.items[1]!.what).toBe('3 deliveries to billing-hook failed and were given up on (dead-lettered)');
  });

  it('a minute brings 10 to 24 events: steps, spend in the last hour and on the apps, turns', () => {
    const rnd = seeded(7);
    const m0 = liveEnvMock(0, rnd);
    const m1 = tickEnv(m0, 60_000, rnd);
    const events = m1.home.turnsToday.turns - m0.home.turnsToday.turns;
    expect(events).toBeGreaterThanOrEqual(10);
    expect(events).toBeLessThanOrEqual(24);
    const steps = m1.home.steps.today - m0.home.steps.today;
    expect(steps).toBeGreaterThanOrEqual(events);
    expect(steps).toBeLessThanOrEqual(events * 4);
    const spent = m1.home.spendToday.spent - m0.home.spendToday.spent;
    expect(spent).toBeGreaterThanOrEqual(events * 40);
    expect(spent).toBeLessThanOrEqual(events * 240);
    expect(m1.home.spendToday.hourly.at(-1)! - m0.home.spendToday.hourly.at(-1)!).toBe(spent);
    expect(m1.home.apps.reduce((a, r) => a + r.spentToday, 0)).toBe(m1.home.spendToday.spent);
    expect(m1.home.steps.perSecond).toBeGreaterThanOrEqual(2);
    expect(m1.home.steps.perSecond).toBeLessThanOrEqual(4.5);
    expect(m1.home.asOf).toBe(new Date(SESSION.now.getTime() + 60_000).toISOString());
    expect(m1.attention.asOf).toBe(m1.home.asOf);
  });

  it('the breaker is open for 30 s of every two minutes, from the moment it opened', () => {
    const rnd = seeded(2);
    const m0 = liveEnvMock(0, rnd);
    const open = (t: number) => tickEnv(m0, t, seeded(2)).attention.items.find((i) => i.kind === 'provider');
    expect(open(44_000)).toBeUndefined();
    const at = open(50_000)!;
    expect(at).toMatchObject({ kind: 'provider', routes: { open: '/settings/providers/anthropic' } });
    expect(at.app).toBeUndefined();
    expect(at.since).toBe(new Date(SESSION.now.getTime() + 45_000).toISOString());
    expect(open(74_000)).toBeDefined();
    expect(open(75_000)).toBeUndefined();
    expect(open(170_000)).toBeDefined();
  });

  it('the schedule fails and recovers, its ticks counted while it fails, to the app\'s Settings', () => {
    const rnd = seeded(3);
    let m = liveEnvMock(0, rnd);
    let came = 0;
    let went = 0;
    let grew = false;
    let was = m.attention.items.find((i) => i.kind === 'schedule');
    for (let t = 5_000; t <= 30 * 60_000; t += 5_000) {
      m = tickEnv(m, t, rnd);
      const is = m.attention.items.find((i) => i.kind === 'schedule');
      if (is && !was) came++;
      if (!is && was) went++;
      if (is && was && (is.count ?? 0) > (was.count ?? 0)) grew = true;
      if (is) {
        expect(is).toMatchObject({ app: 'rpg', routes: { open: '/apps/rpg/settings' } });
        expect(is.what).toBe(`nightly-recap failed its last ${is.count} ${is.count === 1 ? 'tick' : 'ticks'}`);
      }
      // oldest first, always
      expect([...m.attention.items].sort((a, b) => a.since.localeCompare(b.since))).toEqual(m.attention.items);
      was = is;
    }
    expect(came).toBeGreaterThan(0);
    expect(went).toBeGreaterThan(0);
    expect(grew).toBe(true);
  });

  it('the same clock and random give the same environment', () => {
    const run = () => tickEnv(liveEnvMock(0, seeded(9)), 90_000, seeded(9));
    expect(run()).toEqual(run());
  });

  it('views/apps at the fixture\'s moment: by name, each with its summary, what is live, ingresses, roots and tally', () => {
    const v = envAppsView();
    expect(v.head).toEqual({ name: 'local', health: 'healthy', version: '0.1.0-dev.1' });
    expect(v.apps.map((a) => a.name)).toEqual(['rpg', 'support']);
    const support = v.apps[1]!;
    expect(support.summary).toBe("Support answers a store's customers about their orders: where a parcel is, a refund, a changed address.");
    expect(support.live).toMatchObject({ ingress: 'latest', revision: 'r2', publishedBy: 'richard' });
    expect(support.ingresses.map((g) => `${g.name}:${g.kind}:${g.revision}`)).toEqual(['latest:http:r2', 'canary:http:r2', 'partners:a2a:r2']);
    expect(support.roots).toEqual([{ name: 'front', kind: 'agent', instanced: true }, { name: 'archivist', kind: 'relay' }]);
    // the sessions' three items and the webhook dead-lettering
    // three items in two sessions: the row's figure that links to the Sessions list counts the two
    expect(support.needsMe).toEqual({ held: 1, failed: 1, parked: 1, webhook: 1, schedule: 0, sessions: 2 });
    expect(support.turnsToday).toEqual(appOverviewView('support').turnsToday);
    expect(v.apps[0]!.needsMe).toEqual({ held: 0, failed: 0, parked: 0, webhook: 0, schedule: 0, sessions: 0 });
    // the list carries no items; one app asked for carries them
    expect(support.items).toBeUndefined();
    const one = envAppsView({ app: 'support' });
    expect(one.apps).toHaveLength(1);
    expect(one.apps[0]!.items!.sessions.map((i) => i.kind)).toEqual(['park', 'held', 'failed']);
    expect(one.apps[0]!.items!.outside.map((i) => i.kind)).toEqual(['webhook']);
    expect(envAppsView({ app: 'nope' }).apps).toEqual([]);
    // the apps' steps per second add up to the environment's
    expect(v.apps.reduce((a, r) => a + r.stepsPerSecond, 0)).toBeCloseTo(envHomeView().steps.perSecond, 5);
  });

  it('views/nodes at the fixture\'s moment: three nodes, the stores unknown, two placements, the window', () => {
    const v = envNodesView();
    const home = envHomeView();
    expect(v.nodes.map((n) => n.id)).toEqual(['local-1', 'local-2', 'local-3']);
    // heard as the hub hears them
    expect(v.nodes.map((n) => n.seen)).toEqual(home.nodes.map((n) => n.seen));
    expect(v.nodes.map((n) => n.sessions)).toEqual(home.nodes.map((n) => n.sessions));
    expect(v.nodes.map((n) => n.placements)).toEqual([['store-east', 'store-west'], ['store-east'], ['store-west']]);
    // the dev secret is local-3's, the node restarted 2h 10m ago
    expect(v.nodes.map((n) => n.warnings.map((w) => w.code))).toEqual([[], [], ['dev_secret']]);
    expect(Date.parse(v.asOf) - Date.parse(v.nodes[2]!.startedAt)).toBe((2 * 60 + 10) * 60_000);
    expect(v.nodes[0]!.startedAt).toBe(home.head.startedAt);
    // a turn ended on local-1 two seconds ago: one resident in a turn
    expect(v.nodes.map((n) => n.residents.turn)).toEqual([1, 0, 0]);
    expect(v.nodes.every((n) => n.series!.length === 12 && n.series!.at(-1)!.cpu === n.process.cpu)).toBe(true);
    // postgres is not measured; the blobs are
    expect(v.nodes[0]!.storage).toEqual([{ kind: 'database', backend: 'postgres' }, { kind: 'blobs', backend: 'fs', bytes: 1_840_000_000 }]);
    // no probe exists: every store unknown, as each node reaches it
    expect(v.stores.map((x) => [x.kind, x.backend, x.health])).toEqual([['coordination', 'postgres', 'unknown'], ['ephemeral', 'redis', 'unknown'], ['artifact', 'fs', 'unknown']]);
    expect(v.stores.every((x) => !/:[^@/]+@/.test(x.address!.replace('[redacted]', '')))).toBe(true);
    expect(v.nodes.every((n) => n.stores.every((x) => x.health === 'unknown'))).toBe(true);
    expect(v.placements.map((p) => [p.name, p.store!.kind, p.sessions, p.placer, p.apps])).toEqual([
      ['store-east', 'coordination', home.apps.find((a) => a.name === 'support')!.live, 'custom', ['support']],
      ['store-west', 'coordination', home.apps.find((a) => a.name === 'rpg')!.live, 'custom', ['rpg']],
    ]);
    expect([...v.events].sort((a, b) => b.at.localeCompare(a.at))).toEqual(v.events);
  });

  it('views/apps and views/nodes tick with the environment: heard once a reflect interval, turns as events on their nodes', () => {
    const rnd = seeded(11);
    const m0 = liveEnvMock(0, rnd);
    let m = m0;
    for (let t = 1_000; t <= 60_000; t += 1_000) {
      m = tickEnv(m, t, rnd);
      const nodes = envNodesOf(m, m.baseAsOf);
      // each node heard within the last reflect interval, the hub's rows with it
      for (const n of nodes.nodes) expect(Date.parse(nodes.asOf) - Date.parse(n.seen)).toBeLessThan(5_000);
      expect(m.home.nodes.map((n) => n.seen)).toEqual(nodes.nodes.map((n) => n.seen));
      expect(nodes.events.length).toBeLessThanOrEqual(40);
    }
    const turns = m.home.turnsToday.turns - m0.home.turnsToday.turns;
    const ended = m.events.filter((e) => e.kind === 'turn_final' && Date.parse(e.at) > m0.baseAsOf);
    expect(ended).toHaveLength(Math.min(turns, 20));
    // every turn ran on a node of its app's placement
    for (const e of ended) expect(e.fields['bundle.app'] === 'support' ? ['local-1', 'local-2'] : ['local-1', 'local-3']).toContain(e.node);
    const apps = envAppsOf(m);
    const before = envAppsOf(m0);
    expect(apps.apps.reduce((a, r) => a + r.turnsToday.turns, 0) - before.apps.reduce((a, r) => a + r.turnsToday.turns, 0)).toBe(turns);
    expect(apps.apps.reduce((a, r) => a + r.spentToday, 0)).toBe(m.home.spendToday.spent);
  });

  it('both loaders read one live environment, stepped on at each read', async () => {
    resetLiveEnvMock();
    const rnd = seeded(5);
    const a = await envHome(0, rnd);
    const b = await envAttention(20_000, rnd);
    const c = await envHome(20_000, rnd);
    const d = await envNodes(20_000, rnd);
    expect(c.steps.today).toBeGreaterThan(a.steps.today);
    expect(b.asOf).toBe(c.asOf);
    expect(d.asOf).toBe(c.asOf);
    resetLiveEnvMock();
  });
});
