// The mock source for an app's views: support on the local environment, at the
// session fixture's moment (story/pages/session-fixture.ts), so its busiest
// session is the session mock's support-main with the same two items waiting.
// Any app name answers, as the same app under that name, so every
// /apps/:app renders.
//
// Everything here beyond support-main is the mock's own: MOCK_ONLY holds it.
import { SESSION } from '../../story/pages/session-fixture';
import { environment } from '../../story/shells/fixture';
import { sessionOverviewView } from './session';
import { APP_OVERVIEW_ROUTES, type AppNeedsMeItem, type AppOverviewView, type AppSessionRow, type AppSessionState } from '../appViews';

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const iso = (d: Date) => d.toISOString();
const ago = (ms: number) => iso(new Date(SESSION.now.getTime() - ms));

/** support's capability sheet in the node's shape (usecase.SheetMarkdown): its README under About, then the generated sections. */
const SHEET = `# Capability sheet: support

Code release 0.1.0-dev.1; configuration of revision r2.

## About

### Support

Support answers a store's customers about their orders: where a parcel is, a refund, a changed address. A person approves anything that changes an order.

A customer talks to **front**; front hands the work to \`triage\`, which looks the order up and drafts the reply. Staff join a session at triage when it needs them.

### Ingresses

- \`latest\`: the public web chat, on the newest revision.
- \`canary\`: staff only, for trying a revision before latest moves.
- \`partners\`: A2A, for the carrier's agent to report a delay.

| Tool | Who approves |
|---|---|
| \`lookup_order\` | an employee |
| \`issue_refund\` | an employee, over $20 |

> Read [the support runbook](https://example.com/runbook) before changing a refund rule.

- **release**: 0.1.0-dev.1

## Actors

- **front**: agent · exposed root · may send to archivist
  - kind: agent
  - place: exposed root
  - description: Talks to the customer and hands the order's work to triage.
  - model: role default
  - participants: customer, employee
  - instance: key
  - peers: may send to archivist
- **archivist**: relay · exposed root
  - kind: relay
  - place: exposed root
- **triage**: agent · template, spawned by front
  - kind: agent
  - place: template, spawned by front
  - description: Looks the order up and drafts the reply a person approves.
  - model: role default
- **lookup-order**: actor · template, spawned by triage
  - kind: actor
  - place: template, spawned by triage
- **draft-reply**: agent · template, spawned by triage
  - kind: agent
  - place: template, spawned by triage

## People

- [x] **customer**: principal · at most 1 · self join · admits customer
- [x] **employee**: joins any session at triage · approves lookup_order and issue_refund · admits employee
- **exposed front**: takes posts from customer (admitting customer, employee)

## A session

- **partition**: none: the app is not partitioned
- **budget**: a session may spend $0.10

## Prompts

- **triage.instructions**: from the store, version 3

## Needs

Nothing to provide: the bundle declares no vars, model roles, imports needing a grant or prompts from a store or a service.

## Configuration

From revision r2.

- **role.customer**: the role customer is held by customer
- **app.budget.session_micros**: sessions may spend $0.10
- **everything else**: is the node's default
`;

/** support's sheet actors as view/overview lists them (usecase.AppSheetActor), in the sheet's order; a description where the definition declares one. */
const SHEET_ACTORS = [
  { name: 'front', kind: 'agent', place: 'exposed root', description: 'Talks to the customer and hands the order\'s work to triage.' },
  { name: 'archivist', kind: 'relay', place: 'exposed root' },
  { name: 'triage', kind: 'agent', place: 'template, spawned by front', description: 'Looks the order up and drafts the reply a person approves.' },
  { name: 'lookup-order', kind: 'actor', place: 'template, spawned by triage' },
  { name: 'draft-reply', kind: 'agent', place: 'template, spawned by triage' },
];

/** support's summary as the node serves it (usecase.AppSummaryOf): the About's first sentence. */
const SUMMARY = "Support answers a store's customers about their orders: where a parcel is, a refund, a changed address.";

/** The mock's empty app: published, never used. Its sheet lists twenty actors, the Overview's "Show all" case. */
export const EMPTY_APP = 'intake';

const EMPTY_ACTORS = ['desk', 'router', 'triage', 'classify', 'translate', 'summarise', 'extract', 'redact', 'enrich', 'score', 'route-billing', 'route-shipping', 'route-returns', 'escalate', 'notify', 'audit', 'archive', 'retry', 'digest', 'close'];

