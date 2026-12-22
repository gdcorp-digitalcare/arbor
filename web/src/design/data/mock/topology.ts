// The mock source for view/topology: the overview's mock (mock/session.ts),
// the same five actors with the same states, spends and last steps, plus the
// facts only the tree carries. It is built from the overview's live mock, so
// the two pages read one session stepping on: front's steps, spend and recent
// steps grow with each event.
//
// MOCK_ONLY holds what neither the fixture nor the overview has: each actor's
// step count (summing to the session's 36), its inbox and outbox, what it is
// doing, its recent steps before the live tail, and the edges.
import { ACTIVITY, ACTORS, SESSION } from '../../story/pages/session-fixture';
import { ViewError } from '../errors';
import { sessionOverview } from './session';
import { sessionLedger, stepDetailOf } from './ledger';
import type { ActorPrincipal, SessionOverviewView } from '../views';
import type { SessionLedgerView } from '../ledgerViews';
import type { SessionActorView, SessionTopologyView, TopologyActor, TopologyEdge, TopologyFlow, TopologyStep } from '../topologyViews';

const MOCK_ONLY = {
  /**
   * Who each actor acts for: front, instanced per customer, is bound to Ana
   * (its calls use her connections); the rest act for the app.
   */
  principal: { front: { kind: 'participant', participant: 'p-ana', name: 'Ana' } } as Record<string, ActorPrincipal>,
  /** Steps each actor has committed at the fixture's step 36 (front's grows live). */
  steps: { front: 23, triage: 9, 'lookup-order': 3, 'draft-reply': 1, archivist: 0 } as Record<string, number>,
  /** [waiting in the inbox, sent from the outbox]. */
  boxes: { front: [1, 14], triage: [0, 4], 'lookup-order': [0, 1], 'draft-reply': [1, 0], archivist: [0, 0] } as Record<string, [number, number]>,
  /** What each is doing when it is not done or closed; front's is its live turn. */
  doing: { 'lookup-order': 'lookup_order, held for approval', 'draft-reply': 'model returned no tool call' } as Record<string, string>,
  /** Each actor's steps, newest first, that the fixture's tail does not hold: [step, head, detail]. */
  history: {
    front: [[34, 'bound', '@root:archivist'], [26, 'spawned', 'draft-reply'], [16, 'spawned', 'lookup-order']],
    triage: [[12, 'called', 'classify_intent'], [8, 'called', 'search_kb'], [3, 'turn 1', 'consumed handoff']],
    'lookup-order': [[18, 'called', 'fetch_customer'], [17, 'turn 1', 'consumed lookup_request']],
  } as Record<string, [number, string, string][]>,
  edges: [
    { kind: 'peer', from: 'front', to: 'archivist', via: '@root:archivist' },
    { kind: 'subscription', from: 'archivist', to: 'front', via: 'outbox' },
  ] as TopologyEdge[],
  /**
   * The messages at the fixture's step 36, one direction a row (null: the
   * outside), by kind. front's 14 sent are its replies, handoffs and the
   * binding's one; the outside's grow with the live turn (flowsOf).
   */
  flows: [
    [null, 'front', { user_message: 6 }],
    ['front', null, { reply: 9 }],
    ['front', 'triage', { handoff: 2 }],
    ['triage', 'front', { report: 3 }],
    ['triage', 'lookup-order', { lookup_request: 1 }],
    ['front', 'lookup-order', { lookup_request: 1 }],
    ['lookup-order', 'front', { report: 1 }],
    ['front', 'draft-reply', { draft_request: 1 }],
    ['front', 'archivist', { archive: 1 }],
  ] as [string | null, string | null, Record<string, number>][],
};

/**
 * The flows at the session's age: MOCK_ONLY's, the outside's grown by the
 * steps the live turn has taken since step 36 (a message in for every other
 * step, a reply for each), each over the minutes the session has been open.
 */
function flowsOf(grown: number, elapsedMs: number): TopologyFlow[] {
  const minutes = Math.max(elapsedMs, 1) / 60_000;
  return MOCK_ONLY.flows.map(([from, to, kinds]) => {
    const more = from === null ? Math.floor(grown / 2) : to === null ? grown : 0;
    const k = Object.fromEntries(Object.entries(kinds).map(([kind, n]) => [kind, n + more]));
    const count = Object.values(k).reduce((t, n) => t + n, 0);
    return { from, to, count, perMinute: Math.round((count / minutes) * 10) / 10, kinds: k };
  });
}

/** How many recent steps an actor carries. */
const RECENT = 5;
const iso = (d: Date) => d.toISOString();

