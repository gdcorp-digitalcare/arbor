// The mock source for an app's Sessions view (data/sessionsViews.ts): support
// on the local environment at the session fixture's moment. Its live sessions
// are the app mock's twelve (mock/app.ts), read from the app mock's own live
// state, so this page and the Overview tick together and agree on every live
// session's state, spend, last activity and needs-me items. Beside them, the
// mock's own: a page of closed sessions with their outcomes (those closed more
// than seven days ago archived, the retention the head states), two replays
// (one running, one closed), and the sessions it opens and closes as it ticks.
//
// Everything here beyond the app mock's rows is the mock's own: MOCK_ONLY holds it.
import { SESSION } from '../../story/pages/session-fixture';
import { appOverview, appOverviewView, mockSessionSubjects } from './app';
import { sessionOverviewView } from './session';
import type { AppOverviewView, AppSessionRow } from '../appViews';
import type { OutcomeStatus } from '../sessionsViews';
import {
  SESSIONS_PAGE, SESSIONS_STATES,
  type SessionsOpened, type SessionsQuery, type SessionsRow, type SessionsState, type SessionsView,
} from '../sessionsViews';

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const iso = (d: Date | number) => new Date(d).toISOString();
const ago = (ms: number) => iso(SESSION.now.getTime() - ms);

/** The placement every mock session is in (the fixture's `store-east`): one, so the list shows no placement column. */
const PLACEMENT = SESSION.placed.split(' · ')[0]!;
/** Closed sessions are archived after this many days (the fact line's retention); never purged. */
const ARCHIVE_AFTER_DAYS = 7;
/** About what a step costs in the app mock's turns (1 to 4 steps for 40 to 240 micro-dollars): a live row's steps follow its spend. */
const MICROS_PER_STEP = 56;

/** A uuid-shaped id from a number, the same every time. */
function idOf(n: number): string {
  let h = (n * 2654435761) >>> 0;
  const hex = () => { h = (Math.imul(h, 1664525) + 1013904223) >>> 0; return h.toString(16).padStart(8, '0'); };
  const a = hex(); const b = hex(); const c = hex(); const d = hex();
  return `${a}-${b.slice(0, 4)}-4${b.slice(5, 8)}-${'89ab'[parseInt(c[0]!, 16) % 4]}${c.slice(1, 4)}-${c.slice(4)}${d}`;
}

type LiveExtra = { externalId?: string; partition: string; ingress: string; root: string; revision: string; release: string; openedAgo: number; steps: number };
type Closed = [label: string, externalId: string | null, status: OutcomeStatus, reason: string, summary: string | null, hoursAgo: number, minutesLong: number, spent: number, steps: number, partition: string, ingress: string, revision: string, people: string[]];

const R1 = '0.1.0-dev.0';

