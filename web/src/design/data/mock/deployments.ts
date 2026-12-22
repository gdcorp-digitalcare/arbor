// The mock source for an app's Deployments view (data/deploymentsViews.ts):
// support on the local environment at the session fixture's moment. Three
// ingresses, the sheet's: `latest` (the system's, public, following the label
// latest → r2), `canary` (private, fixed on r2, staff trying a revision before
// latest moves) and `partners` (A2A, fixed on r1, for the carrier's agent). The
// draft's pending move (canary to r3, the revision the draft publishes as) is
// the Revisions mock's (mock/revisions.ts). Their moves are the app mock's recent deployments
// (mock/app.ts), their traffic is counted from the Sessions mock's rows
// (mock/sessions.ts), so the three pages agree and tick together; latest's
// outbound target is the one the environment mock's attention names
// (mock/env.ts: support's webhook, dead-lettering). Two schedules fire through
// latest: a daily digest that goes through, and a stale-session check failing
// tick after tick (the environment mock's failing schedule is another app's,
// so this one is the mock's own).
//
// Everything here beyond those three mocks is the mock's own: MOCK_ONLY holds it.
import { SESSION } from '../../story/pages/session-fixture';
import { appOverview, appOverviewView } from './app';
import { appSessions, appSessionsView } from './sessions';
import { envAttentionView } from './env';
import { revisionsView } from './revisions';
import type { AppOverviewView } from '../appViews';
import { SESSIONS_STATES, type SessionsRow, type SessionsView } from '../sessionsViews';
import type {
  DeploymentIngress, DeploymentsView, IngressKind, IngressMove, IngressRoute, IngressSchedule, IngressTargetKind, RoleAdmits,
} from '../deploymentsViews';
import type { ActorKind } from '../../KindMark';

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const iso = (d: Date | number) => new Date(d).toISOString();
const ago = (ms: number) => iso(SESSION.now.getTime() - ms);

/** The releases the two revisions pin (the app mock's). */
const RELEASE: Record<string, string> = { r1: '0.1.0-dev.0', r2: SESSION.code };

type Entrance = { root: string; kind: ActorKind; instanced?: boolean; roles: string[] };
type Schedule = { name: string; root: string; spec: IngressSchedule['spec']; periodMs: number; phaseMs: number; failingSinceAgo?: number; error?: string; paused?: boolean };

const MOCK_ONLY = {
  /** The node's public origin (--public-url). */
  origin: 'https://arbor.example',
  /** The role map (`role.<role>`): who each role admits. */
  roles: [
    { role: 'customer', admits: [{ audience: 'customer' }] },
    { role: 'employee', admits: [{ audience: 'employee' }] },
    { role: 'carrier', admits: [{ audience: 'partner', attrs: { org: 'carrier' } }] },
  ] as RoleAdmits[],
  ingresses: [
    {
      name: 'latest', system: true, kind: 'http' as IngressKind, public: true,
      note: 'The public web chat, on the newest revision.',
      target: { kind: 'label' as IngressTargetKind, via: 'latest', revision: 'r2' },
      entrances: { all: true, roots: [
        { root: 'front', kind: 'agent', instanced: true, roles: ['customer', 'employee'] },
        { root: 'archivist', kind: 'relay', roles: [] },
      ] as Entrance[] },
      outbound: { host: 'hooks.example.com' },
      // the label latest: made with r1, moved to r2 by the publish
      log: [
        { at: 3 * DAY + 2 * HOUR, by: 'richard', before: 'r1', after: 'r2', note: 'the label latest moved: publish r2' },
        { at: 12 * DAY + 5 * HOUR, by: 'local', after: 'r1', note: 'made with the first revision, following latest' },
      ],
    },
    {
      name: 'canary', system: false, kind: 'http' as IngressKind, public: false,
      note: 'Staff only, for trying a revision before latest moves.',
      target: { kind: 'revision' as IngressTargetKind, revision: 'r2' },
      entrances: { all: false, roots: [{ root: 'front', kind: 'agent', instanced: true, roles: ['customer', 'employee'] }] as Entrance[] },
      log: [
        { at: 4 * DAY + 6 * HOUR, by: 'richard', before: 'r1', after: 'r2', note: 'try the refund approval on staff first' },
        { at: 10 * DAY + 3 * HOUR, by: 'richard', after: 'r1' },
      ],
    },
    {
      name: 'partners', system: false, kind: 'a2a' as IngressKind, public: true,
      note: "A2A, for the carrier's agent to report a delay.",
      target: { kind: 'revision' as IngressTargetKind, revision: 'r1' },
      entrances: { all: false, roots: [{ root: 'front', kind: 'agent', instanced: true, roles: ['carrier'] }] as Entrance[] },
      log: [{ at: 9 * DAY, by: 'local', after: 'r1', note: "the carrier's agent, on A2A" }],
    },
  ],
  /** The schedules armed through latest, in UTC: the digest at 06:00, the check every 15 minutes (failing since 50 minutes before the fixture's moment). */
  schedules: [
    { name: 'daily-digest', root: 'archivist', spec: { cron: '0 6 * * *' }, periodMs: DAY, phaseMs: 6 * HOUR },
    { name: 'stale-check', root: 'front', spec: { every: '15m' }, periodMs: 15 * MINUTE, phaseMs: 0, failingSinceAgo: 50 * MINUTE, error: 'unavailable.model: the provider timed out' },
  ] as Schedule[],
};

