// The API source for an app's Overview: view/overview, on the node now (GET
// /v1/admin/apps/{app}/view/overview, docs/console-handoff.md "Console views
// of 2026-11-09" item 4), an operator's route, read through the operator's
// door (infra/api.ts) with the stored token, and mapped to the page's shape
// (appWire.ts → appViews.ts), the capability sheet of what latest runs with it.
import { api } from '../../../infra/api';
import type { AppOverviewView } from '../appViews';
import type { WireAppOverviewS as WireAppOverview } from './appWire';
import { environmentName, handleOf, needInOf, rev, targetWords } from './words';

/** The operator's midnight: the zone this browser is in. */
function zone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  } catch {
    return 'UTC';
  }
}

export function appOverviewOf(w: WireAppOverview): AppOverviewView {
  const live = w.head.live;
  return {
    asOf: w.as_of,
    head: {
      name: w.head.name,
      environment: w.head.env ?? environmentName(),
      state: w.head.state,
      ...(live ? { live: { ingress: live.ingress, revision: rev(live.revision), release: live.release, publishedAt: live.published_at, ...(live.published_by ? { publishedBy: live.published_by } : {}) } } : {}),
      revisions: w.head.revisions,
      releases: w.head.releases,
      ...(w.head.since ? { since: w.head.since } : {}),
      ...(w.head.summary ? { summary: w.head.summary } : {}),
    },
    ...(w.sheet ? { sheet: {
      markdown: w.sheet.markdown, ...(w.sheet.release ? { release: w.sheet.release } : {}), ...(w.sheet.revision ? { revision: rev(w.sheet.revision) } : {}),
      ...(w.sheet.actors ? { actors: w.sheet.actors.map((a) => ({ name: a.name, kind: a.kind, place: a.place, ...(a.description ? { description: a.description } : {}) })) } : {}),
    } } : {}),
    ingresses: w.ingresses.map((i) => ({ name: i.name, kind: i.kind === 'a2a' ? 'a2a' : 'http', target: targetWords(i.target), public: i.public })),
    roots: w.roots,
    sessions: {
      count: w.sessions.count,
      openedToday: w.sessions.opened_today,
      rows: w.sessions.rows.map((r) => ({
        id: r.id,
        // its `name` label, by convention
        ...(handleOf(r.labels) ? { label: handleOf(r.labels)! } : {}),
        state: r.state,
        waiting: r.waiting,
        participants: r.participants,
        spent: r.spent_micros,
        // no row in the tail yet: its opening is its last activity
        lastActivity: r.last_activity_at ?? r.created_at,
      })),
    },
    needsMe: w.needs_me.map(needInOf),
    spendToday: { spent: w.spend_today.spent_micros, prior: w.spend_today.prior_micros, hourly: w.spend_today.hourly },
    turnsToday: { turns: w.turns_today.turns, failed: w.turns_today.failed },
    steps: { today: w.steps.today, perSecond: w.steps.per_second },
    deployments: w.deployments.map((d) => ({
      ingress: d.ingress ?? '',
      revision: d.revision ? rev(d.revision) : targetWords(d.target),
      ...(d.release ? { release: d.release } : {}),
      at: d.at,
      ...(d.by ? { by: d.by } : {}),
    })),
    ...(w.draft ? { draft: { changes: w.draft.changes, ...(w.draft.staged_by ? { stagedBy: w.draft.staged_by } : {}), stagedAt: w.draft.staged_at } } : {}),
  };
}

export async function appOverview(name: string): Promise<AppOverviewView> {
  return appOverviewOf(await api<WireAppOverview>(`/v1/admin/apps/${encodeURIComponent(name)}/view/overview?tz=${encodeURIComponent(zone())}`));
}