const MOCK_ONLY = {
  /** What the app mock's live rows lack, by id: the caller's key, partition, ingress and root, revision, when it opened, its steps at the fixture's moment. */
  live: {
    [SESSION.id]: { externalId: 'TCK-48213', partition: 'default', ingress: SESSION.ingress, root: SESSION.gateway, revision: SESSION.revision, release: SESSION.code, openedAgo: SESSION.now.getTime() - SESSION.created.getTime(), steps: SESSION.steps },
    '7a1c09e2-41b3-4e0f-8c55-2d9e6f1a7b10': { externalId: 'TCK-48207', partition: 'acme', ingress: 'latest', root: 'front', revision: 'r2', release: SESSION.code, openedAgo: 14 * MINUTE, steps: 22 },
    'c2d4e6f8-1a3b-4c5d-8e7f-90a1b2c3d4e5': { externalId: 'TCK-48199', partition: 'default', ingress: 'latest', root: 'front', revision: 'r2', release: SESSION.code, openedAgo: 25 * MINUTE, steps: 18 },
    '5b7d9f1e-2c4a-4b6d-9e8f-0a1b2c3d4e5f': { partition: 'northwind', ingress: 'latest', root: 'front', revision: 'r2', release: SESSION.code, openedAgo: 41 * MINUTE, steps: 9 },
    '3f8d2b11-9e7c-4a5b-8d6e-1f2a3b4c5d6e': { externalId: 'TCK-48170', partition: 'acme', ingress: 'latest', root: 'front', revision: 'r2', release: SESSION.code, openedAgo: 2 * HOUR + 10 * MINUTE, steps: 61 },
    '8e0a2c4b-6d1f-4a3e-9b5c-7d8e9f0a1b2c': { externalId: 'TCK-48188', partition: 'default', ingress: 'canary', root: 'front', revision: 'r2', release: SESSION.code, openedAgo: 38 * MINUTE, steps: 40 },
    '1d3f5b7a-9c2e-4d4f-8a6b-2c3d4e5f6a7b': { partition: 'northwind', ingress: 'latest', root: 'front', revision: 'r2', release: SESSION.code, openedAgo: 65 * MINUTE, steps: 7 },
    '9a1b3c5d-7e2f-4a4b-8c6d-3e4f5a6b7c8d': { externalId: 'TCK-48151', partition: 'acme', ingress: 'latest', root: 'front', revision: 'r2', release: SESSION.code, openedAgo: 3 * HOUR, steps: 88 },
    '4c6e8a0b-2d3f-4e5a-9b7c-4d5e6f7a8b9c': { partition: 'default', ingress: 'latest', root: 'front', revision: 'r1', release: R1, openedAgo: 5 * HOUR, steps: 5 },
    '6f8a0c2e-4b5d-4f6a-8c9e-5f6a7b8c9d0e': { externalId: 'TCK-48102', partition: 'default', ingress: 'latest', root: 'front', revision: 'r1', release: R1, openedAgo: 6 * HOUR, steps: 4 },
    '2e4a6c8f-0b1d-4c3e-9f5a-6a7b8c9d0e1f': { externalId: 'carrier:DL-7731', partition: 'default', ingress: 'partners', root: 'front', revision: 'r1', release: R1, openedAgo: 7 * HOUR, steps: 12 },
    '0b2d4f6a-8c1e-4b3d-9a5f-7b8c9d0e1f2a': { externalId: 'TCK-48090', partition: 'northwind', ingress: 'latest', root: 'front', revision: 'r1', release: R1, openedAgo: 9 * HOUR, steps: 14 },
  } as Record<string, LiveExtra>,
  /**
   * The closed sessions, newest first: label, the caller's key, the outcome's
   * status and end reason and the root's summary, opened how many hours ago,
   * how many minutes it lasted, spent (micro-dollars), steps, partition,
   * ingress, revision, participants. Those that closed more than seven days
   * ago are archived.
   */
  closed: [
    ['parcel-lost', 'TCK-48160', 'succeeded', 'resolved', 'Trace opened with the carrier; the customer expects an update within 48 hours.', 4, 22, 3120, 34, 'default', 'latest', 'r2', ['Mia']],
    ['refund-request', 'TCK-48141', 'succeeded', 'resolved', 'Refund of $18.50 approved and issued.', 6, 15, 1980, 21, 'acme', 'latest', 'r2', ['Leo', 'Tim']],
    ['address-change', 'TCK-48133', 'succeeded', 'resolved', null, 7, 9, 640, 8, 'northwind', 'latest', 'r2', ['Ivy']],
    ['order-tracking', null, 'closed', 'closed_by_client', null, 8, 4, 210, 3, 'default', 'latest', 'r2', ['Sam']],
    ['billing-question', 'TCK-48120', 'failed', 'crashed', null, 9, 3, 450, 6, 'acme', 'canary', 'r2', ['Ana']],
    ['exchange-size', 'TCK-48114', 'succeeded', 'transferred', 'Handed to the returns team with the order and the size wanted.', 11, 31, 4100, 47, 'default', 'latest', 'r2', ['Omar', 'Grace']],
    ['late-delivery', 'carrier:DL-7702', 'succeeded', 'resolved', 'The carrier reported a one-day delay; the order is updated.', 13, 2, 380, 5, 'default', 'partners', 'r2', ['carrier']],
    ['gift-card', null, 'closed', 'idle', null, 15, 60, 120, 2, 'default', 'latest', 'r2', ['Nora']],
    ['warranty-claim', 'TCK-48077', 'succeeded', 'resolved', null, 20, 44, 5200, 58, 'acme', 'latest', 'r2', ['Felix', 'Tanya']],
    ['account-locked', 'TCK-48061', 'cancelled', 'terminated', null, 23, 12, 900, 11, 'default', 'latest', 'r1', ['Dev']],
    ['refund-request', 'TCK-48012', 'succeeded', 'resolved', 'Partial refund for the damaged lid.', 28, 18, 2400, 26, 'northwind', 'latest', 'r1', ['Kenji']],
    ['order-tracking', 'TCK-47988', 'succeeded', 'resolved', null, 33, 6, 520, 7, 'default', 'latest', 'r1', ['Sofia']],
    ['vip-escalation', 'TCK-47950', 'succeeded', 'transferred', 'Escalated to the account manager.', 40, 52, 7800, 83, 'acme', 'latest', 'r1', ['Preeti', 'James', 'Richard', 'Tanya']],
    ['damaged-item', 'TCK-47931', 'failed', 'max_lifetime', null, 46, 240, 9900, 120, 'northwind', 'latest', 'r1', ['Marco']],
    ['returns-desk', null, 'closed', 'closed_by_client', null, 52, 8, 300, 4, 'default', 'latest', 'r1', ['Lena']],
    ['billing-dispute', 'TCK-47902', 'succeeded', 'resolved', null, 60, 35, 4400, 49, 'acme', 'latest', 'r1', ['Nora', 'Dev']],
    ['address-change', null, 'succeeded', 'resolved', null, 75, 7, 410, 5, 'default', 'canary', 'r1', ['Ivy']],
    ['late-delivery', 'carrier:DL-7655', 'succeeded', 'resolved', null, 90, 2, 360, 4, 'default', 'partners', 'r1', ['carrier']],
    ['parcel-lost', 'TCK-47840', 'cancelled', 'terminated', null, 110, 20, 1500, 18, 'default', 'latest', 'r1', ['Mia']],
    ['order-tracking', 'TCK-47811', 'succeeded', 'resolved', null, 130, 5, 480, 6, 'northwind', 'latest', 'r1', ['Sam']],
    ['gift-card', null, 'closed', 'idle', null, 150, 60, 90, 2, 'default', 'latest', 'r1', ['Ana']],
    ['refund-request', 'TCK-47702', 'succeeded', 'resolved', null, 180, 14, 1700, 19, 'acme', 'latest', 'r1', ['Tim']],
    ['warranty-claim', 'TCK-47655', 'failed', 'crashed', null, 200, 6, 800, 9, 'default', 'latest', 'r1', ['Felix']],
    ['order-tracking', 'TCK-47610', 'succeeded', 'resolved', null, 220, 4, 350, 4, 'default', 'latest', 'r1', ['Omar']],
    ['account-locked', null, 'succeeded', 'resolved', null, 250, 10, 600, 7, 'northwind', 'latest', 'r1', ['Dev']],
    ['exchange-size', 'TCK-47560', 'succeeded', 'transferred', null, 270, 28, 3600, 41, 'acme', 'latest', 'r1', ['Grace']],
    ['address-change', 'TCK-47522', 'succeeded', 'resolved', null, 290, 8, 500, 6, 'default', 'latest', 'r1', ['Ivy']],
  ] as Closed[],
  /** The two replays an eval made: one of support-main's prefix to step 20, running; one of billing-dispute's to step 14, closed. */
  replays: {
    running: { id: 'a4e2c6b8-0d1f-4e3a-9c5b-1a2b3c4d5e6f', of: SESSION.id, step: 20, label: SESSION.label, openedAgo: 40_000, spent: 900, steps: 24 },
    closed: { id: 'b5f3d7c9-1e2a-4f4b-8d6c-2b3c4d5e6f70', of: '3f8d2b11-9e7c-4a5b-8d6e-1f2a3b4c5d6e', step: 14, label: 'billing-dispute', hoursAgo: 2, minutesLong: 3, spent: 1300, steps: 15 },
  },
  /** The sessions the mock opens as it ticks: labels, partitions and who opens them, in turn. */
  opens: {
    labels: ['order-question', 'refund-request', 'address-change', 'order-tracking', 'returns-desk'],
    partitions: ['default', 'acme', 'northwind'],
    people: ['Ruth', 'Ola', 'Ben', 'Iris', 'Yuki'],
  },
  cap: 100_000,
};

