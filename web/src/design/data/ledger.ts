// A session's ledger views, both sources side by side, for useView: the
// timeline (view/ledger) a page at a time from now backwards, a step's commit,
// a model call's exchange and the turn's trace with the step's span named.
//
// The API source reads view/ledger (its rows carry their content in short
// since K1: api/ledger.ts) and a step's commit
// from view/ledger/{step}, handed the timeline's row for the other actors'
// names; a model call's request and response from
// /v1/apps/{app}/sessions/{id}/exchanges/{ref}. The turn's trace refuses with the
// envelope the node would send: view/ledger/{step}/trace is not served
// (docs/console-handoff.md "Console views, the fix pass", Still missing).
import { viewNotBuilt } from './errors';
import { ledgerStep as apiStep, modelExchange as apiExchange, sessionLedger as apiLedger } from './api/ledger';
import { ledgerExchange, ledgerPage, ledgerPageStep, ledgerPageTrace } from './mock/ledger';
import type { Loaders } from './useView';
import type { Followed } from './follow';
import { atLeastOf, reached } from './atLeast';
import type {
  GradeWindowRead, LedgerActor, LedgerRead, LedgerStepDetailRead, LedgerStepRead, LedgerTurnSummary, ModelExchange, SessionLedgerRead, StepTrace,
} from './ledgerViews';

/** A read of the node's that asks for the viewer's own write (`at_least`, while one is owed) and says what it reached. */
async function owed(app: string, id: string, read: LedgerRead): Promise<SessionLedgerRead> {
  const atLeast = atLeastOf(app, id);
  const v = await apiLedger(app, id, { ...read, ...(atLeast !== undefined ? { atLeast } : {}) });
  reached(app, id, v.newer?.after);
  return v;
}

/** The newest page: what the page re-reads on its interval, or reads forward from. */
export const ledgerLoaders = (app: string, id: string): Loaders<SessionLedgerRead> => ({
  mock: () => ledgerPage(id),
  api: () => owed(app, id, {}),
});

/** Another page of the view: an older one by the cursor the page after it gave, the one that holds a step (`around`), or what is newer than a position (`after`). */
export const pageLoaders = (app: string, id: string, read: LedgerRead): Loaders<SessionLedgerRead> => ({
  mock: () => ledgerPage(id, read),
  api: () => apiLedger(app, id, read),
});

export const stepLoaders = (app: string, id: string, step: number, row?: LedgerStepRead): Loaders<LedgerStepDetailRead> => ({
  mock: () => ledgerPageStep(id, step),
  api: () => apiStep(app, id, step, row),
});

export const exchangeLoaders = (app: string, id: string, ref: string): Loaders<ModelExchange> => ({
  mock: () => ledgerExchange(id, ref),
  api: () => apiExchange(app, id, ref),
});

export const traceLoaders = (_app: string, id: string, step: number): Loaders<StepTrace> => ({
  mock: () => ledgerPageTrace(id, step),
  api: async () => { throw viewNotBuilt('trace'); },
});

/** The reads that make one view besides the newest page. */
export interface MoreReads {
  /** The page that holds a step the reader went to: from it the chain runs on, older by its `older` and later by `later`. */
  around?: SessionLedgerRead;
  /** The older pages read from the chain's base (the newest page, or `around`), the nearest first. */
  older?: readonly SessionLedgerRead[];
  /** The forward reads after `around`, in the order read. */
  later?: readonly SessionLedgerRead[];
}

/**
 * The pages read so far as one view: the newest page's head, count and
 * lanes; every row once, by its session step (a row sent again by a forward
 * read replaces the one held, by its position; one that did not change keeps
 * the object it was), the later read's where two reads hold it (`seen`, the
 * rows of every earlier read, so a newest page that moved on leaves no gap);
 * each lane from its spawn and to its close as whichever page held them; the
 * grade windows once each; the turns once each, the last read's. `older` is
 * the cursor of the oldest page read, none when it holds the first step.
 *
 * With an `around` page the newest page's rows are merged only once the
 * loaded steps reach them (the step before its first is held): until then
 * they would be drawn as the next steps after a gap. While they are not,
 * `newer` is where the forward read starts.
 */