/** A step's time where the tail does not say: the session's steps spread evenly over its first 85 s. */
const stepTime = (step: number) => iso(new Date(SESSION.created.getTime() + (step / SESSION.steps) * SESSION.elapsed));

/** A step's cost from the spend line (the running spend after each step): the difference to the step before. */
function costOf(series: readonly number[], step: number): number {
  const at = series[step - 1];
  if (at === undefined) return 0;
  return Math.max(0, at - (series[step - 2] ?? 0));
}

/** An actor's last five steps: the overview's tail (live) and the fixture's, then MOCK_ONLY's, newest first. */
function recentOf(name: string, overview: SessionOverviewView): TopologyStep[] {
  const seen = new Map<number, TopologyStep>();
  const series = overview.spend.series;
  for (const e of overview.recentActivity.filter((r) => r.actor === name)) {
    seen.set(e.step!, { step: e.step!, at: e.at, head: e.head, detail: e.detail, cost: costOf(series, e.step!), ...(e.held ? { held: true } : {}), ...(e.bad ? { bad: true } : {}) });
  }
  // the fixture's rows the live tail has dropped
  for (const e of ACTIVITY.filter((r) => r.actor === name && !seen.has(r.step))) {
    seen.set(e.step, { step: e.step, at: iso(e.time), head: e.head, detail: e.detail, cost: costOf(series, e.step), ...(e.held ? { held: true } : {}), ...(e.bad ? { bad: true } : {}) });
  }
  for (const [step, head, detail] of MOCK_ONLY.history[name] ?? []) {
    if (!seen.has(step)) seen.set(step, { step, at: stepTime(step), head, detail, cost: costOf(series, step) });
  }
  return [...seen.values()].sort((a, b) => b.step - a.step).slice(0, RECENT);
}

/** The tree from the overview's view: its actors, with what only the topology carries. */
export function topologyViewOf(overview: SessionOverviewView): SessionTopologyView {
  // the steps the session has taken since the fixture's 36 are the live turn's actor's
  const grown = overview.steps.count - SESSION.steps;
  const turnActor = overview.steps.turn?.actor;
  const actors = overview.miniTopology.map((n): TopologyActor => {
    const fixture = ACTORS.find((a) => a.name === n.name);
    const need = overview.needsMe.find((m) => m.actor === n.name)?.kind;
    const [inbox, outbox] = MOCK_ONLY.boxes[n.name] ?? [0, 0];
    const doing = n.name === turnActor && overview.steps.turn ? `turn ${overview.steps.turn.number}` : MOCK_ONLY.doing[n.name];
    return {
      name: n.name, lane: n.lane, kind: n.kind, instanced: n.instanced,
      ...(n.parent !== undefined ? { parent: n.parent } : {}),
      tone: n.tone, state: n.state,
      ...(doing !== undefined ? { doing } : {}),
      ...(need !== undefined ? { needs: need } : {}),
      ...(n.retry !== undefined ? { retry: n.retry } : {}),
      ...(n.says !== undefined ? { says: n.says } : {}),
      principal: MOCK_ONLY.principal[n.name] ?? { kind: 'app' },
      own: n.own, inclusive: n.inclusive,
      calls: fixture?.calls ?? 0,
      tokens: { input: fixture?.tokens[0] ?? 0, output: fixture?.tokens[1] ?? 0 },
      steps: (MOCK_ONLY.steps[n.name] ?? 0) + (n.name === turnActor ? Math.max(0, grown) : 0),
      inbox, outbox,
      ...(n.lastStep !== undefined ? { lastStep: n.lastStep } : {}),
      ...(n.lastAt !== undefined ? { lastAt: n.lastAt } : {}),
      recent: recentOf(n.name, overview),
    };
  });
  return {
    asOf: overview.asOf,
    head: (({ id, label, state, app, release, revision, ingress, partition, placement, opened, elapsed, kind, replayOf, outcome }) => ({
      id, label, state, app, release, revision, ingress, partition, placement, opened, elapsed, kind,
      ...(replayOf !== undefined ? { replayOf } : {}), ...(outcome !== undefined ? { outcome } : {}),
    }))(overview.head),
    labels: overview.labels,
    spend: { spent: overview.spend.spent, ...(overview.spend.cap !== undefined ? { cap: overview.spend.cap } : {}) },
    steps: { count: overview.steps.count },
    actors,
    edges: MOCK_ONLY.edges,
    entry: { actor: overview.miniTopology.find((n) => n.parent === undefined)?.name ?? '', ingress: overview.head.ingress },
    flows: flowsOf(Math.max(0, grown), overview.head.elapsed),
  };
}