/** The participants the session mock lists for support-main, most recently active first. */
function mainPeople(): { count: number; first: string[] } {
  const ps = [...sessionOverviewView(SESSION.id).participants].sort((a, b) => b.lastActiveAt!.localeCompare(a.lastActiveAt!));
  return { count: ps.length, first: ps.slice(0, 3).map((p) => p.identity) };
}

/** Each live row's spend at the fixture's moment, so its steps can follow what it spent since. */
let baseSpent: Map<string, number> | undefined;
const spentAtStart = (id: string) => (baseSpent ??= new Map(appOverviewView().sessions.rows.map((r) => [r.id, r.spent]))).get(id) ?? 0;

/** One of the app mock's live rows as the Sessions list carries it, its items the app view's for it. */
function liveRow(r: AppSessionRow, app: AppOverviewView): SessionsRow {
  const x = MOCK_ONLY.live[r.id] ?? { partition: 'default', ingress: 'latest', root: 'front', revision: 'r2', release: SESSION.code, openedAgo: HOUR, steps: 10 };
  const subjects = mockSessionSubjects(r.id);
  const participants = r.id === SESSION.id ? mainPeople() : { count: r.participants, first: subjects.slice(0, 3) };
  return {
    id: r.id, label: r.label!, ...(x.externalId ? { externalId: x.externalId } : {}),
    state: r.state, kind: 'live', outcome: null,
    needsMe: app.needsMe.filter((n) => n.session.id === r.id),
    participants,
    partition: x.partition, ingress: x.ingress, root: x.root, revision: x.revision, release: x.release, placement: PLACEMENT,
    spent: r.spent, cap: MOCK_ONLY.cap,
    steps: x.steps + Math.max(0, Math.round((r.spent - spentAtStart(r.id)) / MICROS_PER_STEP)),
    opened: ago(x.openedAgo), lastActivity: r.lastActivity,
  };
}

