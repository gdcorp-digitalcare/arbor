// The Activity view as the page draws it (Activity.tsx): the marble strip's
// lanes (values/MarbleStrip.tsx), each actor's figures for the band's
// statistics, and the table's rows in the order they are read. Pure, so the
// tests read what the page draws.
//
// What the marble strip says for Activity (an activity is a lasting period, an
// act an instant; the view tells both, so nothing is inferred from steps):
//   line      an actor from the act that started it (or the span's start) to
//             its closed act (or the span's end), ending on the bar where the
//             view says it closed
//   wait      the line dashed while the actor waits on a person: between two
//             turns of one activity when the second was woken by the answer to
//             a call held for a person; in an open turn holding a call for a
//             person, from the hold; after the last turn of an activity waiting
//             for a person, to its end or now
//   marble    an act: a tool call (called, asked), a held call (asked_person),
//             a start of another actor (started), a reply (replied), a failure
//             (crashed, or an act in the bad tone)
// Mechanical activities and acts are drawn only with the mechanics shown, as
// the table shows them.
import type { StripLane, StripTick, StripWait, TickKind } from '../../values/MarbleStrip';
import type { Lane } from '../../values/ActorName';
import type { Act, Activity, ActivityNeed, SessionActivityView } from '../../data/activityViews';
import { actKey, activityKey } from './ActivityKeys';
import { ACTION_COUNT, OUTCOME, actionOf, shownAct, treeOf } from './ActivityWords';

const ms = (iso: string) => Date.parse(iso);

/** Each actor's lane, in the view's tree order: one of the kit's eight, cycled (the page's lanesOf). */
const laneOf = (view: Pick<SessionActivityView, 'actors'>, id: string): Lane => (((Math.max(0, view.actors.findIndex((a) => a.id === id)) % 8) + 1) as Lane);

/** An activity is shown: not bookkeeping, or the mechanics are shown. */
export const shownActivity = (a: Pick<Activity, 'mechanical'>, mechanics: boolean) => mechanics || !a.mechanical;

/** The span drawn: the first loaded activity's start to now while one is open, to the last one's end once all have ended. */
export function stripSpanOf(view: SessionActivityView): { start: number; end: number; open: boolean } {
  const now = ms(view.asOf);
  if (view.activities.length === 0) return { start: now - 60_000, end: now, open: true };
  const start = Math.min(...view.activities.map((a) => ms(a.startedAt)));
  const open = view.activities.some((a) => a.endedAt === undefined);
  const end = open ? Math.max(now, ...view.activities.map((a) => ms(a.endedAt ?? a.startedAt))) : Math.max(...view.activities.map((a) => ms(a.endedAt!)));
  return { start, end: Math.max(end, start + 1), open };
}

/** An act's marble, where it is one: what it was, by what it tells. */
export function tickKindOf(x: Act): TickKind | undefined {
  if (x.kind === 'crashed' || x.failure || x.lead.tone === 'bad') return 'failed';
  if (x.kind === 'asked_person') return 'held';
  if (x.kind === 'started') return 'spawn';
  if (x.kind === 'replied') return 'reply';
  if (x.kind === 'called' || x.kind === 'asked' || (x.tool !== undefined && x.kind !== 'said')) return 'tool';
  return undefined;
}

/** Was this call held for a person: an asked_person act of the activity, or a need, names it. */
const heldForPerson = (a: Activity, callId?: string, tool?: string) =>
  a.acts.some((x) => x.kind === 'asked_person' && ((callId !== undefined && x.callId === callId) || (callId === undefined && tool !== undefined && x.tool === tool)))
  || (a.needs !== undefined && a.needs.callId === callId);

/** When an activity began to hold a call for a person: its need's since, else its last act that asked one. */
function holdOf(a: Activity): number | undefined {
  if (a.needs?.since) return ms(a.needs.since);
  const x = [...a.acts].reverse().find((y) => y.needs !== undefined || y.kind === 'asked_person');
  return x ? ms(x.at) : undefined;
}