const EMPTY_SHEET = `# Capability sheet: ${EMPTY_APP}

Code release 0.1.0; configuration of revision r1.

## About

Intake reads every message a store receives, works out what it is about and hands it to the right desk, with anything private taken out first.

- **release**: 0.1.0

## Actors

${EMPTY_ACTORS.map((n, i) => `- **${n}**: ${i === 0 ? 'agent · exposed root' : i === 1 ? 'actor · internal root' : `${i % 3 === 0 ? 'actor' : 'agent'} · template, spawned by router`}\n  - kind: ${i === 0 ? 'agent' : i === 1 || i % 3 === 0 ? 'actor' : 'agent'}`).join('\n')}

## People

- [x] **customer**: principal · self join · admits customer

## A session

- **partition**: none: the app is not partitioned
`;

/** The empty app's overview: a revision live, no session ever opened, nothing spent. */
function emptyOverviewView(name: string): AppOverviewView {
  return {
    asOf: iso(SESSION.now),
    head: {
      name, environment: environment.name, state: 'serving',
      live: { ingress: 'latest', revision: 'r1', release: '0.1.0', publishedAt: ago(2 * HOUR), publishedBy: 'richard' },
      revisions: 1, releases: 1, since: ago(2 * HOUR),
      summary: 'Intake reads every message a store receives, works out what it is about and hands it to the right desk, with anything private taken out first.',
    },
    sheet: {
      markdown: EMPTY_SHEET, release: '0.1.0', revision: 'r1',
      actors: EMPTY_ACTORS.map((n, i) => ({ name: n, kind: i === 0 ? 'agent' : i === 1 || i % 3 === 0 ? 'actor' : 'agent', place: i === 0 ? 'exposed root' : i === 1 ? 'internal root' : 'template, spawned by router' })),
    },
    ingresses: [{ name: 'latest', kind: 'http', target: 'r1', public: true }],
    roots: ['desk'],
    sessions: { count: 0, openedToday: 0, rows: [] },
    needsMe: [],
    spendToday: { spent: 0, prior: 0, hourly: MOCK_ONLY.hourly.map(() => 0) },
    turnsToday: { turns: 0, failed: 0 },
    steps: { today: 0, perSecond: 0 },
    deployments: [{ ingress: 'latest', revision: 'r1', release: '0.1.0', at: ago(2 * HOUR), by: 'richard' }],
  };
}