/** The closed page and the replays, as of the fixture's moment (they do not change). */
function settledRows(): SessionsRow[] {
  const rows = MOCK_ONLY.closed.map(([label, ext, status, reason, summary, hoursAgo, minutes, spent, steps, partition, ingress, revision, people], i): SessionsRow => {
    const opened = SESSION.now.getTime() - hoursAgo * HOUR;
    const closedAt = opened + minutes * MINUTE;
    const archived = SESSION.now.getTime() - closedAt > ARCHIVE_AFTER_DAYS * DAY;
    return {
      id: idOf(i + 1), label, ...(ext ? { externalId: ext } : {}),
      state: archived ? 'archived' : 'closed', kind: 'live',
      outcome: { status, reason, ...(summary ? { summary } : {}) },
      needsMe: [], participants: { count: people.length, first: people.slice(0, 3) },
      partition, ingress, root: 'front', revision, release: revision === 'r1' ? R1 : SESSION.code, placement: PLACEMENT,
      spent, cap: MOCK_ONLY.cap, steps,
      opened: iso(opened), lastActivity: iso(closedAt), closedAt: iso(closedAt),
      ...(archived ? { archivedAt: iso(closedAt + ARCHIVE_AFTER_DAYS * DAY) } : {}),
    };
  });
  const run = MOCK_ONLY.replays.running;
  const done = MOCK_ONLY.replays.closed;
  const doneOpened = SESSION.now.getTime() - done.hoursAgo * HOUR;
  const replay = (id: string, label: string, of: string, step: number): Pick<SessionsRow, 'id' | 'label' | 'kind' | 'replayOf' | 'needsMe' | 'participants' | 'partition' | 'ingress' | 'root' | 'revision' | 'release' | 'placement' | 'cap'> => ({
    id, label, kind: 'replay', replayOf: { session: of, step }, needsMe: [],
    // the evals service drives a replay's user: one participant, the platform's
    participants: { count: 1, first: ['evals'] },
    partition: 'default', ingress: 'latest', root: 'front', revision: 'r2', release: SESSION.code, placement: PLACEMENT, cap: MOCK_ONLY.cap,
  });
  return [
    ...rows,
    { ...replay(run.id, run.label, run.of, run.step), state: 'running', outcome: null, spent: run.spent, steps: run.steps, opened: ago(run.openedAgo), lastActivity: ago(5_000) },
    {
      ...replay(done.id, done.label, done.of, done.step), state: 'closed', outcome: { status: 'succeeded', reason: 'resolved' },
      spent: done.spent, steps: done.steps, opened: iso(doneOpened), lastActivity: iso(doneOpened + done.minutesLong * MINUTE), closedAt: iso(doneOpened + done.minutesLong * MINUTE),
    },
  ];
}