/** The loader: the tree of the overview's live mock, as the API source would answer it. */
export async function sessionTopology(id: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<SessionTopologyView> {
  return topologyViewOf(await sessionOverview(id, now, rnd));
}

/*
 * view/topology/actors/{name}: one actor whole, from the tree's row (above),
 * the ledger's mock (its steps, their costs, marks, state and notes) and the
 * overview's (its needs, the caps). ACTOR_ONLY holds what none of them has:
 * each actor's wake policy and lifetime, what its parent hears from it, what
 * waits in its inbox and what is pending in its outbox. actorViewOf is pure
 * (the overview and the ledger are given), so a test drives it through tick
 * and tickLedger.
 */

const MINUTE = 60_000;

const ACTOR_ONLY = {
  /** The node the session's turns run on (the ledger mock's). */
  node: 'east-1',
  /** [wake policy in the module's words, retry wakes, idle limit in minutes, hard end in minutes after the session opened]. */
  lifetime: {
    front: ['each message, one at a time', 5, 30, undefined],
    triage: ['each message, one at a time', 5, 10, undefined],
    'lookup-order': ['each message, one at a time', 5, 15, 60],
    'draft-reply': ['its first message only', 3, 5, 20],
    archivist: ['its subscription, batched every 30s', 0, undefined, undefined],
  } as Record<string, [string, number, number | undefined, number | undefined]>,
  /** What the parent hears from each child (ChildSpec.Report). */
  report: { triage: ['child_report'], 'lookup-order': ['child_report', 'status'], 'draft-reply': ['child_event'] } as Record<string, string[]>,
  /** What waits in each inbox: [kind, sender (null: outside), speaker, ms before now it was written, ms after now it is due (none: due now)]. Counts match the tree's inbox. */
  waiting: {
    front: [['user_msg', null, 'Ana', 3_000, undefined]],
    'draft-reply': [['wake', null, undefined, 12_000, 5 * MINUTE]],
  } as Record<string, [string, string | null, string | undefined, number, number | undefined][]>,
  /** Sends committed and not yet delivered: [kind, to, ms after now it is due] (front's follow-up timer to itself). */
  pending: { front: [['wake', 'front', 10 * MINUTE]] } as Record<string, [string, string | null, number][]>,
  /** The roles each door turns away now (its inbox control, from its state). */
  refuses: { front: ['employee'] } as Record<string, string[]>,
};

/** How many of its steps the page lists. */
const RECENT_ROWS = 20;

/** The actor whole at the overview's and the ledger's reading; undefined for a name the session has no actor by. */
export function actorViewOf(overview: SessionOverviewView, ledger: SessionLedgerView, name: string): SessionActorView | undefined {
  const tree = topologyViewOf(overview);
  const actor = tree.actors.find((a) => a.name === name);
  if (!actor) return undefined;
  const fixture = ACTORS.find((a) => a.name === name);
  const now = Date.parse(overview.asOf);
  const at = (ms: number) => iso(new Date(now + ms));
  const rows = ledger.rows.filter((r) => r.actor === name);
  const lane = ledger.actors.find((a) => a.name === name);
  const spawnStep = lane?.from ?? 0;
  const spawnRow = ledger.rows.find((r) => r.step === spawnStep);

  // its own spend after each of its steps, scaled so it ends at its own (the ledger's costs are the session line's share)
  const costs = rows.map((r) => r.cost);
  const total = costs.reduce((t, c) => t + c, 0);
  let run = 0;
  const series = costs.map((c) => { run += c; return total === 0 ? 0 : Math.round((run / total) * actor.own); });

  // its last state and its notes, from the steps' commits (the newest step whose commit the ledger holds)
  const details = rows.map((r) => stepDetailOf(ledger, r.step)).filter((d): d is NonNullable<typeof d> => d !== undefined);
  const lastDetail = details[details.length - 1];
  const memory = details.flatMap((d) => d.notes.filter((n) => n.type === 'memory.remember').map((n) => {
    const b = n.body as { key?: unknown; text?: unknown };
    return { key: String(b.key ?? ''), text: String(b.text ?? ''), step: d.step };
  }));

  // the claim: the live turn's actor holds one now; another's is its last turn's, released
  const turn = overview.steps.turn;
  const lastEpoch = rows.reduce((m, r) => Math.max(m, r.epoch), 0);
  const firstOfEpoch = (e: number) => rows.find((r) => r.epoch === e);
  const claim = turn && turn.actor === name
    ? { node: ACTOR_ONLY.node, epoch: turn.number, since: firstOfEpoch(turn.number)?.at ?? overview.asOf, open: true }
    : { node: ACTOR_ONLY.node, epoch: lastEpoch, since: firstOfEpoch(lastEpoch)?.at ?? iso(SESSION.created), open: false };

  const edges = tree.edges.filter((e) => e.from === name || e.to === name);
  const children = tree.actors.filter((a) => a.parent === name).map((a) => a.name);
  const named = new Set([...(actor.parent ? [actor.parent] : []), ...children, ...edges.flatMap((e) => [e.from, e.to])].filter((n) => n !== name));
  const [wake, retryWakes, idle, end] = ACTOR_ONLY.lifetime[name] ?? ['each message, one at a time', 5, undefined, undefined];
  const byKind: Record<string, number> = {};
  for (const f of tree.flows.filter((fl) => fl.from === name)) for (const [k, n] of Object.entries(f.kinds)) byKind[k] = (byKind[k] ?? 0) + n;
  const refused = actor.says?.refused && actor.says.refused.count > 0
    ? [{ role: actor.says.refused.last, count: actor.says.refused.count, lastAt: ledger.rows.find((r) => r.actor === name && r.kind === 'refused')?.at ?? overview.asOf }]
    : [];
  const money = overview.spend.caps.find((c) => c.kind === 'money');

  return {
    asOf: overview.asOf,
    head: tree.head,
    labels: tree.labels,
    steps: tree.steps,
    actor,
    id: fixture?.id ?? name,
    definition: fixture?.definition ?? name,
    spawned: { step: spawnStep, at: spawnRow?.at ?? iso(SESSION.created) },
    turns: { count: new Set(rows.map((r) => r.epoch)).size, failed: rows.filter((r) => r.marks.some((m) => m.kind === 'failed')).length },
    needs: overview.needsMe.filter((n) => n.actor === name),
    spend: {
      series,
      caps: overview.spend.caps.filter((c) => (c.kind === 'actor' || c.kind === 'subtree') && c.scope === name),
      ...(money ? { session: money } : {}),
      mode: overview.spend.mode,
      onExhausted: overview.spend.onExhausted,
    },
    inbox: {
      waiting: (ACTOR_ONLY.waiting[name] ?? []).map(([kind, from, speaker, ago, due], i) => ({
        seq: 300 + i + rows.length, kind, from, ...(speaker ? { speaker } : {}), at: at(-ago), ...(due !== undefined ? { dueAt: at(due) } : {}),
      })),
      refuses: ACTOR_ONLY.refuses[name] ?? [],
      refused,
    },
    outbox: {
      sent: actor.outbox!,
      byKind,
      pending: (ACTOR_ONLY.pending[name] ?? []).map(([kind, to, due]) => ({ kind, to, step: actor.lastStep ?? 0, dueAt: at(due) })),
    },
    bindings: {
      ...(actor.parent ? { parent: { name: actor.parent, report: ACTOR_ONLY.report[name] ?? [] } } : {}),
      children,
      edges,
    },
    others: tree.actors.filter((a) => named.has(a.name)).map((a) => ({ name: a.name, lane: a.lane, kind: a.kind, instanced: a.instanced })),
    claim,
    lifetime: {
      wake, retryWakes,
      ...(idle !== undefined ? { idleMs: idle * MINUTE } : {}),
      ...(end !== undefined ? { maxLifetimeAt: iso(new Date(SESSION.created.getTime() + end * MINUTE)) } : {}),
    },
    memory,
    state: { step: lastDetail?.step ?? spawnStep, release: overview.head.release, doc: lastDetail?.state.after ?? {} },
    ledger: {
      costs,
      marks: rows.flatMap((r, i) => r.marks.filter((m) => m.kind === 'held' || m.kind === 'failed').map((m) => ({ at: i + 1, tone: m.kind === 'held' ? 'warn' as const : 'bad' as const }))),
      rows: rows.slice(-RECENT_ROWS),
    },
  };
}

/** The loader: the actor of the overview's live mock, its ledger stepped on to the same reading; not_found.actor for a name the session has none by. */
export async function sessionActor(id: string, name: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<SessionActorView> {
  const ledger = await sessionLedger(id, now, rnd);
  // the same reading: the ledger has stepped the overview's live mock to `now`, so this read moves nothing
  const overview = await sessionOverview(id, now, rnd);
  const v = actorViewOf(overview, ledger, name);
  if (!v) throw new ViewError({ code: 'not_found.actor', reason: `the session has no actor ${name}` });
  return v;
}