export function mergePages(newest: SessionLedgerRead, more: MoreReads = {}, seen: Map<number, LedgerStepRead> = new Map()): SessionLedgerRead {
  const older = more.older ?? [];
  const later = more.later ?? [];
  const put = (r: LedgerStepRead) => {
    const held = seen.get(r.step);
    if (held === undefined || JSON.stringify(held) !== JSON.stringify(r)) seen.set(r.step, r);
  };
  for (const p of older) for (const r of p.rows) put(r);
  if (more.around) for (const r of more.around.rows) put(r);
  for (const p of later) for (const r of p.rows) put(r);
  const cursor = later.length > 0 ? later[later.length - 1]!.newer : more.around?.newer;
  const reach = Math.max(0, ...seen.keys());
  const first = newest.rows[0]?.step;
  // without an around page the newest is the base; with one, it joins when the steps loaded reach it
  const joined = !more.around || !cursor || first === undefined || first <= reach + 1;
  if (joined) for (const r of newest.rows) put(r);
  const rows = [...seen.values()].sort((a, b) => a.step - b.step);
  const pages = [newest, ...(more.around ? [more.around] : []), ...older, ...later];
  const actors = newest.actors.map((a): LedgerActor => {
    const all = pages.map((p) => p.actors.find((x) => x.name === a.name)).filter((x): x is LedgerActor => x !== undefined);
    const from = Math.max(...all.map((x) => x.from));
    const closed = all.map((x) => x.closedAt).filter((c): c is number => c !== undefined && c > 0);
    const closedAt = closed.length > 0 ? Math.max(...closed) : a.closedAt;
    const { closedAt: _c, ...rest } = a;
    return { ...rest, from, ...(closedAt !== undefined ? { closedAt } : {}) };
  });
  const grades: GradeWindowRead[] = [];
  for (const g of pages.flatMap((p) => p.grades)) {
    if (!grades.some((x) => x.eval === g.eval && x.actor === g.actor && x.from === g.from && x.to === g.to)) grades.push(g);
  }
  // the turns once each, by actor and epoch, the last read's; in the order they began
  const turnsBy = new Map<string, LedgerTurnSummary>();
  const ordered = [...[...older].reverse(), ...(more.around ? [more.around] : []), ...later, ...(joined ? [newest] : [])];
  for (const p of ordered) for (const t of p.turns ?? []) turnsBy.set(`${t.actor}:${t.epoch}`, t);
  const turns = [...turnsBy.values()].sort((a, b) => a.firstStep - b.firstStep);
  const last = older.length > 0 ? older[older.length - 1]! : (more.around ?? newest);
  const { older: _o, newer: _n, ...head } = newest;
  return {
    ...head, rows, actors, grades, ...(turns.length > 0 || newest.turns ? { turns } : {}),
    ...(last.older ? { older: last.older } : {}),
    ...(!joined && cursor ? { newer: cursor } : {}),
  };
}

const same = (a: unknown, b: unknown) => a === b || JSON.stringify(a) === JSON.stringify(b);

/** Two grade windows of one eval and actor that overlap or touch: a forward read's is cut to its own rows, so it joins the one held. */
const sameWindow = (a: GradeWindowRead, b: GradeWindowRead) => a.eval === b.eval && a.actor === b.actor && a.from <= b.to + 1 && b.from <= a.to + 1;

/**
 * A forward read (`?after=`) applied to the view it was read from: a row whose
 * position the view holds is replaced (and keeps the object it was when it
 * did not change, so an unchanged row sent again is no change), a new one
 * appended; `turns[]` replaced by turn (agent and epoch); a grade window
 * joined to the one it continues; the lanes the read names, each from its
 * spawn to its close as either knows them; the head, the count, `as_of` and
 * `newer` the read's; `older` the view's. The view itself when nothing it holds
 * changed (a read whose cursor did not move).
 */
export function applyLedgerForward(held: SessionLedgerRead, page: SessionLedgerRead): SessionLedgerRead {
  const byPos = new Map(held.rows.map((r) => [r.pos, r]));
  for (const r of page.rows) {
    const was = byPos.get(r.pos);
    if (!was || !same(was, r)) byPos.set(r.pos, r);
  }
  const rows = [...byPos.values()].sort((a, b) => a.step - b.step || a.pos - b.pos);
  const turnsBy = new Map((held.turns ?? []).map((t) => [`${t.agent}:${t.epoch}`, t]));
  for (const t of page.turns ?? []) {
    const k = `${t.agent}:${t.epoch}`;
    const was = turnsBy.get(k);
    if (!was || !same(was, t)) turnsBy.set(k, t);
  }
  const turns = [...turnsBy.values()].sort((a, b) => a.firstStep - b.firstStep);
  const grades = [...held.grades];
  for (const g of page.grades) {
    const i = grades.findIndex((x) => sameWindow(x, g));
    if (i < 0) grades.push(g);
    else grades[i] = { ...g, from: Math.min(grades[i]!.from, g.from), to: Math.max(grades[i]!.to, g.to) };
  }
  const actors = page.actors.map((a): LedgerActor => {
    const was = held.actors.find((x) => x.name === a.name);
    const closed = [a.closedAt, was?.closedAt].filter((c): c is number => c !== undefined && c > 0);
    const closedAt = closed.length > 0 ? Math.max(...closed) : (was?.closedAt ?? a.closedAt);
    const { closedAt: _c, ...rest } = a;
    return { ...rest, from: Math.max(a.from, was?.from ?? 0), ...(closedAt !== undefined ? { closedAt } : {}) };
  });
  for (const a of held.actors) if (!actors.some((x) => x.name === a.name)) actors.push(a);
  const { older: _o, newer: _n, ...head } = page;
  const next: SessionLedgerRead = {
    ...head, rows, actors, grades, ...(turns.length > 0 || held.turns || page.turns ? { turns } : {}),
    ...(held.older ? { older: held.older } : {}),
    ...(page.newer ? { newer: page.newer } : held.newer ? { newer: held.newer } : {}),
  };
  return same(next, held) ? held : next;
}

/** The session ended (closed, archived): its view follows nothing. */
export const ledgerEnded = (v: SessionLedgerRead) => v.head.state === 'closed' || v.head.state === 'archived';

/** How the Ledger's newest page follows the session on the node (data/follow.ts): read forward from its `newer`, spaced by the path that served it. */
export const ledgerFollow = (app: string, id: string): Followed<SessionLedgerRead> => ({
  cursor: (v) => v.newer,
  read: (c) => owed(app, id, { after: c.after, ...(c.state !== undefined ? { state: c.state } : {}) }),
  apply: applyLedgerForward,
  ended: ledgerEnded,
  served: (v) => v.served,
});