/*
 * The mock's own changes, on top of the app mock's ticking: about every 15 to
 * 35 seconds of the mock's time a session opens (while fewer than three of
 * its own are open, three times in five) or the oldest of its own closes, its
 * outcome succeeded and resolved (one time in five closed by the client).
 * Between, each of its open sessions steps at every event: 1 to 3 steps and
 * 40 to 200 micro-dollars. tickSessions is pure (the clock and the random are
 * given); the loader gives it the wall clock and Math.random. Its opens are
 * not the app Overview's: that page's live count stays the app mock's twelve.
 */

export interface SessionsLayer {
  /** The sessions the mock opened that are still open, oldest first. */
  opened: SessionsRow[];
  /** The ones it opened and closed since, newest first. */
  closed: SessionsRow[];
  /** How many it has opened: the next one's number. */
  seq: number;
  /** Wall ms the first read was made at, and the fixture's moment then. */
  startedAt: number;
  baseAsOf: number;
  /** Wall ms the next event is due. */
  nextAt: number;
}

const nextGap = (rnd: () => number) => 15_000 + rnd() * 20_000;

export function sessionsLayer(now: number, rnd: () => number): SessionsLayer {
  return { opened: [], closed: [], seq: 0, startedAt: now, baseAsOf: SESSION.now.getTime(), nextAt: now + nextGap(rnd) };
}

function openOne(l: SessionsLayer, at: string): SessionsLayer {
  const o = MOCK_ONLY.opens;
  const n = l.seq;
  const row: SessionsRow = {
    id: idOf(1000 + n), label: o.labels[n % o.labels.length]!,
    // every third arrives without the caller's key (a chat with no ticket yet)
    ...(n % 3 === 2 ? {} : { externalId: `TCK-${48214 + n}` }),
    state: 'running', kind: 'live', outcome: null, needsMe: [],
    participants: { count: 1, first: [o.people[n % o.people.length]!] },
    partition: o.partitions[n % o.partitions.length]!, ingress: 'latest', root: 'front', revision: 'r2', release: SESSION.code, placement: PLACEMENT,
    spent: 0, cap: MOCK_ONLY.cap, steps: 1, opened: at, lastActivity: at,
  };
  return { ...l, opened: [...l.opened, row], seq: n + 1 };
}

function event(l: SessionsLayer, at: string, rnd: () => number): SessionsLayer {
  // the open ones step first
  const stepped = l.opened.map((r) => ({ ...r, steps: r.steps + 1 + Math.floor(rnd() * 3), spent: r.spent + 40 + Math.floor(rnd() * 161), lastActivity: at }));
  const next = { ...l, opened: stepped };
  if (next.opened.length === 0 || (next.opened.length < 3 && rnd() < 0.6)) return openOne(next, at);
  const [oldest, ...rest] = next.opened;
  const byClient = rnd() < 0.2;
  const done: SessionsRow = {
    ...oldest!, state: 'closed', closedAt: at,
    outcome: byClient ? { status: 'closed', reason: 'closed_by_client' } : { status: 'succeeded', reason: 'resolved' },
  };
  return { ...next, opened: rest, closed: [done, ...next.closed] };
}

