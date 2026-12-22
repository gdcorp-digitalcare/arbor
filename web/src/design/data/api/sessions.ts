// The API source for an app's Sessions view: view/sessions, on the node (GET
// /v1/admin/apps/{app}/view/sessions, docs/console-handoff.md "Console views,
// third pass" §3), an operator's route read through the operator's door
// (infra/api.ts), the page's query written as the view's parameters, and the
// body mapped to the page's shape (appWire.ts → sessionsViews.ts).
//
// What the view does not carry is left absent or empty, never invented: a
// session has no name of its own (label is empty, the page names it by its
// id); an unpartitioned session has no partition; a replay's origin names its
// fork point as a step of its origin (`forked_from.step`, absent on an
// archived fork); the participants are the three who joined last (`newest`),
// not the three active last.
import { api } from '../../../infra/api';
import type { AppNeedsMeItem } from '../appViews';
import type { SessionsQuery, SessionsRow, SessionsView } from '../sessionsViews';
import type { WireAppSessions, WireAppSessionsRow } from './appWire';
import { environmentName, handleOf, needOf, rev } from './words';

/** The query as the view's parameters, in its order; nothing for what the query leaves at its default. */
export function sessionsParams(q: SessionsQuery): string {
  const p = new URLSearchParams();
  if (q.states?.length) p.set('state', q.states.join(','));
  if (q.needsMe) p.set('needs_me', 'true');
  if (q.replays) p.set('replays', 'true');
  if (q.ingress) p.set('ingress', q.ingress);
  // the page writes a revision rN, the view reads its number
  if (q.revision) p.set('revision', q.revision.replace(/^r/, ''));
  if (q.partition) p.set('partition', q.partition);
  if (q.outcome) p.set('outcome', q.outcome);
  if (q.openedWithin) p.set('opened_within', q.openedWithin);
  if (q.text) p.set('text', q.text);
  if (q.id) p.set('id', q.id);
  if (q.limit !== undefined) p.set('limit', String(q.limit));
  if (q.after) p.set('after', q.after);
  return p.toString();
}

function rowOf(r: WireAppSessionsRow): SessionsRow {
  // a session's name is its `name` label, by convention; none: the page shows the id
  const name = handleOf(r.labels);
  const session = { id: r.id, ...(name ? { label: name } : {}) };
  return {
    id: r.id,
    label: name ?? '',
    ...(r.external_id ? { externalId: r.external_id } : {}),
    state: r.state,
    kind: r.kind === 'replay' ? 'replay' : 'live',
    ...(r.kind === 'replay' && r.forked_from ? { replayOf: { session: r.forked_from.session, ...(r.forked_from.step !== undefined ? { step: r.forked_from.step } : {}) } } : {}),
    // an archived row's outcome is in its archive file: the view carries none
    outcome: r.outcome ? { status: r.outcome.status, reason: r.outcome.end_reason, ...(r.outcome.summary ? { summary: r.outcome.summary } : {}) } : null,
    needsMe: r.needs_me.map((n): AppNeedsMeItem => ({ ...needOf(n), session })),
    participants: { count: r.participants.count, first: r.participants.newest },
    partition: r.partition ?? '',
    ingress: r.ingress ?? '',
    root: r.root ?? '',
    revision: rev(r.revision),
    release: r.release,
    placement: r.placement,
    spent: r.spent_micros,
    ...(r.budget_micros ? { cap: r.budget_micros } : {}),
    steps: r.steps,
    opened: r.created_at,
    // no row in the tail yet: its opening is its last activity
    lastActivity: r.last_activity_at ?? r.created_at,
    ...(r.closed_at ? { closedAt: r.closed_at } : {}),
    ...(r.archived_at ? { archivedAt: r.archived_at } : {}),
  };
}

export function appSessionsOf(w: WireAppSessions): SessionsView {
  const h = w.head;
  return {
    asOf: w.as_of,
    head: {
      name: h.name,
      environment: h.env ?? environmentName(),
      state: h.state,
      ...(h.live ? { live: { ingress: h.live.ingress, revision: rev(h.live.revision) } } : {}),
      retention: {
        ...(h.retention.archive_after_days !== undefined ? { archiveAfterDays: h.retention.archive_after_days } : {}),
        ...(h.retention.purge_after_days !== undefined ? { purgeAfterDays: h.retention.purge_after_days } : {}),
      },
      ...(h.since ? { since: h.since } : {}),
    },
    counts: {
      running: w.counts.running, idle: w.counts.idle, waiting: w.counts.waiting, parked: w.counts.parked,
      closed: w.counts.closed, archived: w.counts.archived, needsMe: w.counts.needs_me,
    },
    facets: { ingresses: w.facets.ingresses, revisions: w.facets.revisions.map((n) => rev(n)), partitions: w.facets.partitions },
    placements: w.placements,
    total: w.total,
    rows: w.rows.map(rowOf),
    ...(w.next?.after ? { next: w.next.after } : {}),
    ...(w.opened ? {
      opened: {
        from: w.opened.from, to: w.opened.to, stepSeconds: w.opened.step_seconds,
        buckets: w.opened.buckets.map((b) => ({
          at: b.at,
          counts: { running: b.counts.running, idle: b.counts.idle, waiting: b.counts.waiting, parked: b.counts.parked, closed: b.counts.closed, archived: b.counts.archived },
        })),
        older: w.opened.older,
        ...(w.opened.complete_from ? { completeFrom: w.opened.complete_from } : {}),
      },
    } : {}),
  };
}

export async function appSessions(name: string, query: SessionsQuery = {}): Promise<SessionsView> {
  return appSessionsOf(await api<WireAppSessions>(`/v1/admin/apps/${encodeURIComponent(name)}/view/sessions?${sessionsParams(query)}`));
}
