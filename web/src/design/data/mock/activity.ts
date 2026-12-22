// The mock source for view/activity: the mock sessions' stories
// (activityStories.ts) over their ledgers, paged as the node pages them
// (newest last, `limit` activities before a cursor) and filtered to one actor
// by its name or id, mapped by the API source's own mapper so both sources
// give the same view.
import { activityBodyOf, type ActivityQuery } from '../api/activity';
import type { SessionActivityView } from '../activityViews';
import type { SessionLedgerView } from '../ledgerViews';
import { sessionOverview } from './session';
import { sessionLedger } from './ledger';
import { codingLedger, isCodingSession } from './ledgerCoding';
import { isTeamSession, teamLedger } from './ledgerTeam';
import { storyOf } from './activityStories';

/** How many activities a mock page holds: fewer than the support and team stories have, so *Load earlier activities* is used. */
export const MOCK_ACTIVITY_PAGE = 6;

/** A mock session's whole ledger, as the Ledger's mock reads it. */
export async function mockLedgerOf(id: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<SessionLedgerView> {
  if (isCodingSession(id)) return codingLedger(id, await sessionOverview(id, now, rnd));
  if (isTeamSession(id)) return teamLedger(id, await sessionOverview(id, now, rnd));
  return sessionLedger(id, now, rnd);
}

/** The activity view of a whole ledger, a page of it: the `size` activities before the cursor (none: the newest), of one actor when asked. */
export function activityViewOf(id: string, ledger: SessionLedgerView, q: ActivityQuery = {}, size: number = MOCK_ACTIVITY_PAGE): SessionActivityView {
  const body = storyOf(id, ledger);
  const all = q.actor ? body.activities.filter((a) => a.name === q.actor || a.actor === q.actor) : body.activities;
  const at = q.before ? all.findIndex((a) => a.id === q.before!.beforeActivity) : all.length;
  const upto = at < 0 ? 0 : at;
  const page = all.slice(Math.max(0, upto - size), upto);
  const next = upto - size > 0 && page[0] ? { before_activity: page[0].id } : undefined;
  return {
    asOf: ledger.asOf, head: ledger.head, labels: ledger.labels,
    ...activityBodyOf({
      people: body.people, actors: body.actors, activities: page, ...(next ? { next } : {}),
      total: { activities: all.length, mechanical: all.filter((a) => a.mechanical).length },
    }),
  };
}

export async function activityPage(id: string, q: ActivityQuery = {}, now: number = Date.now(), rnd: () => number = Math.random): Promise<SessionActivityView> {
  return activityViewOf(id, await mockLedgerOf(id, now, rnd), q);
}
