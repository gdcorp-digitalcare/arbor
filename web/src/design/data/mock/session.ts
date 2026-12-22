// The mock source for a session's views: the kit's session fixture
// (story/pages/session-fixture.ts) mapped into the views' shapes, never copied.
// The fixture's id answers, and so does any other id, as the same session
// under that id, so every /apps/:app/sessions/:id renders. Its app is the
// session's own (ownHeadOf: code-fixer's coding session, book-club's team
// one, support's otherwise), whichever app the address names.
//
// The fixture has no partition, labels, grades, notes count, call id, spawn
// steps, a crowd of participants, the held call's prompt and deadline, the
// budget's lines, the caps, a retry or the agents' own words: MOCK_ONLY holds
// those, the only facts this file adds.
import { ACTIVITY, ACTORS, SESSION } from '../../story/pages/session-fixture';
import { environment } from '../../story/shells/fixture';
import type { ActorKind } from '../../KindMark';
import {
  OVERVIEW_ROUTES, type ActivityItem, type ActorRetry, type ActorSays, type BudgetMode, type NeedsMeItem, type SessionOverviewView, type SpendCap, type TopologyNode,
} from '../views';

const MOCK_ONLY = {
  partition: { name: 'default', mode: 'many' as const },
  labels: [{ key: 'channel', value: 'web' }, { key: 'topic', value: 'order-status' }],
  gradedBy: 2,
  callId: 'call_7f3a20',
  /**
   * Fifteen participants, most recently active first: [subject, audience, seat, minutes since their last activity].
   * Each joined half an hour before it; active while under LIVE_MINUTES.
   */
  participants: [
    ['Richard', 'customer', 'front', 10], ['Tim', 'employee', 'triage', 15], ['Preeti', 'employee', 'triage', 22],
    ['James', 'employee', 'triage', 23], ['Tanya', 'employee', 'triage', 45], ['Ana', 'customer', 'front', 62],
    ['Marco', 'employee', 'lookup-order', 75], ['Sofia', 'customer', 'front', 88], ['Kenji', 'employee', 'draft-reply', 96],
    ['Lena', 'employee', 'triage', 110], ['Omar', 'customer', 'front', 124], ['Grace', 'employee', 'archivist', 137],
    ['Dev', 'employee', 'lookup-order', 150], ['Nora', 'customer', 'front', 166], ['Felix', 'employee', 'draft-reply', 180],
  ] as [string, string, string, number][],
  documents: 0,
  /** The step each actor was spawned at. */
  firstStep: { front: 0, triage: 2, 'lookup-order': 16, 'draft-reply': 26, archivist: 34 } as Record<string, number>,
  /** Each actor's kind, and whether it is declared with instances. */
  kinds: {
    front: { kind: 'agent', instanced: true }, triage: { kind: 'agent', instanced: false }, 'lookup-order': { kind: 'actor', instanced: false },
    'draft-reply': { kind: 'agent', instanced: false }, archivist: { kind: 'relay', instanced: false },
  } as Record<string, { kind: ActorKind; instanced: boolean }>,
  /** lookup_order's declared result: what an operator's answer in its place must look like. */
  lookupOrderResult: {
    type: 'object',
    required: ['order', 'status'],
    additionalProperties: false,
    properties: {
      order: { type: 'string', pattern: '^A-\\d+$', description: 'The order id, as asked.' },
      status: { enum: ['placed', 'shipped', 'in_transit', 'delivered', 'lost'], description: 'Where the order is.' },
      carrier: { type: 'string' },
      eta: { type: 'string', description: 'The expected delivery date, YYYY-MM-DD.' },
    },
  } as Record<string, unknown>,
  /** The held call's own words, who it waits on, and how long after the fixture's now it times out. */
  held: {
    prompt: 'Order A-20481 is past its delivery date; may I ask the carrier for a trace?',
    to: 'the operators',
    expiresIn: 4 * 60_000 + 10_000,
  },
  /** The budget's lines in percent of the pool (conserve, wrap up) and what an exhausted session does. */
  budget: { softPct: 70, wrapPct: 90, onExhausted: 'finish' as const },
  /** The session's steps cap, and lookup-order's allowance (a subtree cap) in micro-dollars. */
  stepsCap: 500,
  allowance: { actor: 'lookup-order', limit: 20_000 },
  /** What each agent says of itself; front's status follows its turn (FRONT_STATUS). */
  says: {
    front: { summary: 'answers the customer and hands the work out', phase: 'answering', waitingOn: ['lookup-order'], refused: { count: 2, last: 'employee' } },
    triage: { status: 'classified the request as order-status', summary: 'sorts the request and sends it on', phase: 'triage' },
    'lookup-order': { status: 'waiting for approval to trace A-20481', summary: 'looks an order up with the carrier', phase: 'lookup' },
    'draft-reply': { status: 'could not draft: the model made no tool call', summary: 'drafts the reply for front', phase: 'drafting' },
    archivist: { status: 'nothing to archive yet', summary: 'keeps the conversation for the record' },
  } as Record<string, ActorSays>,
};