const MOCK_ONLY = {
  /**
   * The live sessions other than support-main, most recent first: [id, label, state, participants' subjects, spent
   * (micro-dollars), minutes since its last activity]. billing-dispute is parked; refund-request holds the transient item when it comes.
   */
  sessions: [
    ['7a1c09e2-41b3-4e0f-8c55-2d9e6f1a7b10', 'refund-request', 'running', ['Ana', 'Tim'], 1840, 1],
    ['c2d4e6f8-1a3b-4c5d-8e7f-90a1b2c3d4e5', 'order-tracking', 'running', ['Omar'], 960, 2],
    ['5b7d9f1e-2c4a-4b6d-9e8f-0a1b2c3d4e5f', 'address-change', 'idle', ['Sofia', 'Kenji'], 410, 6],
    ['3f8d2b11-9e7c-4a5b-8d6e-1f2a3b4c5d6e', 'billing-dispute', 'parked', ['Nora', 'Lena', 'Dev'], 100_000, 58],
    ['8e0a2c4b-6d1f-4a3e-9b5c-7d8e9f0a1b2c', 'warranty-claim', 'running', ['Felix'], 3120, 9],
    ['1d3f5b7a-9c2e-4d4f-8a6b-2c3d4e5f6a7b', 'returns-desk', 'idle', ['Grace', 'Marco'], 220, 17],
    ['9a1b3c5d-7e2f-4a4b-8c6d-3e4f5a6b7c8d', 'vip-escalation', 'running', ['Preeti', 'James', 'Tanya', 'Richard'], 5480, 21],
    ['4c6e8a0b-2d3f-4e5a-9b7c-4d5e6f7a8b9c', 'gift-card', 'idle', ['Ana'], 130, 33],
    ['6f8a0c2e-4b5d-4f6a-8c9e-5f6a7b8c9d0e', 'account-locked', 'idle', ['Omar', 'Tim'], 75, 47],
    ['2e4a6c8f-0b1d-4c3e-9f5a-6a7b8c9d0e1f', 'late-delivery', 'idle', ['Sofia'], 300, 64],
    ['0b2d4f6a-8c1e-4b3d-9a5f-7b8c9d0e1f2a', 'damaged-item', 'idle', ['Kenji'], 510, 85],
  ] as [string, string, AppSessionState, string[], number, number][],
  /** Spend by the hour from midnight to the fixture's 16:00 hour (the last still filling), in micro-dollars: a quiet night, a busy working day. */
  hourly: [900, 600, 400, 300, 300, 700, 2100, 5400, 9800, 14200, 16900, 18300, 15600, 17400, 19800, 21300, 9600],
  /** Yesterday to the same hour, for the change. */
  prior: 162_000,
  turnsToday: { turns: 412, failed: 6 },
  steps: { today: 2875, perSecond: 1.8 },
  openedToday: 23,
  park: { session: '3f8d2b11-9e7c-4a5b-8d6e-1f2a3b4c5d6e', label: 'billing-dispute', actor: 'triage', lane: 2 as const, reason: 'cap exhausted: $0.1000 of $0.1000', minutes: 58 },
  /**
   * An interrupted call, held in the app whose name says `restart` (as the session mock's `restart` and `connect` ids), so the
   * support app's counts stay as the fixture has them (docs/console-handoff.md "A call in flight at a crash"): warranty-claim's file_claim was in flight when its
   * node restarted 25 minutes before the fixture's now, and its tool's setting is ask, so the runtime asks the operators.
   */
  interrupted: { session: '8e0a2c4b-6d1f-4a3e-9b5c-7d8e9f0a1b2c', label: 'warranty-claim', actor: 'archivist', lane: 3 as const, callId: 'call_w4rr4nt', call: 'file_claim', args: { claim: 'WC-7731', folder: 'open' }, minutes: 25 },
  /** The item that comes and goes: a client tool in refund-request waiting for its answer. */
  transient: { session: '7a1c09e2-41b3-4e0f-8c55-2d9e6f1a7b10', label: 'refund-request', actor: 'front', lane: 1 as const, callId: 'call_31d9c4', call: 'confirm_refund', args: { order: 'A-20517', amount: '$24.00' } },
};

/** The participants' subjects of one of the mock's live sessions other than support-main, in their listed order (the Sessions mock's stacks of marks); none: not one of them. */
export function mockSessionSubjects(id: string): string[] {
  return [...(MOCK_ONLY.sessions.find((r) => r[0] === id)?.[3] ?? [])];
}

/** support-main's row and its two items, from the session mock's view of it. */
function mainSession(): { row: AppSessionRow; items: AppNeedsMeItem[] } {
  const v = sessionOverviewView(SESSION.id);
  const session = { id: v.head.id, label: v.head.label };
  return {
    row: {
      id: v.head.id, label: v.head.label, state: 'waiting', waiting: v.needsMe.length,
      participants: v.participants.length,
      spent: v.spend.spent, lastActivity: v.head.lastActivity,
    },
    items: v.needsMe.map((n) => ({ ...n, session })),
  };
}

/** Whether the app of that name holds the interrupted call (any name with `restart` in it). */
export const holdsRestart = (name: string) => name.includes('restart');