/** An activity's waits on a person: an open turn from its hold, between two turns where the second woke to a person's answer, and after the last while it waits for a person. */
export function waitsOf(a: Activity, view: SessionActivityView): StripWait[] {
  const until = a.endedAt ? ms(a.endedAt) : ms(view.asOf);
  const key = activityKey(a.id);
  const words = `${a.name}'s activity ${a.n}`;
  const turns = [...a.turns].sort((x, y) => ms(x.startedAt) - ms(y.startedAt));
  const out: StripWait[] = [];
  const person = a.outcome === 'waiting_on_person';
  // an open turn holding a call for a person is holding, not working: waiting from the hold
  const heldAt = person ? holdOf(a) : undefined;
  turns.forEach((t, i) => {
    const from = ms(t.startedAt);
    const to = t.endedAt ? ms(t.endedAt) : i === turns.length - 1 ? until : ms(turns[i + 1]!.startedAt);
    if (!t.endedAt && i === turns.length - 1 && heldAt !== undefined && heldAt >= from && heldAt < to) {
      out.push({ from: heldAt, to, key, label: `${words}, waiting for a person` });
      return;
    }
    const n = turns[i + 1];
    if (n && t.endedAt && ms(n.startedAt) > to && n.woke?.kind === 'answer' && heldForPerson(a, n.woke.callId, n.woke.tool)) {
      out.push({ from: to, to: ms(n.startedAt), key, label: `${words}, before turn ${n.epoch}` });
    }
  });
  const last = turns[turns.length - 1];
  const lastEnd = last?.endedAt ? ms(last.endedAt) : undefined;
  if (person && lastEnd !== undefined && until > lastEnd) out.push({ from: lastEnd, to: until, key, label: `${words}, ${OUTCOME[a.outcome].word.toLowerCase()}` });
  return out;
}

/** An activity's ticks: its shown acts that are instants worth a marble. */
export function ticksOf(a: Activity, mechanics: boolean): StripTick[] {
  const out: StripTick[] = [];
  a.acts.forEach((x) => {
    if (!shownAct(x, mechanics)) return;
    const kind = tickKindOf(x);
    if (!kind) return;
    out.push({ at: ms(x.at), kind, key: actKey(a.id, x.key), label: `${a.name}'s activity ${a.n}, ${x.lead.verb.toLowerCase()}${x.tool ? ` ${x.tool}` : ''}` });
  });
  return out;
}

/** The marble strip's lanes: an actor with a shown activity a lane, in the view's tree order; its activities' waits, its acts' ticks. */
export function stripLanesOf(view: SessionActivityView, mechanics: boolean): StripLane[] {
  const shown = view.activities.filter((a) => shownActivity(a, mechanics));
  const byActor = new Map<string, Activity[]>();
  for (const a of shown) byActor.set(a.actor, [...(byActor.get(a.actor) ?? []), a]);
  // an actor started inside the span lives from the act that started it
  const bornAt = new Map<string, number>();
  for (const a of view.activities) for (const x of a.acts) {
    if (x.kind !== 'started' || !x.activity) continue;
    const child = view.activities.find((c) => c.id === x.activity);
    if (child && !bornAt.has(child.actor)) bornAt.set(child.actor, ms(x.at));
  }
  return view.actors.filter((x) => !x.inline && byActor.has(x.id)).map((x): StripLane => {
    const mine = [...byActor.get(x.id)!].sort((p, q) => ms(p.startedAt) - ms(q.startedAt));
    // the view says it closed: its closed act, however near the span's end
    const closed = mine.flatMap((a) => a.acts).filter((y) => y.kind === 'closed').map((y) => ms(y.at));
    const from = bornAt.get(x.id);
    return {
      name: x.name, colourIndex: laneOf(view, x.id),
      waits: mine.flatMap((a) => waitsOf(a, view)),
      ticks: mine.flatMap((a) => ticksOf(a, mechanics)),
      ...(from !== undefined ? { from } : {}),
      ...(closed.length > 0 ? { closedAt: Math.max(...closed) } : {}),
    };
  });
}

/* The statistics band: each actor's figures over the activities shown, one line an actor. */

export interface ActorFigures {
  actor: string;
  name: string;
  lane: Lane;
  activities: number;
  /** ms inside its turns (a running turn to the view's now); the waits inside an activity are not busy. */
  busyMs: number;
  /** Its activities' steps. */
  steps: number;
  /** Its acts by ACTION_COUNT (bookkeeping never counted): model calls, tool calls, and actions (what it did that is neither). */
  modelCalls: number;
  toolCalls: number;
  actions: number;
  /** micro-dollars */
  cost: number;
}

export type FigureTotals = Omit<ActorFigures, 'actor' | 'name' | 'lane'>;

/** Under this much busy time a rate per minute is an extrapolation of a few steps: the band draws a dash. */
export const RATE_FLOOR_MS = 10_000;

/** Steps a minute while busy, one decimal; undefined where the busy time is too short to give a meaningful rate. */
export function perMinute(steps: number, busyMs: number): string | undefined {
  if (busyMs < RATE_FLOOR_MS) return undefined;
  return (steps / (busyMs / 60_000)).toFixed(1);
}

const COUNT_FIELD = { model: 'modelCalls', tool: 'toolCalls', action: 'actions' } as const;

/** Which of the band's three counts an act adds to, by its action (ACTION_COUNT); none for bookkeeping or what is not counted. */
export function actCountOf(x: Act): 'modelCalls' | 'toolCalls' | 'actions' | undefined {
  if (x.mechanical || x.lead.mechanical) return undefined;
  const c = ACTION_COUNT[actionOf(x)];
  return c ? COUNT_FIELD[c] : undefined;
}