/** front's status line at each turn, in turn: the line is the turn's (turn number modulo the list). */
const FRONT_STATUS = [
  'checking with the carrier for A-20481',
  'telling Ana the trace is under way',
  'waiting on lookup-order for the order',
  'summing up for Ana',
  'reading Ana\'s reply',
];
const frontStatus = (turn: number) => FRONT_STATUS[turn % FRONT_STATUS.length]!;

/*
 * The retry the live mock runs on triage: a cycle every RETRY.cycle ms of the
 * mock's time, quiet for its first RETRY.quiet ms, then RETRY.attempts
 * attempts RETRY.gap apart, each due at the end of its gap, then clear.
 */
const RETRY = { cycle: 44_000, quiet: 8_000, gap: 12_000, attempts: 3, of: 5, actor: 'triage', reason: 'the model is unavailable: the provider answered 503' };

const iso = (d: Date) => d.toISOString();
/** The mock's live window: a participant active within it is active. */
const LIVE_MINUTES = 15;
const MINUTE = 60_000;

function participants(): SessionOverviewView['participants'] {
  const now = SESSION.now.getTime();
  return MOCK_ONLY.participants.map(([identity, audience, seat, ago]) => ({
    identity, audience, seat,
    joinedAt: iso(new Date(now - (ago + 30) * MINUTE)),
    lastActiveAt: iso(new Date(now - ago * MINUTE)),
    active: ago < LIVE_MINUTES,
  }));
}

/** The fixture's per-step costs are a drawing's; the meter's total is SESSION.spent. The series is the costs' running sum, scaled to end at it. */
function spendSeries(): number[] {
  const total = SESSION.costs.reduce<number>((a, c) => a + c, 0);
  let run = 0;
  return SESSION.costs.map((c) => {
    run += c;
    return total === 0 ? 0 : Math.round((run / total) * SESSION.spent);
  });
}

/** The fixture's held call's arguments, from its activity row's payload. */
function heldArgs(): Record<string, unknown> {
  const row = ACTIVITY.find((e) => e.held && e.step === SESSION.held.step);
  try {
    return (JSON.parse(row?.payload ?? '{}') as { args?: Record<string, unknown> }).args ?? {};
  } catch {
    return {};
  }
}

const laneOf = (name: string) => ACTORS.find((a) => a.name === name)?.lane;

/**
 * The mock session that also holds a connection's call (docs/console-handoff.md
 * "Connections, N3"): triage's jira_search waits for Ana to connect atlassian,
 * held three minutes before the fixture's now (its link still good for seven).
 * Any session id that names `connect` is this one, so every other page keeps
 * the fixture's needs me as it is.
 */
export const MOCK_CONNECT_SESSION = 'sess-connect';
export const holdsConnection = (id: string) => id.includes('connect');

function connectionHold(): NeedsMeItem {
  const since = new Date(SESSION.now.getTime() - 3 * MINUTE);
  return {
    kind: 'held', actor: 'triage', lane: laneOf('triage'), callId: 'call_c0nn3c', call: 'jira_search',
    args: { jql: 'project = SUP AND text ~ "A-20481"' }, reason: 'client', step: 30, since: iso(since), mayAnswer: true,
    expiresAt: iso(new Date(since.getTime() + 30 * MINUTE)), prompt: 'connect atlassian', to: 'participant Ana',
    connection: 'atlassian', holder: 'participant', url: 'https://auth.example/authorize?connection=atlassian&state=mock-hold',
    routes: { answer: OVERVIEW_ROUTES.answer },
  };
}