/** The overview of support (under the name asked for), at the fixture's moment. */
export function appOverviewView(name: string = 'support'): AppOverviewView {
  if (name === EMPTY_APP) return emptyOverviewView(name);
  const main = mainSession();
  const park = MOCK_ONLY.park;
  const parkItem: AppNeedsMeItem = {
    kind: 'park', actor: park.actor, lane: park.lane, reason: park.reason, since: ago(park.minutes * MINUTE),
    routes: { unpark: APP_OVERVIEW_ROUTES.unpark, caps: APP_OVERVIEW_ROUTES.caps },
    session: { id: park.session, label: park.label },
  };
  const hold = MOCK_ONLY.interrupted;
  const restart = holdsRestart(name);
  const holdItem: AppNeedsMeItem = {
    kind: 'held', actor: hold.actor, lane: hold.lane, callId: hold.callId, call: hold.call, args: hold.args, reason: 'approval',
    since: ago(hold.minutes * MINUTE), mayAnswer: true, expiresAt: iso(new Date(SESSION.now.getTime() + 35 * MINUTE)), interrupted: true, to: 'the operators',
    prompt: `${hold.call} was in flight when the node restarted, and whether it took effect is unknown. Run it again? Answer approved to run it again, denied to leave it, or give its result if it already completed.`,
    routes: { answer: APP_OVERVIEW_ROUTES.answer },
    session: { id: hold.session, label: hold.label },
  };
  const others: AppSessionRow[] = MOCK_ONLY.sessions.map(([id, label, state, subjects, spent, minutes]) => ({
    id, label, state: restart && id === hold.session ? 'waiting' : state, waiting: id === park.session || (restart && id === hold.session) ? 1 : 0,
    participants: subjects.length, spent, lastActivity: ago(minutes * MINUTE),
  }));
  const rows = [main.row, ...others];
  const spent = MOCK_ONLY.hourly.reduce((a, b) => a + b, 0);
  return {
    asOf: iso(SESSION.now),
    head: {
      name, environment: environment.name, state: 'serving',
      live: { ingress: SESSION.ingress, revision: SESSION.revision, release: SESSION.code, publishedAt: ago(3 * DAY + 2 * HOUR), publishedBy: 'richard' },
      revisions: 2, releases: 3, since: ago(12 * DAY + 5 * HOUR),
      summary: SUMMARY,
    },
    sheet: { markdown: SHEET, release: SESSION.code, revision: SESSION.revision, actors: SHEET_ACTORS.map((a) => ({ ...a })) },
    ingresses: [
      { name: 'latest', kind: 'http', target: 'r2', public: true },
      { name: 'canary', kind: 'http', target: 'r2', public: false },
      { name: 'partners', kind: 'a2a', target: 'r2', public: false },
    ],
    roots: ['front', 'archivist'],
    sessions: { count: rows.length, openedToday: MOCK_ONLY.openedToday, rows },
    // oldest first: the park, the interrupted call, then support-main's held call and its failure
    needsMe: [parkItem, ...(restart ? [holdItem] : []), ...main.items].sort((a, b) => sinceOf(a).localeCompare(sinceOf(b))),
    spendToday: { spent, prior: MOCK_ONLY.prior, hourly: [...MOCK_ONLY.hourly] },
    turnsToday: { ...MOCK_ONLY.turnsToday },
    steps: { ...MOCK_ONLY.steps },
    deployments: [
      { ingress: 'latest', revision: 'r2', release: SESSION.code, at: ago(3 * DAY + 2 * HOUR), by: 'richard' },
      { ingress: 'canary', revision: 'r2', release: SESSION.code, at: ago(4 * DAY + 6 * HOUR), by: 'richard' },
      { ingress: 'partners', revision: 'r1', release: '0.1.0-dev.0', at: ago(9 * DAY), by: 'local' },
      { ingress: 'latest', revision: 'r1', release: '0.1.0-dev.0', at: ago(12 * DAY + 5 * HOUR), by: 'local' },
    ],
    draft: { changes: 3, stagedBy: 'richard', stagedAt: ago(2 * HOUR + 10 * MINUTE) },
  };
}

/** When an item started waiting. */
export const sinceOf = (n: AppNeedsMeItem): string => (n.kind === 'failed' ? n.at : n.since);

/*
 * The mock is live, as the session's is (mock/session.ts): each read applies
 * the events that have happened since the last one, one about every four
 * seconds (the next due 2.5 to 6 s after the last). An event is a turn in one
 * of the running sessions: 1 to 4 steps and 40 to 240 micro-dollars, added to
 * the session, to today's spend and to the hour it fell in (a new hour starts
 * a new bar); the session moves to the top of the list; steps per second
 * drifts by up to 0.2 within 0.4 to 4. Now and then the transient item comes
 * or goes: while it is absent an event raises it one time in eight
 * (refund-request's confirm_refund, waiting for its answer); while present an
 * event clears it one time in four. tick is pure (the clock and the random are
 * given); the loader gives it the wall clock and Math.random.
 */

export interface LiveAppMock {
  view: AppOverviewView;
  /** Wall ms the first read was made at, and the view's asOf then. */
  startedAt: number;
  baseAsOf: number;
  /** Wall ms the next event is due. */
  nextAt: number;
}

