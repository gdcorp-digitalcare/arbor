// The mock source for the environment's views: local, at the session fixture's
// moment (story/pages/session-fixture.ts), with two apps: support, as the app
// mock has it (its sessions, its three items waiting, its hours), and rpg, the
// mock's own; three nodes; the three stores. views/attention holds what fails
// outside any session: support's webhook dead-lettering, a node signing with the
// dev secret, and the two that come and go (below). views/apps and views/nodes
// are read off the same live environment: the apps' rows (their sheets'
// first lines, ingresses, roots, tallies, turns), the nodes (heard once a
// reflect interval, each at its phase; the process's numbers as functions of
// the view's clock), the stores (their health unknown: no probe exists), the
// two placements (store-east for support, store-west for rpg, by the
// deployment's own placer, both in the one coordination store) and the
// nodes' events (each turn a start and an end on the node that ran it).
//
// Everything here beyond support is the mock's own: MOCK_ONLY holds it.
import { SESSION } from '../../story/pages/session-fixture';
import { environment } from '../../story/shells/fixture';
import { appOverviewView, sinceOf } from './app';
import type {
  AttentionItem, EnvAppRow, EnvAppsQuery, EnvAppsRow, EnvAppsView, EnvAttentionView, EnvBacklog, EnvHomeView, EnvNeedsMeItem, EnvNodeDetail, EnvNodeEvent,
  EnvNodesView, EnvPlacement, EnvRecentItem, EnvStore, StoreReach,
} from '../envViews';

const SECOND = 1000;
const MINUTE = 60 * SECOND;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const iso = (d: Date) => d.toISOString();
const ago = (ms: number) => iso(new Date(SESSION.now.getTime() - ms));