/**
 * The mock session that also holds an interrupted call (docs/console-handoff.md
 * "A call in flight at a crash"): archivist's file_ticket was in flight when
 * its node restarted ninety seconds before the fixture's now, and its tool's
 * setting is ask, so the runtime asks the operators whether to run it again.
 * Any session id that names `restart` is this one, as `connect` names the
 * connection's, so every other page keeps the fixture's needs me as it is.
 */
export const MOCK_RESTART_SESSION = 'sess-restart';
export const holdsInterrupted = (id: string) => id.includes('restart');

function interruptedHold(): NeedsMeItem {
  const since = new Date(SESSION.now.getTime() - 90_000);
  return {
    kind: 'held', actor: 'archivist', lane: laneOf('archivist'), callId: 'call_r3st4rt', call: 'file_ticket',
    args: { ticket: 'TCK-48211', folder: 'resolved' }, reason: 'approval', since: iso(since), mayAnswer: true,
    expiresAt: iso(new Date(since.getTime() + 15 * 60_000)), interrupted: true, to: 'the operators',
    prompt: 'file_ticket was in flight when the node restarted, and whether it took effect is unknown. Run it again? Answer approved to run it again, denied to leave it, or give its result if it already completed.',
    routes: { answer: OVERVIEW_ROUTES.answer },
  };
}

function needsMe(id: string = SESSION.id): NeedsMeItem[] {
  const failedAt = ACTIVITY.find((e) => e.bad && e.actor === SESSION.failed.actor)?.time ?? SESSION.now;
  return [
    {
      kind: 'held', actor: SESSION.held.actor, lane: laneOf(SESSION.held.actor), callId: MOCK_ONLY.callId, call: SESSION.held.call,
      args: heldArgs(), reason: 'approval', step: SESSION.held.step, since: iso(SESSION.held.since), mayAnswer: true,
      schema: MOCK_ONLY.lookupOrderResult,
      expiresAt: iso(new Date(SESSION.now.getTime() + MOCK_ONLY.held.expiresIn)), prompt: MOCK_ONLY.held.prompt, to: MOCK_ONLY.held.to,
      routes: { answer: OVERVIEW_ROUTES.answer },
    },
    ...(holdsConnection(id) ? [connectionHold()] : []),
    ...(holdsInterrupted(id) ? [interruptedHold()] : []),
    { kind: 'failed', actor: SESSION.failed.actor, lane: laneOf(SESSION.failed.actor), step: SESSION.failed.step, reason: SESSION.failed.reason, at: iso(failedAt) },
  ];
}

/**
 * The view with `actor`'s retry set (none: cleared), as the node would answer
 * it: a pending retry leaves the actor running (warn, it waits on the
 * provider); a spent one is a failure that waits on a human, so it joins needs
 * me as a failed item at the actor's last step (replacing any it had there).
 * Clearing it restores the actor's own state from the fixture.
 */
export function withRetry(v: SessionOverviewView, actor: string, retry: ActorRetry | undefined): SessionOverviewView {
  const base = ACTORS.find((a) => a.name === actor);
  const miniTopology = v.miniTopology.map((n): TopologyNode => {
    if (n.name !== actor) return n;
    const { retry: _old, ...rest } = n;
    if (!retry) return { ...rest, tone: base?.tone ?? n.tone, state: base?.state ?? n.state };
    return retry.exhausted ? { ...rest, tone: 'bad', state: 'Parked', retry } : { ...rest, tone: 'warn', state: 'Running', retry };
  });
  const node = miniTopology.find((n) => n.name === actor);
  const others = v.needsMe.filter((m) => !(m.kind === 'failed' && m.actor === actor && m.reason.startsWith('retries exhausted')));
  const needsMe: NeedsMeItem[] = retry?.exhausted && node
    ? [...others, { kind: 'failed', actor, lane: node.lane, step: node.lastStep ?? v.steps.count, reason: `retries exhausted: ${retry.reason}`, at: retry.at! }]
    : others;
  return { ...v, miniTopology, needsMe, errors: needsMe.filter((m) => m.kind === 'failed').length };
}