/** Applies every event of the mock's own due by wall time `now`. */
export function tickSessions(l: SessionsLayer, now: number, rnd: () => number): SessionsLayer {
  let layer = l;
  while (layer.nextAt <= now) {
    const at = iso(layer.baseAsOf + (layer.nextAt - layer.startedAt));
    layer = { ...event(layer, at, rnd), nextAt: layer.nextAt + nextGap(rnd) };
  }
  return layer;
}

/** Every row the app has at the app view's moment, in no order. */
export function allRows(app: AppOverviewView, layer?: SessionsLayer): SessionsRow[] {
  return [
    ...app.sessions.rows.map((r) => liveRow(r, app)),
    ...(layer?.opened ?? []),
    ...(layer?.closed ?? []),
    ...settledRows(),
  ];
}

/** The list's order, the card's: newest first, by when each opened (the id breaks a tie). */
const newestFirst = (a: SessionsRow, b: SessionsRow) => b.opened.localeCompare(a.opened) || b.id.localeCompare(a.id);
/** A row's place in that order, as the cursor names it. */
const cursorOf = (r: SessionsRow) => `${r.opened}|${r.id}`;
/** Whether a row comes after the cursor in the list's order. */
const after = (cursor: string) => (r: SessionsRow) => cursorOf(r) < cursor;

const RANGE: Record<NonNullable<SessionsQuery['openedWithin']>, number> = { '24h': DAY, '7d': 7 * DAY, '30d': 30 * DAY };

/** Whether a row matches the free text: its label contains it, its id starts with it, or its external id contains it. */
export function matchesText(r: SessionsRow, text: string): boolean {
  const t = text.trim().toLowerCase();
  if (!t) return true;
  return r.label.toLowerCase().includes(t) || r.id.toLowerCase().startsWith(t) || (r.externalId?.toLowerCase().includes(t) ?? false);
}

/** The fixed steps of the named windows, in seconds, as the node serves them. */
const WINDOW_STEP: Record<NonNullable<SessionsQuery['openedWithin']>, number> = { '24h': 1800, '7d': 14_400, '30d': 86_400 };
/** The steps the node chooses from with no window: the smallest that gives at most 48 buckets. */
const STEPS = [60, 300, 900, 1800, 3600, 7200, 14_400, 21_600, 43_200, 86_400, 172_800];
const MAX_BACK = 90 * DAY;

/** The matched rows counted by when they opened, as the node's `opened` serves them (aligned to the step in UTC, every bucket present, the rest in `older`). */
export function openedOf(matched: readonly SessionsRow[], asOf: number, within?: SessionsQuery['openedWithin']): SessionsOpened {
  const empty = Object.fromEntries(SESSIONS_STATES.map((st) => [st, 0])) as Record<SessionsState, number>;
  let step: number;
  let from: number;
  if (within) {
    step = WINDOW_STEP[within];
    from = Math.floor((asOf - RANGE[within]) / (step * 1000)) * step * 1000;
  } else if (matched.length === 0) {
    return { from: iso(asOf), to: iso(asOf), stepSeconds: 60, buckets: [], older: 0 };
  } else {
    const oldest = Math.max(asOf - MAX_BACK, Math.min(...matched.map((r) => Date.parse(r.opened))));
    step = STEPS.find((st) => Math.floor((asOf - oldest) / (st * 1000)) + 1 <= 48) ?? STEPS[STEPS.length - 1]!;
    from = Math.floor(oldest / (step * 1000)) * step * 1000;
  }
  const n = Math.floor((asOf - from) / (step * 1000)) + 1;
  const buckets = Array.from({ length: n }, (_, i) => ({ at: iso(from + i * step * 1000), counts: { ...empty } }));
  let older = 0;
  for (const r of matched) {
    const t = Date.parse(r.opened);
    if (t < from) { older++; continue; }
    buckets[Math.min(n - 1, Math.floor((t - from) / (step * 1000)))]!.counts[r.state]++;
  }
  return { from: iso(from), to: iso(asOf), stepSeconds: step, buckets, older };
}