const MOCK_ONLY = {
  rpg: {
    live: 2,
    openedToday: 3,
    /** Spend by the hour to the fixture's 16:00 hour, micro-dollars: an evening game, a few daytime turns. */
    hourly: [1200, 800, 0, 0, 0, 0, 0, 0, 0, 300, 400, 200, 0, 600, 900, 700, 350],
    prior: 9_000,
    turnsToday: { turns: 38, failed: 0 },
    steps: 640,
    ingress: 'latest',
    revision: 'r31',
  },
  /** The environment's steps per second now: a little over three, so the Stand stands full (24 to 72 trees from the last minute's steps). */
  perSecond: 3.2,
  nodes: [
    { id: 'local-1', sessions: 8, seenAgo: 2 * SECOND },
    { id: 'local-2', sessions: 5, seenAgo: 4 * SECOND },
    { id: 'local-3', sessions: 1, seenAgo: 3 * SECOND },
  ],
  /** The oldest node's start: up 4d 2h. */
  up: 4 * DAY + 2 * HOUR,
  webhook: { app: 'support', target: 'billing-hook', count: 3, minutes: 47 },
  devSecret: { node: 'local-3', minutes: 2 * 60 + 10 },
  /** The schedule that fails and recovers. */
  schedule: { app: 'rpg', name: 'nightly-recap' },
  /** The breaker that opens for 30 s in every two minutes. */
  breaker: { provider: 'anthropic', model: 'claude-sonnet-4-5', period: 2 * MINUTE, opensAt: 45 * SECOND, openFor: 30 * SECOND },
  /** The Apps page's facts beyond the hub's (views/apps). */
  apps: {
    rpg: {
      summary: 'A tabletop game master: it runs a campaign for a table of players, keeps the party\'s sheets and rolls the dice in the open.',
      publishedAgo: 26 * HOUR + 4 * MINUTE,
      ingresses: [{ name: 'latest', kind: 'http' as const, public: true, revision: 'r31' }],
      roots: [{ name: 'gm', kind: 'agent' as const }, { name: 'table', kind: 'relay' as const }],
      /** The share of the environment's steps per second that is rpg's. */
      stepShare: 0.15,
    },
    support: {
      roots: [{ name: 'front', kind: 'agent' as const, instanced: true }, { name: 'archivist', kind: 'relay' as const }],
    },
  },
  /** The nodes beyond the hub's row (views/nodes): host, start, leases idle and held, what they keep, the process's base. */
  nodeFacts: [
    { id: 'local-1', hostname: 'arbor-1.local', up: 4 * DAY + 2 * HOUR, idle: 11, held: 1, placements: ['store-east', 'store-west'], share: 8 / 14, cpu: 0.07, rss: 182_000_000, goroutines: 214, followers: { outbox: 2, ledger: 1, tail: 3 }, books: { held: 12, bytes: 48_230_400, evictions: 3, oversized: 0, budget: 268_435_456, restarts: 0, rebuilds: { late: 0, inconsistent: 0 }, reference: { openWrite: 0, olderHead: 0, broken: 0, filtered: 0, grades: 0, oversized: 0 } } },
    { id: 'local-2', hostname: 'arbor-2.local', up: 4 * DAY + 1 * HOUR, idle: 6, held: 0, placements: ['store-east'], share: 5 / 14, cpu: 0.05, rss: 164_000_000, goroutines: 171, followers: { outbox: 1, ledger: 0, tail: 2 }, books: { held: 7, bytes: 31_457_280, evictions: 0, oversized: 0, budget: 268_435_456, restarts: 0, rebuilds: { late: 0, inconsistent: 0 }, reference: { openWrite: 0, olderHead: 0, broken: 0, filtered: 0, grades: 212, oversized: 164 } } },
    { id: 'local-3', hostname: 'arbor-3.local', up: 2 * HOUR + 10 * MINUTE, idle: 2, held: 0, placements: ['store-west'], share: 1 / 14, cpu: 0.02, rss: 121_000_000, goroutines: 96, followers: { outbox: 0, ledger: 0, tail: 0 }, books: { held: 2, bytes: 209_715_200, evictions: 9, oversized: 1, budget: 268_435_456, restarts: 2, rebuilds: { late: 0, inconsistent: 3 }, reference: { openWrite: 0, olderHead: 0, broken: 0, filtered: 0, grades: 0, oversized: 0 } } },
  ],
  /** The nodes' reflect interval: a node is heard once in each. */
  reflect: 5 * SECOND,
  build: { commit: '5de5f75', builtAt: '2026-11-03T09:12:00Z', provider: 'env' },
  /** The artifact store's size now; it grows by about 2 KB a step. */
  blobs: 1_840_000_000,
  stores: [
    { kind: 'coordination' as const, backend: 'postgres', address: 'postgres://[redacted]@db.local:5432/arbor' },
    { kind: 'ephemeral' as const, backend: 'redis', address: 'redis://[redacted]@cache.local:6379/0' },
    { kind: 'artifact' as const, backend: 'fs', address: 'file:///var/lib/arbor/blobs' },
  ],
  /** The deployment's own placer: support's sessions at store-east, rpg's at store-west, both in the one coordination store. */
  placements: [{ name: 'store-east', app: 'support' }, { name: 'store-west', app: 'rpg' }],
  devSecretReason: 'signs tokens with the development secret: anyone who knows it can forge any identity\'s token',
};

/** Rpg's hours today at the fixture's moment (the Spend mock splits the live hours by app from them: mock/spend.ts). */
export const rpgHourlyAtFixture = (): number[] => [...MOCK_ONLY.rpg.hourly];