const nextGap = (rnd: () => number) => 2500 + rnd() * 3500;

export function liveAppMock(name: string, now: number, rnd: () => number): LiveAppMock {
  const view = appOverviewView(name);
  return { view, startedAt: now, baseAsOf: Date.parse(view.asOf), nextAt: now + nextGap(rnd) };
}

const viewTime = (m: LiveAppMock, at: number) => new Date(m.baseAsOf + (at - m.startedAt));

/** The hour of the operator's day an instant falls in (0 to 23). */
const hourOf = (d: Date) => d.getHours();

function event(v: AppOverviewView, when: Date, rnd: () => number): AppOverviewView {
  const at = iso(when);
  const steps = 1 + Math.floor(rnd() * 4);
  const cost = 40 + Math.floor(rnd() * 201);
  const drift = (rnd() - 0.5) * 0.4;
  const perSecond = Math.round(Math.min(4, Math.max(0.4, v.steps.perSecond + drift)) * 10) / 10;
  // the turn falls in one of the sessions that run (a parked or idle one does not step)
  const running = v.sessions.rows.filter((r) => r.state === 'running' || r.state === 'waiting');
  // an app with nothing running takes no turn: nothing steps, nothing is spent
  if (running.length === 0) return v;
  const who = running[Math.floor(rnd() * running.length)];
  const hourly = [...v.spendToday.hourly];
  const hour = Math.min(23, hourOf(when));
  while (hourly.length <= hour) hourly.push(0);
  hourly[hourly.length - 1] = hourly[hourly.length - 1]! + cost;
  let rows = v.sessions.rows;
  if (who) {
    const moved = { ...who, spent: who.spent + cost, lastActivity: at };
    rows = [moved, ...rows.filter((r) => r.id !== who.id)];
  }
  let needsMe = v.needsMe;
  const t = MOCK_ONLY.transient;
  const present = needsMe.some((n) => n.kind === 'held' && n.callId === t.callId);
  const roll = rnd();
  if (!present && roll < 1 / 8) {
    needsMe = [...needsMe, {
      kind: 'held', actor: t.actor, lane: t.lane, callId: t.callId, call: t.call, args: t.args, reason: 'client',
      step: 40 + Math.floor(rnd() * 20), since: at, mayAnswer: true, routes: { answer: APP_OVERVIEW_ROUTES.answer },
      session: { id: t.session, label: t.label },
    }];
    rows = rows.map((r) => (r.id === t.session ? { ...r, state: 'waiting', waiting: r.waiting + 1 } : r));
  } else if (present && roll < 1 / 4) {
    needsMe = needsMe.filter((n) => !(n.kind === 'held' && n.callId === t.callId));
    rows = rows.map((r) => (r.id === t.session ? { ...r, state: r.waiting > 1 ? 'waiting' : 'running', waiting: r.waiting - 1 } : r));
  }
  return {
    ...v,
    sessions: { ...v.sessions, rows },
    needsMe,
    spendToday: { ...v.spendToday, spent: v.spendToday.spent + cost, hourly },
    turnsToday: { ...v.turnsToday, turns: v.turnsToday.turns + 1 },
    steps: { today: v.steps.today + steps, perSecond },
  };
}

/** Applies every event due by wall time `now`, then moves the read's time to now. */
export function tickApp(m: LiveAppMock, now: number, rnd: () => number): LiveAppMock {
  let view = m.view;
  let nextAt = m.nextAt;
  while (nextAt <= now) {
    view = event(view, viewTime(m, nextAt), rnd);
    nextAt += nextGap(rnd);
  }
  return { ...m, view: { ...view, asOf: iso(viewTime(m, now)) }, nextAt };
}

const live = new Map<string, LiveAppMock>();

/** The live app under that name, stepped on to now: the one the Overview and the Spend mock (mock/spend.ts) both read. */
export function liveApp(name: string, now: number, rnd: () => number): LiveAppMock {
  const m = tickApp(live.get(name) ?? liveAppMock(name, now, rnd), now, rnd);
  live.set(name, m);
  return m;
}

/** The loader: the view, as the API source would answer it (a promise), stepped on to now. */
export async function appOverview(name: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<AppOverviewView> {
  return liveApp(name, now, rnd).view;
}

/** Forgets every live app mock, so the next read starts afresh (tests). */
export function resetLiveAppMocks(): void {
  live.clear();
}