/** An activity's time inside its turns. */
export function busyOf(a: Activity, asOf: string): number {
  const now = ms(asOf);
  return a.turns.reduce((n, t) => n + Math.max(0, (t.endedAt ? ms(t.endedAt) : a.endedAt ? ms(a.endedAt) : now) - ms(t.startedAt)), 0);
}

/**
 * Each actor's figures (an actor with activities of its own; a workspace has
 * none) over the loaded activities the mechanics show, and their sum. Over the loaded pages only: while older
 * pages remain unread the figures are of what is loaded, and the band says so.
 */
export function figuresOf(view: SessionActivityView, mechanics: boolean): { actors: ActorFigures[]; total: FigureTotals } {
  const shown = view.activities.filter((a) => shownActivity(a, mechanics));
  const actors = view.actors.filter((x) => !x.inline).map((x): ActorFigures => {
    const mine = shown.filter((a) => a.actor === x.id);
    const counts = { modelCalls: 0, toolCalls: 0, actions: 0 };
    for (const a of mine) for (const y of a.acts) { const c = actCountOf(y); if (c) counts[c] += 1; }
    return {
      actor: x.id, name: x.name, lane: laneOf(view, x.id),
      activities: mine.length,
      busyMs: mine.reduce((n, a) => n + busyOf(a, view.asOf), 0),
      steps: mine.reduce((n, a) => n + a.steps, 0),
      ...counts,
      cost: mine.reduce((n, a) => n + a.cost, 0),
    };
  });
  const total = actors.reduce((t, f) => ({
    activities: t.activities + f.activities, busyMs: t.busyMs + f.busyMs, steps: t.steps + f.steps,
    modelCalls: t.modelCalls + f.modelCalls, toolCalls: t.toolCalls + f.toolCalls, actions: t.actions + f.actions, cost: t.cost + f.cost,
  }), { activities: 0, busyMs: 0, steps: 0, modelCalls: 0, toolCalls: 0, actions: 0, cost: 0 });
  return { actors, total };
}

/* The table's rows, in the order they are read. */

export type TableRow =
  | { k: 'head'; a: Activity; depth: number }
  | { k: 'act'; a: Activity; x: Act; depth: number }
  /** A held call's callout, under its act (or under the header when no act carries it). */
  | { k: 'need'; a: Activity; need: ActivityNeed; depth: number }
  | { k: 'follows' | 'failure' | 'expecting'; a: Activity; depth: number }
  | { k: 'quiet'; a: Activity; q: Activity['quiet'][number]; depth: number }
  /** A started act whose child's activity is not on the loaded pages. */
  | { k: 'missing'; a: Activity; x: Act; depth: number };

/**
 * One activity's rows: its header, what began it on a timer, why it failed, its
 * acts (each held call's callout under its act, a child's activity right after
 * the act that started it, a level deeper), its quiet runs, who it still waits
 * on. A mechanical activity is drawn with the mechanics shown, or when it is
 * the one marked.
 */
export function activityRows(a: Activity, opts: { mechanics: boolean; marked?: { activity: string; act?: string }; byId: Map<string, Activity>; depth?: number }): TableRow[] {
  const depth = opts.depth ?? 0;
  const rows: TableRow[] = [{ k: 'head', a, depth }];
  if (a.follows) rows.push({ k: 'follows', a, depth });
  if (a.failure) rows.push({ k: 'failure', a, depth });
  const carried = a.needs !== undefined && a.acts.some((x) => x.needs?.callId === a.needs!.callId);
  if (a.needs && !carried) rows.push({ k: 'need', a, need: a.needs, depth });
  const marked = opts.marked?.activity === a.id ? opts.marked.act : undefined;
  a.acts.forEach((x) => {
    if (!shownAct(x, opts.mechanics) && marked !== x.key) return;
    rows.push({ k: 'act', a, x, depth });
    if (x.needs) rows.push({ k: 'need', a, need: x.needs, depth });
    if (x.kind !== 'started' || !x.activity) return;
    const child = opts.byId.get(x.activity);
    if (!child) rows.push({ k: 'missing', a, x, depth });
    else if (x.activity !== a.id && (shownActivity(child, opts.mechanics) || child.id === opts.marked?.activity)) rows.push(...activityRows(child, { ...opts, depth: depth + 1 }));
  });
  for (const q of a.quiet) rows.push({ k: 'quiet', a, q, depth });
  if (a.expecting && a.expecting.length > 0) rows.push({ k: 'expecting', a, depth });
  return rows;
}

/** The whole table: each top activity (no loaded started act names it) the mechanics show, and its rows. */
export function tableRowsOf(view: SessionActivityView, opts: { mechanics: boolean; marked?: { activity: string; act?: string } }): TableRow[] {
  const tree = treeOf(view);
  return tree.top
    .filter((a) => shownActivity(a, opts.mechanics) || a.id === opts.marked?.activity)
    .flatMap((a) => activityRows(a, { ...opts, byId: tree.byId }));
}