/** The environment's home at the fixture's moment. */
export function envHomeView(): EnvHomeView {
  const support = appOverviewView('support');
  const rpg = MOCK_ONLY.rpg;
  const rpgSpent = rpg.hourly.reduce((a, b) => a + b, 0);
  const needsMe: EnvNeedsMeItem[] = support.needsMe.map((n) => ({ ...n, app: 'support' }));
  const apps: EnvAppRow[] = [
    { name: 'rpg', state: 'serving', live: rpg.live, needsMe: 0, needsMeSessions: 0, spentToday: rpgSpent, ingress: rpg.ingress, revision: rpg.revision },
    {
      name: 'support', state: support.head.state, live: support.sessions.count, needsMe: needsMe.length, needsMeSessions: new Set(needsMe.map((n) => n.session.id)).size,
      spentToday: support.spendToday.spent, ingress: support.head.live!.ingress, revision: support.head.live!.revision,
    },
  ];
  const hourly = support.spendToday.hourly.map((v, i) => v + (rpg.hourly[i] ?? 0));
  const recent: EnvRecentItem[] = [
    ...support.deployments.map((d) => ({ app: 'support', kind: 'deploy' as const, ingress: d.ingress, revision: d.revision, release: d.release, at: d.at, by: d.by })),
    { app: 'rpg', kind: 'deploy', ingress: 'latest', revision: 'r31', release: '0.3.2', at: ago(26 * HOUR), by: 'richard' },
    { app: 'rpg', kind: 'publish', revision: 'r31', release: '0.3.2', at: ago(26 * HOUR + 4 * MINUTE), by: 'richard' },
  ];
  recent.sort((a, b) => b.at.localeCompare(a.at));
  return {
    asOf: iso(SESSION.now),
    head: {
      name: environment.name,
      version: environment.version,
      health: 'healthy',
      stores: [
        { kind: 'coordination', backend: 'postgres', reachable: true },
        { kind: 'ephemeral', backend: 'redis', reachable: true },
        { kind: 'artifact', backend: 'fs', reachable: true },
      ],
      startedAt: ago(MOCK_ONLY.up),
    },
    apps,
    sessions: { live: support.sessions.count + rpg.live, openedToday: support.sessions.openedToday + rpg.openedToday },
    needsMe: needsMe.sort((a, b) => sinceOf(a).localeCompare(sinceOf(b))),
    spendToday: { spent: support.spendToday.spent + rpgSpent, prior: support.spendToday.prior + rpg.prior, hourly },
    turnsToday: { turns: support.turnsToday.turns + rpg.turnsToday.turns, failed: support.turnsToday.failed + rpg.turnsToday.failed },
    steps: { today: support.steps.today + rpg.steps, perSecond: MOCK_ONLY.perSecond },
    nodes: MOCK_ONLY.nodes.map((n) => ({ id: n.id, state: 'up', version: environment.version, sessions: n.sessions, seen: ago(n.seenAgo) })),
    recent: recent.slice(0, 5),
    isNew: false,
  };
}

/** The attention items that stay: support's webhook, local-3's dev secret. */
function standingItems(): AttentionItem[] {
  const w = MOCK_ONLY.webhook;
  const d = MOCK_ONLY.devSecret;
  return [
    { kind: 'node', what: `${d.node} signs tokens with the dev secret`, since: ago(d.minutes * MINUTE), routes: { open: '/nodes' } },
    { kind: 'webhook', app: w.app, what: `${w.count} deliveries to ${w.target} failed and were given up on (dead-lettered)`, since: ago(w.minutes * MINUTE), count: w.count, routes: { open: `/apps/${w.app}/deployments` } },
  ];
}

/**
 * The two kinds the node lists beside the standing ones (a fleet tunable a node does not run, model calls
 * with no price), kept apart so the pages' counts of the standing items hold; the page tests add them.
 */
export function driftAndUnpricedItems(): AttentionItem[] {
  return [
    { kind: 'tunable_drift', what: 'runtime.lease_ttl is set to 45s by ops, but local-2 runs 30s (a tunable read only at boot changes when its nodes restart)', since: ago(3 * HOUR), routes: { open: '/settings/tunables/runtime.lease_ttl' } },
    { kind: 'unpriced', what: 'the nodes counted 5 model calls with no price (qwen on local, 5); add the price in Settings › Prices', since: ago(6 * HOUR), count: 5, routes: { open: '/spend' } },
  ];
}

/** The environment's attention at the fixture's moment. */
export function envAttentionView(): EnvAttentionView {
  return { asOf: iso(SESSION.now), items: standingItems() };
}

/*
 * The mock is live, as the app's is (mock/app.ts): each read applies the events
 * that have happened since the last one, one about every four seconds (the next
 * due 2.5 to 6 s after the last). An event is a turn in one of the apps
 * (support nine times in ten): 1 to 4 steps and 40 to 240 micro-dollars, added
 * to the app's spend, to today's and to the hour it fell in (a new hour starts
 * a new bar); steps per second drifts by up to 0.2 within 2 to 4.5. Rpg's
 * nightly-recap schedule fails and recovers: while it is well an event breaks it
 * one time in ten; while failing an event adds a failed tick one time in three
 * and clears it one time in eight. Anthropic's breaker is open for 30 s of every
 * two minutes, by the view's clock. tick is pure (the clock and the random are
 * given); the loaders give it the wall clock and Math.random.
 */