/** The live mock's retry on triage at `sinceStart` ms of the mock's time (view time `now`): an attempt pending, or none. */
export function retryAt(sinceStart: number, now: Date): ActorRetry | undefined {
  const t = sinceStart % RETRY.cycle;
  if (t < RETRY.quiet) return undefined;
  const attempt = Math.floor((t - RETRY.quiet) / RETRY.gap) + 1;
  const due = RETRY.quiet + attempt * RETRY.gap;
  return { at: iso(new Date(now.getTime() + (due - t))), attempt, of: RETRY.of, exhausted: false, reason: RETRY.reason };
}

/** The budget's mode for a spend against the money cap: conserve past its soft line, wrap up past its wrap-up line, exhausted at its limit. */
export function modeOf(caps: readonly SpendCap[], spent: number): BudgetMode {
  const money = caps.find((c) => c.kind === 'money');
  if (!money) return 'normal';
  if (spent >= money.limit) return 'exhausted';
  if (money.wrapUp !== undefined && spent >= money.wrapUp) return 'wrap_up';
  if (money.soft !== undefined && spent >= money.soft) return 'conserve';
  return 'normal';
}

/** The caps with what each has used: money the session's spend, steps its count, an allowance its actor's inclusive spend. */
function capsUsed(caps: readonly SpendCap[], spent: number, steps: number, tree: readonly TopologyNode[]): SpendCap[] {
  return caps.map((c) => ({
    ...c,
    used: c.kind === 'money' ? spent : c.kind === 'steps' ? steps : tree.find((n) => n.name === c.scope)?.inclusive ?? c.used,
  }));
}

function spendCaps(tree: readonly TopologyNode[]): SpendCap[] {
  const pct = (p: number) => Math.round((SESSION.cap * p) / 100);
  return capsUsed([
    { kind: 'money', limit: SESSION.cap, used: 0, soft: pct(MOCK_ONLY.budget.softPct), wrapUp: pct(MOCK_ONLY.budget.wrapPct) },
    { kind: 'steps', limit: MOCK_ONLY.stepsCap, used: 0 },
    { kind: 'subtree', scope: MOCK_ONLY.allowance.actor, limit: MOCK_ONLY.allowance.limit, used: 0 },
  ], SESSION.spent, SESSION.steps, tree);
}

/** The tree: front's children under it (the fixture's `child`), archivist and front the roots; each node's spawn step from MOCK_ONLY, its last step from the tail. */
function miniTopology(turn: number | undefined): TopologyNode[] {
  const root = ACTORS.find((a) => !a.child)?.name;
  return ACTORS.map((a) => {
    const last = ACTIVITY.filter((e) => e.actor === a.name).sort((x, y) => y.time.getTime() - x.time.getTime())[0];
    const first = MOCK_ONLY.firstStep[a.name];
    const says = saysOf(a.name, turn);
    return {
      name: a.name, lane: a.lane, tone: a.tone, state: a.state, own: a.own, inclusive: a.inclusive,
      kind: MOCK_ONLY.kinds[a.name]?.kind ?? 'actor', instanced: MOCK_ONLY.kinds[a.name]?.instanced ?? false,
      ...(first !== undefined ? { firstStep: first } : {}),
      ...(last ? { lastStep: last.step, lastAt: iso(last.time) } : {}),
      ...(a.child && root ? { parent: root } : {}),
      ...(says ? { says } : {}),
    };
  });
}

/** What an actor says at front's turn `turn`: MOCK_ONLY's, front's status the turn's. */
function saysOf(name: string, turn: number | undefined): ActorSays | undefined {
  const says = MOCK_ONLY.says[name];
  if (!says) return undefined;
  return name === 'front' ? { status: frontStatus(turn ?? 0), ...says } : says;
}

const activity = (): ActivityItem[] => ACTIVITY.map((e) => ({
  step: e.step, at: iso(e.time), actor: e.actor, lane: e.lane, head: e.head, detail: e.detail,
  ...(e.held ? { held: true } : {}), ...(e.bad ? { bad: true } : {}),
}));