/** The tick at or before `t` of a schedule that ticks every `period` from `phase` (UTC ms). */
export const tickAtOrBefore = (t: number, period: number, phase: number) => Math.floor((t - phase) / period) * period + phase;

/** A schedule's run at `now`: its next tick, its last firing and how many in a row have failed. Pure. */
export function scheduleAt(s: Schedule, now: number, start: number = SESSION.now.getTime()): IngressSchedule {
  const last = tickAtOrBefore(now, s.periodMs, s.phaseMs);
  const failingFrom = s.failingSinceAgo !== undefined ? start - s.failingSinceAgo : undefined;
  // every tick after the streak began has failed: count them
  const failing = failingFrom !== undefined && last > failingFrom
    ? Math.round((last - tickAtOrBefore(failingFrom, s.periodMs, s.phaseMs)) / s.periodMs)
    : 0;
  return {
    name: s.name, spec: s.spec, root: s.root, paused: s.paused ?? false,
    ...(s.paused ? {} : { next: iso(last + s.periodMs) }),
    last: failing > 0 ? { at: iso(last), outcome: 'failed', ...(s.error ? { error: s.error } : {}) } : { at: iso(last), outcome: 'ok' },
    failing,
  };
}

/** The operator's midnight on the day `at` falls in (local time, as the Overview's hours). */
const midnightOf = (at: number) => { const d = new Date(at); d.setHours(0, 0, 0, 0); return d.getTime(); };

/** The draft's move for an ingress, on its card; none when the draft does not touch it. */
function pendingOf(ingress: string, draft: ReturnType<typeof revisionsView>['draft']): Pick<DeploymentIngress, 'pending'> {
  const move = draft?.ingressMoves.find((m) => m.ingress === ingress);
  return move && draft ? { pending: { to: move.to, stagedBy: draft.stagedBy, stagedAt: draft.stagedAt } } : {};
}

/** Webhook dead letters for support's outbound target, as the environment's attention reports them. */
function deadLetters(): { target: string; count: number; since?: string } {
  const item = envAttentionView().items.find((i) => i.kind === 'webhook' && i.app === 'support');
  if (!item) return { target: 'billing-hook', count: 0 };
  return { target: /to (\S+)$/.exec(item.what)?.[1] ?? 'billing-hook', count: item.count ?? 0, since: item.since };
}

/**
 * The view for the app view's moment and every session row the app has: the
 * ingresses with their traffic counted from the rows, their schedules at that
 * moment. Pure.
 */