export interface LiveEnvMock {
  home: EnvHomeView;
  attention: EnvAttentionView;
  /** The nodes' runtime events, newest first (views/nodes' activity window). */
  events: EnvNodeEvent[];
  /** Each app's turns today and how many failed (views/apps' error rate). */
  appTurns: Record<string, { turns: number; failed: number }>;
  /** Wall ms the first read was made at, and the views' asOf then. */
  startedAt: number;
  baseAsOf: number;
  /** Wall ms the next event is due. */
  nextAt: number;
}

const nextGap = (rnd: () => number) => 2500 + rnd() * 3500;

export function liveEnvMock(now: number, rnd: () => number): LiveEnvMock {
  const home = envHomeView();
  const support = appOverviewView('support');
  return {
    home, attention: envAttentionView(), events: nodeEventsAtStart(),
    appTurns: { support: { ...support.turnsToday }, rpg: { ...MOCK_ONLY.rpg.turnsToday } },
    startedAt: now, baseAsOf: Date.parse(home.asOf), nextAt: now + nextGap(rnd),
  };
}

const viewTime = (m: LiveEnvMock, at: number) => new Date(m.baseAsOf + (at - m.startedAt));

const scheduleWhat = (ticks: number) => `${MOCK_ONLY.schedule.name} failed its last ${ticks} ${ticks === 1 ? 'tick' : 'ticks'}`;
const isSchedule = (i: AttentionItem) => i.kind === 'schedule';

/** What an event changes: the two views, the nodes' events and the apps' turns. */
type LiveViews = Pick<LiveEnvMock, 'home' | 'attention' | 'events' | 'appTurns'>;

/** How many of the nodes' events the window keeps. */
const EVENTS_KEPT = 40;

function event(m: LiveViews, when: Date, rnd: () => number): LiveViews {
  const v = m.home;
  const steps = 1 + Math.floor(rnd() * 4);
  const cost = 40 + Math.floor(rnd() * 201);
  const drift = (rnd() - 0.5) * 0.4;
  const perSecond = Math.round(Math.min(4.5, Math.max(2, v.steps.perSecond + drift)) * 10) / 10;
  const who = rnd() < 0.9 ? 'support' : 'rpg';
  const hourly = [...v.spendToday.hourly];
  const hour = Math.min(23, when.getHours());
  while (hourly.length <= hour) hourly.push(0);
  hourly[hourly.length - 1] = hourly[hourly.length - 1]! + cost;
  const apps = v.apps.map((a) => (a.name === who ? { ...a, spentToday: a.spentToday + cost } : a));

  // the schedule that fails and recovers
  let items = m.attention.items;
  const failing = items.find(isSchedule);
  const roll = rnd();
  if (!failing && roll < 1 / 10) {
    const s = MOCK_ONLY.schedule;
    items = [...items, { kind: 'schedule', app: s.app, what: scheduleWhat(1), since: iso(when), count: 1, routes: { open: `/apps/${s.app}/settings` } }];
  } else if (failing && roll < 1 / 8) {
    items = items.filter((i) => !isSchedule(i));
  } else if (failing && roll < 1 / 8 + 1 / 3) {
    const ticks = (failing.count ?? 1) + 1;
    items = items.map((i) => (isSchedule(i) ? { ...i, count: ticks, what: scheduleWhat(ticks) } : i));
  }
  const turns = m.appTurns[who] ?? { turns: 0, failed: 0 };
  return {
    home: {
      ...v,
      apps,
      spendToday: { ...v.spendToday, spent: v.spendToday.spent + cost, hourly },
      turnsToday: { ...v.turnsToday, turns: v.turnsToday.turns + 1 },
      steps: { today: v.steps.today + steps, perSecond },
    },
    attention: { ...m.attention, items },
    events: [...turnEvents(who, steps, cost, when), ...m.events].slice(0, EVENTS_KEPT),
    appTurns: { ...m.appTurns, [who]: { ...turns, turns: turns.turns + 1 } },
  };
}