/** The current turn: the newest "turn N" row in the tail. */
function currentTurn(): SessionOverviewView['steps']['turn'] {
  const row = [...ACTIVITY].sort((x, y) => y.time.getTime() - x.time.getTime()).find((e) => /^turn \d+$/.test(e.head));
  return row ? { actor: row.actor, number: Number(row.head.slice(5)), step: row.step } : undefined;
}

/**
 * The mock sessions with stories of their own (the coding session,
 * ledgerCoding.ts; the team session, ledgerTeam.ts) keep their own name and
 * app in the head, so the shell's breadcrumb and every page's head name them;
 * the rest of their overview is the fixture's.
 */
function ownHeadOf(id: string): { label: string; app: string } | undefined {
  if (id.includes('coding')) return { label: 'slug-fix', app: 'code-fixer' };
  if (id.includes('team')) return { label: 'reading-list', app: 'book-club' };
  return undefined;
}

/** The overview of the fixture's session, under the id asked for. */
export function sessionOverviewView(id: string = SESSION.id): SessionOverviewView {
  const last = ACTIVITY.reduce((m, e) => (e.time > m ? e.time : m), SESSION.created);
  const nm = needsMe(id);
  const turn = currentTurn();
  const tree = miniTopology(turn?.number);
  const caps = spendCaps(tree);
  return {
    asOf: iso(SESSION.now),
    head: {
      id, label: ownHeadOf(id)?.label ?? SESSION.label, environment: environment.name, app: ownHeadOf(id)?.app ?? SESSION.app, release: SESSION.code, revision: SESSION.revision,
      ingress: SESSION.ingress, partition: MOCK_ONLY.partition, placement: SESSION.placed.split(' · ')[0]!,
      opened: iso(SESSION.created), elapsed: SESSION.elapsed, lastActivity: iso(last), state: 'running',
      kind: 'live', outcome: null,
    },
    spend: { spent: SESSION.spent, cap: SESSION.cap, series: spendSeries(), mode: modeOf(caps, SESSION.spent), onExhausted: MOCK_ONLY.budget.onExhausted, caps },
    steps: { count: SESSION.steps, turn },
    needsMe: nm,
    errors: nm.filter((n) => n.kind === 'failed').length,
    participants: participants(),
    labels: MOCK_ONLY.labels,
    gradedBy: MOCK_ONLY.gradedBy,
    miniTopology: tree,
    recentActivity: activity(),
    memory: { notes: ACTIVITY.filter((e) => e.head === 'remembered').length },
    documents: { count: MOCK_ONLY.documents },
  };
}

/*
 * The mock is live: a session being watched keeps stepping. Each read applies
 * the events that have happened since the last one: on average one about every
 * four seconds (the next due 2.5 to 6 s after the last), each 1 to 3 steps at
 * front's turn and 20 to 120 micro-dollars of spend (never past the cap), the
 * spend line one point longer, the tail one row newer (the oldest dropped, so
 * its length holds), the read's time and the elapsed moved to now; front's
 * status line follows its turn, the caps' use follows the spend and the steps
 * and the budget's mode the money cap's lines (conserve past 70 %). triage
 * runs a retry cycle on the mock's clock (retryAt: every 44 s, quiet for 8,
 * then three attempts 12 s apart, then clear). A held call past its deadline
 * is held again for ten minutes. Otherwise needs me, the participants and the
 * errors stay as they are. tick is pure (the clock and the random are given),
 * so a test drives it; the loader gives it the wall clock and Math.random.
 */

/** The live mock of one session: its view, when the next event is due, and the wall time the mock's time is counted from. */
export interface LiveMock {
  view: SessionOverviewView;
  /** Wall ms the first read was made at, and the view's asOf then. */
  startedAt: number;
  baseAsOf: number;
  baseElapsed: number;
  /** Wall ms the next event is due. */
  nextAt: number;
}

/** The gap to the next event, in ms: 2.5 to 6 s. */
const nextGap = (rnd: () => number) => 2500 + rnd() * 3500;

/** A live mock started at wall time `now`: the fixture's view, its first event still to come. */
export function liveMock(id: string, now: number, rnd: () => number): LiveMock {
  const view = sessionOverviewView(id);
  return { view, startedAt: now, baseAsOf: Date.parse(view.asOf), baseElapsed: view.head.elapsed, nextAt: now + nextGap(rnd) };
}