/** The view for a query, over the rows at the app view's moment: filtered, counted, sorted and paged. Pure. */
export function composeSessions(app: AppOverviewView, layer: SessionsLayer | undefined, query: SessionsQuery = {}): SessionsView {
  const rows = allRows(app, layer);
  const asOf = Date.parse(app.asOf);
  const facets = {
    ingresses: app.ingresses.map((i) => i.name),
    revisions: [...new Set(rows.map((r) => r.revision))].sort(),
    partitions: [...new Set(rows.map((r) => r.partition))].sort(),
  };
  const head: SessionsView['head'] = {
    name: app.head.name, environment: app.head.environment, state: app.head.state,
    live: { ingress: app.head.live!.ingress, revision: app.head.live!.revision },
    retention: { archiveAfterDays: ARCHIVE_AFTER_DAYS },
    since: rows.reduce((m, r) => (r.opened < m ? r.opened : m), app.asOf),
  };
  const base = { asOf: app.asOf, head, facets, placements: new Set(rows.map((r) => r.placement)).size };

  // the drawer's read: one session by id, whatever else the query says
  const counted = (list: SessionsRow[]) => {
    const counts = Object.fromEntries(SESSIONS_STATES.map((st) => [st, list.filter((r) => r.state === st).length])) as Record<SessionsState, number>;
    return { ...counts, needsMe: list.filter((r) => r.needsMe.length > 0 && r.state !== 'archived').length };
  };
  if (query.id !== undefined) {
    const one = rows.filter((r) => r.id === query.id);
    return { ...base, counts: counted(one), total: one.length, rows: one };
  }

  // every filter but the states and needs me: what the chips count
  const rest = rows.filter((r) =>
    (query.replays || r.kind === 'live')
    && (!query.ingress || r.ingress === query.ingress)
    && (!query.revision || r.revision === query.revision)
    && (!query.partition || r.partition === query.partition)
    && (!query.outcome || r.outcome?.status === query.outcome)
    && (!query.openedWithin || asOf - Date.parse(r.opened) <= RANGE[query.openedWithin])
    && matchesText(r, query.text ?? ''));
  const needy = query.needsMe ? rest.filter((r) => r.needsMe.length > 0) : rest;
  const states = query.states && query.states.length > 0 ? new Set(query.states) : undefined;
  const matching = needy.filter((r) => (states ? states.has(r.state) : r.state !== 'archived')).sort(newestFirst);

  const limit = Math.max(1, query.limit ?? SESSIONS_PAGE);
  const from = query.after ? matching.filter(after(query.after)) : matching;
  const page = from.slice(0, limit);
  const more = from.length > limit;
  return {
    ...base,
    counts: { ...counted(needy), needsMe: counted(rest).needsMe },
    total: matching.length,
    rows: page,
    opened: openedOf(needy, asOf, query.openedWithin),
    ...(more ? { next: cursorOf(page[page.length - 1]!) } : {}),
  };
}

const live = new Map<string, SessionsLayer>();

/** The loader: the app mock's live view stepped on to now (shared with the Overview), the mock's own changes on top, then the query. */
export async function appSessions(name: string, query: SessionsQuery = {}, now: number = Date.now(), rnd: () => number = Math.random): Promise<SessionsView> {
  const app = await appOverview(name, now, rnd);
  const layer = tickSessions(live.get(name) ?? sessionsLayer(now, rnd), now, rnd);
  live.set(name, layer);
  return composeSessions(app, layer, query);
}

/** Forgets every live sessions layer, so the next read starts afresh (tests; the app mock has its own reset). */
export function resetLiveSessionsMocks(): void {
  live.clear();
}

/** The view at the fixture's moment, before anything ticks (tests and the story). */
export function appSessionsView(name: string = 'support', query: SessionsQuery = {}): SessionsView {
  return composeSessions(appOverviewView(name), undefined, query);
}