/** The breaker's open window the view's time falls in, or none. */
function breakerAt(m: LiveEnvMock, at: Date): AttentionItem | undefined {
  const b = MOCK_ONLY.breaker;
  const t = at.getTime() - m.baseAsOf;
  const phase = ((t % b.period) + b.period) % b.period;
  if (phase < b.opensAt || phase >= b.opensAt + b.openFor) return undefined;
  return {
    kind: 'provider', what: `calls to ${b.provider} (${b.model}) have been failing; on the nodes they are stopped for a while (circuit open)`,
    since: iso(new Date(at.getTime() - (phase - b.opensAt))), routes: { open: `/settings/providers/${b.provider}` },
  };
}

/** Applies every event due by wall time `now`, then moves the reads' time to now and sets the breaker and the nodes' heartbeats by it. */
export function tickEnv(m: LiveEnvMock, now: number, rnd: () => number): LiveEnvMock {
  let views: LiveViews = { home: m.home, attention: m.attention, events: m.events, appTurns: m.appTurns };
  let nextAt = m.nextAt;
  while (nextAt <= now) {
    views = event(views, viewTime(m, nextAt), rnd);
    nextAt += nextGap(rnd);
  }
  const at = viewTime(m, now);
  const breaker = breakerAt(m, at);
  const items = [...views.attention.items.filter((i) => i.kind !== 'provider'), ...(breaker ? [breaker] : [])]
    .sort((a, b) => a.since.localeCompare(b.since));
  const since = at.getTime() - m.baseAsOf;
  return {
    ...m,
    ...views,
    // the hub's node rows heard as the Nodes page hears them
    home: { ...views.home, asOf: iso(at), nodes: views.home.nodes.map((n, i) => ({ ...n, seen: iso(new Date(at.getTime() - seenAgo(i, since))) })) },
    attention: { asOf: iso(at), items },
    nextAt,
  };
}

/* views/apps and views/nodes, read off the live environment. */

/** How long ago node i was heard, `since` ms after the fixture's moment: it reflects once a reflect interval, each node at its own phase. */
export function seenAgo(i: number, since: number): number {
  const base = MOCK_ONLY.nodes[i]?.seenAgo ?? 0;
  const r = MOCK_ONLY.reflect;
  return (((base + since) % r) + r) % r;
}

/**
 * The nodes' window at the fixture's moment: each node polled, claimed, ran a
 * turn and pumped in the last half minute; local-1 swept; local-2 caught a
 * follower of front up from the store (a hole in its stream) and woke its
 * residents, a kind the page has no words for (shown by its name and fields).
 */
function nodeEventsAtStart(): EnvNodeEvent[] {
  const at = (s: number) => ago(s * SECOND);
  const front = `${SESSION.id}-front`;
  const out: EnvNodeEvent[] = [
    { at: at(2), node: 'local-1', kind: 'pump', fields: { 'bundle.app': 'support', rows: '2' } },
    { at: at(2), node: 'local-1', kind: 'turn_final', fields: { 'bundle.app': 'support', 'agent.id': 'front', steps: '3', exit: 'ok' } },
    { at: at(3), node: 'local-2', kind: 'tail_healed', fields: { 'session.id': SESSION.id, 'agent.id': front, cursor: '38-0', count: '2', cause: 'hole' } },
    { at: at(4), node: 'local-1', kind: 'turn_start', fields: { 'bundle.app': 'support', 'agent.id': 'front' } },
    { at: at(4), node: 'local-1', kind: 'claim', fields: { 'bundle.app': 'support', 'agent.id': 'front' } },
    { at: at(7), node: 'local-2', kind: 'hibernate', fields: { 'bundle.app': 'support', 'agent.id': 'triage' } },
    { at: at(9), node: 'local-3', kind: 'turn_final', fields: { 'bundle.app': 'rpg', 'agent.id': 'gm', steps: '2', exit: 'ok' } },
    { at: at(11), node: 'local-2', kind: 'wake_residents', fields: { cause: 'watch_restored', residents: '6', count: '1', first: at(11), last: at(11) } },
    { at: at(12), node: 'local-3', kind: 'turn_start', fields: { 'bundle.app': 'rpg', 'agent.id': 'gm' } },
    { at: at(15), node: 'local-1', kind: 'sweep', fields: { swept: '3' } },
    { at: at(21), node: 'local-2', kind: 'poll', fields: { found: '1' } },
  ];
  return out;
}