/** The view's time for wall time `at`. */
const viewTime = (m: LiveMock, at: number) => new Date(m.baseAsOf + (at - m.startedAt));

/** One event at wall time `at`: front takes a turn of 1 to 3 steps and spends 20 to 120 micro-dollars, held to the cap. */
function event(v: SessionOverviewView, when: Date, rnd: () => number): SessionOverviewView {
  const steps = 1 + Math.floor(rnd() * 3);
  const wanted = 20 + Math.floor(rnd() * 101);
  const spent = v.spend.cap === undefined ? v.spend.spent + wanted : Math.min(v.spend.cap, v.spend.spent + wanted);
  const cost = spent - v.spend.spent;
  const count = v.steps.count + steps;
  const actor = v.steps.turn?.actor ?? 'front';
  const turn = (v.steps.turn?.number ?? 0) + 1;
  const at = iso(when);
  const lane = v.miniTopology.find((n) => n.name === actor)?.lane ?? 1;
  const row: ActivityItem = { step: count, at, actor, lane, head: `turn ${turn}`, detail: rnd() < 0.5 ? 'consumed user_msg, replied' : 'consumed tool_result, replied' };
  return {
    ...v,
    head: { ...v.head, lastActivity: at },
    spend: { ...v.spend, spent, series: [...v.spend.series, spent] },
    steps: { count, turn: { actor, number: turn, step: count } },
    miniTopology: v.miniTopology.map((n) => (n.name === actor
      ? { ...n, own: n.own + cost, inclusive: n.inclusive + cost, lastStep: count, lastAt: at, ...(n.says && n.name === 'front' ? { says: { ...n.says, status: frontStatus(turn) } } : {}) }
      : n)),
    // oldest first, as the fixture's: the newest at the end, the oldest dropped, so the tail keeps its length
    recentActivity: [...v.recentActivity.slice(1), row],
  };
}

/** Applies every event due by wall time `now`, then moves the read's time and the elapsed to now. */
export function tick(m: LiveMock, now: number, rnd: () => number): LiveMock {
  let view = m.view;
  let nextAt = m.nextAt;
  while (nextAt <= now) {
    view = event(view, viewTime(m, nextAt), rnd);
    nextAt += nextGap(rnd);
  }
  const at = viewTime(m, now);
  view = { ...view, asOf: iso(at), head: { ...view.head, elapsed: m.baseElapsed + (now - m.startedAt) } };
  view = withRetry(view, RETRY.actor, retryAt(now - m.startedAt, at));
  return { ...m, view: withMoney(withExpiry(view, at)), nextAt };
}

/** The caps' use and the budget's mode at the view's spend and steps. */
function withMoney(v: SessionOverviewView): SessionOverviewView {
  const caps = capsUsed(v.spend.caps, v.spend.spent, v.steps.count, v.miniTopology);
  return { ...v, spend: { ...v.spend, caps, mode: modeOf(caps, v.spend.spent) } };
}

/** A held call past its deadline is held again for ten minutes (the mock's stand-in for the timeout and the tool asking again), so the live page keeps its deadline. */
function withExpiry(v: SessionOverviewView, at: Date): SessionOverviewView {
  const needsMe = v.needsMe.map((n) => {
    if (n.kind !== 'held' || n.expiresAt === undefined || Date.parse(n.expiresAt) > at.getTime()) return n;
    return { ...n, expiresAt: iso(new Date(at.getTime() + 10 * 60_000)) };
  });
  return needsMe.some((n, i) => n !== v.needsMe[i]) ? { ...v, needsMe } : v;
}

/** The live mocks, one a session id, each started at its first read. */
const live = new Map<string, LiveMock>();

/** The loader: the view, as the API source would answer it (a promise), stepped on to now. */
export async function sessionOverview(id: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<SessionOverviewView> {
  const m = tick(live.get(id) ?? liveMock(id, now, rnd), now, rnd);
  live.set(id, m);
  return m.view;
}

/** Forgets every live mock, so the next read starts afresh (tests). */
export function resetLiveMocks(): void {
  live.clear();
}