export function composeDeployments(app: AppOverviewView, rows: readonly SessionsRow[], start: number = SESSION.now.getTime()): DeploymentsView {
  const now = Date.parse(app.asOf);
  const today = midnightOf(now);
  const live = rows.filter((r) => r.kind === 'live');
  const open = live.filter((r) => r.state !== 'closed' && r.state !== 'archived');
  // the sessions that step: their share of the app's steps per second is their ingress's
  const stepping = open.filter((r) => r.state === 'running' || r.state === 'waiting');
  const hook = deadLetters();
  // the draft's ingress moves are the Revisions mock's, so this card and the draft's list say the same
  const draft = revisionsView(app.head.name).draft;

  const ingresses = MOCK_ONLY.ingresses.map((m): DeploymentIngress => {
    const mine = open.filter((r) => r.ingress === m.name);
    const steps = stepping.length > 0 ? (app.steps.perSecond * stepping.filter((r) => r.ingress === m.name).length) / stepping.length : 0;
    const route: IngressRoute = { ...(m.target.via ? { via: m.target.via } : {}), revision: m.target.revision, release: RELEASE[m.target.revision]! };
    const log: IngressMove[] = m.log.map((e, i) => ({
      seq: m.log.length - i, at: ago(e.at), by: e.by, ...('before' in e && e.before ? { before: e.before } : {}), after: e.after, ...(e.note ? { note: e.note } : {}),
    }));
    const first = log[log.length - 1]!;
    const newest = log[0]!;
    return {
      name: m.name, note: m.note, kind: m.kind, public: m.public, system: m.system,
      target: { kind: m.target.kind, routes: [route] },
      entrances: { all: m.entrances.all, roots: m.entrances.roots.map((e) => ({ ...e, roles: e.roles.map((role) => ({ role, admits: (MOCK_ONLY.roles.find((r) => r.role === role)?.admits ?? []).map((a) => ({ ...a })) })) })) },
      ...('outbound' in m && m.outbound ? { outbound: { target: hook.target, host: m.outbound.host, deadLetters: hook.count, ...(hook.since ? { since: hook.since } : {}) } } : {}),
      traffic: {
        open: mine.length,
        openedToday: live.filter((r) => r.ingress === m.name && Date.parse(r.opened) >= today).length,
        stepsPerSecond: Math.round(steps * 10) / 10,
      },
      created: { at: first.at, by: first.by },
      ...(newest.before ? { moved: { at: newest.at, by: newest.by, from: newest.before, to: newest.after } } : {}),
      log,
      ...pendingOf(m.name, draft),
      schedules: m.name === 'latest' ? MOCK_ONLY.schedules.map((s) => scheduleAt(s, now, start)) : [],
    };
  });

  return {
    asOf: app.asOf,
    head: {
      name: app.head.name, environment: app.head.environment, state: app.head.state,
      live: { ingress: app.head.live!.ingress, revision: app.head.live!.revision },
      revisions: app.head.revisions,
    },
    window: '24h',
    ingresses,
    roles: MOCK_ONLY.roles.map((r) => ({ role: r.role, admits: r.admits.map((a) => ({ ...a })) })),
    origin: MOCK_ONLY.origin,
  };
}

/** Every state, so a read of the Sessions mock gives every row (the archived among them). */
const EVERY = { states: [...SESSIONS_STATES], limit: 10_000 };

/** The loader: the app mock and the Sessions mock stepped on to now (shared with their pages), the view composed over them. */
export async function appDeployments(name: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<DeploymentsView> {
  const sessions: SessionsView = await appSessions(name, EVERY, now, rnd);
  const app = await appOverview(name, now, rnd);
  return composeDeployments(app, sessions.rows);
}

/** The view at the fixture's moment, before anything ticks (tests and the story). */
export function appDeploymentsView(name: string = 'support'): DeploymentsView {
  return composeDeployments(appOverviewView(name), appSessionsView(name, EVERY).rows);
}