/** The events of a turn on a node: support's run on local-1 and local-2 (store-east), rpg's on local-1 and local-3 (store-west), by the cost's parity. */
function turnEvents(app: string, steps: number, cost: number, when: Date): EnvNodeEvent[] {
  const node = app === 'support' ? (cost % 2 === 0 ? 'local-1' : 'local-2') : (cost % 2 === 0 ? 'local-1' : 'local-3');
  const agent = app === 'support' ? 'front' : 'gm';
  const fields = { 'bundle.app': app, 'agent.id': agent };
  return [
    { at: iso(when), node, kind: 'turn_final', fields: { ...fields, steps: String(steps), exit: 'ok' } },
    { at: iso(new Date(when.getTime() - 1200)), node, kind: 'turn_start', fields },
  ];
}

/** Every app's row of views/apps, read off the live environment. */
function appsRows(m: LiveViews): EnvAppsRow[] {
  const home = m.home;
  const support = appOverviewView('support');
  const rpg = MOCK_ONLY.apps.rpg;
  const attention = m.attention.items;
  const tally = (app: string) => {
    const mine = home.needsMe.filter((n) => n.app === app);
    const outside = attention.filter((i) => i.app === app);
    return {
      held: mine.filter((n) => n.kind === 'held').length,
      failed: mine.filter((n) => n.kind === 'failed').length,
      parked: mine.filter((n) => n.kind === 'park').length,
      webhook: outside.filter((i) => i.kind === 'webhook').length,
      schedule: outside.filter((i) => i.kind === 'schedule').length,
      sessions: new Set(mine.map((n) => n.session.id)).size,
    };
  };
  const rpgSteps = Math.round(home.steps.perSecond * rpg.stepShare * 10) / 10;
  const rows: EnvAppsRow[] = home.apps.map((a) => {
    if (a.name === 'support') {
      const last = support.deployments[0];
      return {
        name: a.name, state: a.state, ...(support.head.summary ? { summary: support.head.summary } : {}),
        live: { ...support.head.live!, publishedBy: support.head.live!.publishedBy! },
        lastDeploy: last ? { ingress: last.ingress, revision: last.revision, at: last.at, by: last.by! } : undefined,
        ingresses: support.ingresses.map((g) => ({ name: g.name, kind: g.kind, public: g.public, revision: g.target })),
        roots: MOCK_ONLY.apps.support.roots.map((r) => ({ ...r })),
        sessions: { live: a.live, openedToday: support.sessions.openedToday },
        stepsPerSecond: Math.round((home.steps.perSecond - rpgSteps) * 10) / 10,
        spentToday: a.spentToday,
        turnsToday: { ...(m.appTurns.support ?? support.turnsToday) },
        needsMe: tally(a.name),
      };
    }
    const deployedAt = ago(rpg.publishedAgo - 4 * MINUTE);
    return {
      name: a.name, state: a.state, summary: rpg.summary,
      live: { ingress: a.ingress, revision: a.revision, release: '0.3.2', publishedAt: ago(rpg.publishedAgo), publishedBy: 'richard' },
      lastDeploy: { ingress: 'latest', revision: a.revision, at: deployedAt, by: 'richard' },
      ingresses: rpg.ingresses.map((g) => ({ ...g })),
      roots: rpg.roots.map((r) => ({ ...r })),
      sessions: { live: a.live, openedToday: MOCK_ONLY.rpg.openedToday },
      stepsPerSecond: rpgSteps,
      spentToday: a.spentToday,
      turnsToday: { ...(m.appTurns.rpg ?? MOCK_ONLY.rpg.turnsToday) },
      needsMe: tally(a.name),
    };
  });
  return rows.sort((a, b) => a.name.localeCompare(b.name));
}

