// A session's Activity, both sources side by side, for useView: the newest
// page of view/activity (what the page re-reads on its interval), an older one
// by the cursor the page after it gave, one actor's when the page filters.
import { sessionActivity as apiActivity } from './api/activity';
import { activityPage } from './mock/activity';
import type { Loaders } from './useView';
import type { Followed } from './follow';
import { atLeastOf, reached } from './atLeast';
import type { ActivityQuery } from './api/activity';

/** A read of the node's that asks for the viewer's own write (`at_least`, while one is owed) and says what it reached. */
async function owed(app: string, id: string, q: ActivityQuery): Promise<SessionActivityView> {
  const atLeast = atLeastOf(app, id);
  const v = await apiActivity(app, id, { ...q, ...(atLeast !== undefined ? { atLeast } : {}) });
  reached(app, id, v.newer?.after);
  return v;
}
import type { Activity, ActivityCursor, SessionActivityView } from './activityViews';

export const activityLoaders = (app: string, id: string, actor?: string): Loaders<SessionActivityView> => ({
  mock: () => activityPage(id, actor ? { actor } : {}),
  api: () => owed(app, id, actor ? { actor } : {}),
});

export const activityPageLoaders = (app: string, id: string, before: ActivityCursor, actor?: string): Loaders<SessionActivityView> => ({
  mock: () => activityPage(id, { before, ...(actor ? { actor } : {}) }),
  api: () => apiActivity(app, id, { before, ...(actor ? { actor } : {}) }),
});

/**
 * The pages read so far as one view: the newest page's head, people and
 * actors; every activity once, by its id (an id never moves), the newest
 * read's where two pages hold it, oldest first (by the time it started, the
 * order the node pages in; a tie keeps the order read); the cursor of the
 * oldest page read, none once it holds the first activity.
 *
 * `seen` holds the activities of every earlier read, so a newest page that
 * moved on leaves no gap behind it and a refresh drops no page the reader
 * loaded; a row is replaced in place by a later read's. The Ledger's
 * mergePages does the same by step.
 * The view can now be read forward from a position, and a followed session
 * takes its new activities that way; this merge is still what joins the pages
 * the reader loaded backwards and the poll's reads, on the sources and the
 * sessions that do not follow.
 */
export function mergeActivityPages(newest: SessionActivityView, older: readonly SessionActivityView[], seen: Map<string, Activity> = new Map()): SessionActivityView {
  // older pages are read in order, each before the last: the oldest first
  for (const p of [...older].reverse()) for (const a of p.activities) seen.set(a.id, a);
  for (const a of newest.activities) seen.set(a.id, a);
  const activities = [...seen.values()].sort((a, b) => (a.startedAt < b.startedAt ? -1 : a.startedAt > b.startedAt ? 1 : 0));
  const people = [...newest.people];
  for (const p of older.flatMap((o) => o.people)) if (!people.some((x) => x.id === p.id)) people.push(p);
  const last = older.length > 0 ? older[older.length - 1]! : newest;
  const { older: _o, ...head } = newest;
  return { ...head, people, activities, ...(last.older ? { older: last.older } : {}) };
}

const same = (a: unknown, b: unknown) => a === b || JSON.stringify(a) === JSON.stringify(b);

/**
 * A forward read (`?after=`) applied to the view it was read from: each
 * activity it sends swapped for the one the view holds by `id` (whole: its
 * acts are the read's, matched by `key`, and an act the read no longer has is
 * gone; one that did not change keeps the object it was), a new one appended,
 * then all sorted stably by `started_at` (an activity's start can move); `as_of`,
 * the head, labels, people, actors, `total` and `newer` the read's; `older` the
 * view's. The view itself when nothing it holds changed (a read whose cursor
 * did not move).
 */
export function applyActivityForward(held: SessionActivityView, page: SessionActivityView): SessionActivityView {
  const activities = [...held.activities];
  const at = new Map(activities.map((a, i) => [a.id, i]));
  for (const a of page.activities) {
    const i = at.get(a.id);
    if (i === undefined) { at.set(a.id, activities.length); activities.push(a); }
    else if (!same(activities[i], a)) activities[i] = a;
  }
  // Array.prototype.sort is stable: equal starts keep the order served
  activities.sort((a, b) => (a.startedAt < b.startedAt ? -1 : a.startedAt > b.startedAt ? 1 : 0));
  const { older: _o, newer, ...head } = page;
  const next: SessionActivityView = {
    ...head, activities,
    ...(held.older ? { older: held.older } : {}),
    ...(newer ? { newer } : held.newer ? { newer: held.newer } : {}),
  };
  return same(next, held) ? held : next;
}

/** The session ended (closed, archived): its view follows nothing. */
export const activityEnded = (v: SessionActivityView) => v.head.state === 'closed' || v.head.state === 'archived';

/**
 * How the Activity's newest page follows the session on the node
 * (data/follow.ts): read forward from its `newer`, one actor's when filtered,
 * spaced by the path that served it.
 */
export const activityFollow = (app: string, id: string, actor?: string): Followed<SessionActivityView> => ({
  cursor: (v) => v.newer,
  read: (c) => owed(app, id, { after: c.after, ...(c.state !== undefined ? { state: c.state } : {}), ...(actor ? { actor } : {}) }),
  apply: applyActivityForward,
  ended: activityEnded,
  served: (v) => v.served,
});