/** views/apps off a live environment: every app by name, or one app (`app`) with the items behind its tally. */
export function envAppsOf(m: LiveViews, query: EnvAppsQuery = {}): EnvAppsView {
  const head = { name: m.home.head.name, health: m.home.head.health, version: m.home.head.version };
  const rows = appsRows(m);
  if (query.app === undefined) return { asOf: m.home.asOf, head, apps: rows };
  const one = rows.find((r) => r.name === query.app);
  if (!one) return { asOf: m.home.asOf, head, apps: [] };
  const sessions = m.home.needsMe.filter((n) => n.app === one.name).map(({ app: _app, ...item }) => item);
  const outside = m.attention.items.filter((i) => i.app === one.name);
  return { asOf: m.home.asOf, head, apps: [{ ...one, items: { sessions, outside } }] };
}

/** views/apps at the fixture's moment. */
export function envAppsView(query: EnvAppsQuery = {}): EnvAppsView {
  return envAppsOf(liveEnvMock(0, () => 0.5), query);
}

/** Node i's CPU (a fraction of one core) `since` ms after the fixture's moment: its base, its share of the steps, a slow swell. */
function cpuAt(i: number, since: number, perSecond: number): number {
  const f = MOCK_ONLY.nodeFacts[i]!;
  return Math.max(0.005, f.cpu + f.share * perSecond * 0.02 + 0.012 * Math.sin(since / 17_000 + i * 2));
}

/** Node i's resident memory `since` ms after the fixture's moment: its base, breathing with the collector. */
function rssAt(i: number, since: number): number {
  const f = MOCK_ONLY.nodeFacts[i]!;
  return Math.round(f.rss + 6_000_000 * Math.sin(since / 23_000 + i));
}

/** How many reflections the drawer's series holds. */
const SERIES = 12;

/** views/nodes off a live environment: the nodes heard by the view's clock, the stores, the placements, the window. */
export function envNodesOf(m: LiveViews, baseAsOf: number): EnvNodesView {
  const home = m.home;
  const at = Date.parse(home.asOf);
  const since = at - baseAsOf;
  const blobs = MOCK_ONLY.blobs + (home.steps.today - envHomeView().steps.today) * 2_000;
  // no probe exists (docs/2026-11-08-design-console-views.md §6): every store's health is unknown until the backend has one
  const stores: EnvStore[] = MOCK_ONLY.stores.map((x) => ({ ...x, health: 'unknown', ...(x.kind === 'artifact' ? { bytes: blobs } : {}) }));
  const reach: StoreReach[] = stores.map((x) => ({ kind: x.kind, health: x.health }));
  const nodes: EnvNodeDetail[] = MOCK_ONLY.nodeFacts.map((f, i) => {
    const row = home.nodes.find((n) => n.id === f.id);
    // a resident is in a turn while a turn of its node ended in the last three seconds
    const turn = m.events.filter((e) => e.node === f.id && e.kind === 'turn_final' && at - Date.parse(e.at) <= 3 * SECOND).length;
    return {
      id: f.id,
      state: row?.state ?? 'up',
      version: { version: row?.version ?? home.head.version, ...MOCK_ONLY.build },
      hostname: f.hostname,
      startedAt: iso(new Date(SESSION.now.getTime() - f.up)),
      seen: iso(new Date(at - seenAgo(i, since))),
      residents: { turn, idle: f.idle, held: f.held },
      sessions: row?.sessions ?? 0,
      placements: [...f.placements],
      stepsPerSecond: Math.round(home.steps.perSecond * f.share * 10) / 10,
      process: { cpu: cpuAt(i, since, home.steps.perSecond), rss: rssAt(i, since), goroutines: f.goroutines + turn * 6 },
      series: Array.from({ length: SERIES }, (_, k) => {
        const t = since - (SERIES - 1 - k) * MOCK_ONLY.reflect;
        return { at: iso(new Date(baseAsOf + t)), cpu: cpuAt(i, t, home.steps.perSecond), rss: rssAt(i, t) };
      }),
      storage: [{ kind: 'database', backend: 'postgres' }, { kind: 'blobs', backend: 'fs', bytes: blobs }],
      stores: reach.map((r) => ({ ...r })),
      warnings: f.id === MOCK_ONLY.devSecret.node ? [{ code: 'dev_secret', reason: MOCK_ONLY.devSecretReason }] : [],
      leasesLost: 0,
      // the breaker's open window, on the nodes that call the provider (support's: local-1 and local-2)
      circuits: m.attention.items.filter((x) => x.kind === 'provider' && (f.id === 'local-1' || f.id === 'local-2'))
        .map((x) => ({ key: `${MOCK_ONLY.breaker.provider}|${MOCK_ONLY.breaker.model}`, model: MOCK_ONLY.breaker.model, state: 'open', since: x.since })),
      followers: { ...f.followers },
      books: { ...f.books, ...(f.books.rebuilds ? { rebuilds: { ...f.books.rebuilds } } : {}), ...(f.books.reference ? { reference: { ...f.books.reference } } : {}) },
    };
  });
  const placements: EnvPlacement[] = MOCK_ONLY.placements.map((p) => {
    const store = MOCK_ONLY.stores[0]!;
    return {
      name: p.name, store: { kind: store.kind, address: store.address },
      sessions: home.apps.find((a) => a.name === p.app)?.live ?? 0, placer: 'custom', apps: [p.app],
    };
  });
  return {
    asOf: home.asOf,
    head: { name: home.head.name, health: home.head.health, version: home.head.version },
    nodes, stores, placements,
    events: m.events.map((e) => ({ ...e, fields: { ...e.fields } })),
    backlog: backlogAt(at),
  };
}

/**
 * The stream backlog as the newest sweep read it (the API source takes the
 * node whose sweep is newest; here local-1's, which sweeps every 30 s by the
 * view's clock): front's stream two rows behind since the fixture's moment
 * less three minutes, the archivist's one.
 */
function backlogAt(at: number): EnvBacklog {
  const swept = at - (((at - SESSION.now.getTime()) % (30 * SECOND)) + 30 * SECOND) % (30 * SECOND);
  const oldest = SESSION.now.getTime() - 3 * MINUTE;
  return {
    from: 'local-1', sweptAt: iso(new Date(swept)), olderThan: iso(new Date(swept - MINUTE)), rows: 3, capped: false, oldestAt: iso(new Date(oldest)),
    sessions: [
      { id: SESSION.id, rows: 2, oldestAt: iso(new Date(oldest)) },
      { id: '7a1e93c2-51b0-4d8e-a2f6-0c9d8e7b6a51', rows: 1, oldestAt: iso(new Date(oldest + 41 * SECOND)) },
    ],
    sessionsLeftOut: 0,
  };
}

/** views/nodes at the fixture's moment. */
export function envNodesView(): EnvNodesView {
  return envNodesOf(liveEnvMock(0, () => 0.5), SESSION.now.getTime());
}

let live: LiveEnvMock | undefined;

/** The live environment, stepped on to now: the one the Overview and the Spend mock (mock/spend.ts) both read. */
export function liveEnv(now: number, rnd: () => number): LiveEnvMock {
  live = tickEnv(live ?? liveEnvMock(now, rnd), now, rnd);
  return live;
}

const read = liveEnv;

/** The loader of views/home: the view, as the API source would answer it (a promise), stepped on to now. */
export async function envHome(now: number = Date.now(), rnd: () => number = Math.random): Promise<EnvHomeView> {
  return read(now, rnd).home;
}

/** The loader of views/attention, from the same live environment. */
export async function envAttention(now: number = Date.now(), rnd: () => number = Math.random): Promise<EnvAttentionView> {
  return read(now, rnd).attention;
}

/** The loader of views/apps, from the same live environment. */
export async function envApps(query: EnvAppsQuery = {}, now: number = Date.now(), rnd: () => number = Math.random): Promise<EnvAppsView> {
  return envAppsOf(read(now, rnd), query);
}

/** The loader of views/nodes, from the same live environment. */
export async function envNodes(now: number = Date.now(), rnd: () => number = Math.random): Promise<EnvNodesView> {
  const m = read(now, rnd);
  return envNodesOf(m, m.baseAsOf);
}

/** Forgets the live environment, so the next read starts afresh (tests). */
export function resetLiveEnvMock(): void {
  live = undefined;
}
