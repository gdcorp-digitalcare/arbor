// The API source for an app's Deployments view: view/deployments, on the node
// (GET /v1/admin/apps/{app}/view/deployments?window=&tz=, docs/console-handoff.md
// "Console views, third pass" §5), an operator's route read through the
// operator's door (infra/api.ts), mapped to the page's shape (appWire.ts →
// deploymentsViews.ts).
//
// What the view does not carry is left absent, never invented: a split's
// observed share (no telemetry read of the ingress and revision facets is
// wired), an outbound
// target's name (the view gives its kind), the schedules not armed (no spec:
// the card lists the armed ones).
import { api } from '../../../infra/api';
import type { ActorKind } from '../../KindMark';
import type { DeploymentIngress, DeploymentsView, IngressMove, IngressSchedule, IngressTargetKind, RoleAdmits } from '../deploymentsViews';
import type { WireIngressTarget } from './wire';
import type { WireAdmit, WireAppDeployments, WireDeployIngress, WireDeployMove } from './appWire';
import { actorKind, environmentName, rev, targetWords } from './words';

/** The operator's midnight: the zone this browser is in. */
function zone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  } catch {
    return 'UTC';
  }
}

/** A target as a move names it: the revision `r2`, the label `latest`, a split `r2 50 · r3 50`. */
const moveWords = (t: WireIngressTarget | undefined): string =>
  !t ? '' : t.kind === 'label' ? (t.label || 'latest') : targetWords(t);

function moveOf(m: WireDeployMove): { at: string; by?: string; from?: string; to: string } {
  return { at: m.at, ...(m.by ? { by: m.by } : {}), ...(m.from ? { from: moveWords(m.from) } : {}), to: moveWords(m.to) };
}

/** A schedule's spec as the page reads it: `every 15m`, else a cron line. */
function specOf(spec: string): IngressSchedule['spec'] {
  const m = /^every\s+(.+)$/.exec(spec.trim());
  return m ? { every: m[1]! } : { cron: spec.trim() };
}

function schedulesOf(s: WireDeployIngress['schedules']): IngressSchedule[] {
  return s.filter((x) => x.armed && x.spec).map((x): IngressSchedule => ({
    name: x.name,
    spec: specOf(x.spec!),
    root: x.root ?? '',
    paused: x.paused,
    ...(x.next_at ? { next: x.next_at } : {}),
    // a skipped tick (a run still open under overlap skip) is not a failure: it went through without firing
    ...(x.last ? { last: { at: x.last.at, outcome: x.last.outcome === 'failed' ? 'failed' : 'ok', ...(x.last.error ? { error: x.last.error } : x.last.outcome === 'skipped' ? { error: 'skipped: the last run was still open' } : {}) } } : {}),
    failing: x.failing,
  }));
}

const targetKind = (k: string): IngressTargetKind => (k === 'revision' || k === 'split' ? k : 'label');

function ingressOf(i: WireDeployIngress): DeploymentIngress {
  const log: IngressMove[] = i.log.map((m): IngressMove => ({
    seq: m.seq,
    at: m.at,
    ...(m.by ? { by: m.by } : {}),
    ...(m.before ? { before: moveWords(m.before.target) } : {}),
    after: m.after ? moveWords(m.after.target) : 'removed',
  })).reverse();
  const p = i.pending;
  return {
    name: i.name,
    note: i.note ?? '',
    kind: i.kind === 'a2a' ? 'a2a' : 'http',
    public: i.public,
    system: i.system,
    target: {
      kind: targetKind(i.target.kind),
      routes: i.target.routes.map((r) => ({
        ...(r.via ? { via: r.via } : {}),
        revision: rev(r.revision),
        ...(r.release ? { release: r.release } : {}),
        // the wire's weight is a percentage, the page's a fraction
        ...(r.weight ? { weight: r.weight / 100 } : {}),
      })),
    },
    entrances: {
      all: i.entrances.all,
      roots: i.entrances.roots.map((e) => ({
        root: e.name, kind: actorKind(e.kind) as ActorKind, ...(e.instanced ? { instanced: true } : {}),
        ...(e.roles ? { roles: e.roles.map((r) => ({ role: r.role, admits: r.admits.map(admitOf) })) } : {}),
      })),
    },
    ...(i.outbound ? {
      outbound: {
        kind: i.outbound.kind,
        ...(i.outbound.host ? { host: i.outbound.host } : {}),
        deadLetters: i.outbound.dead_letters,
        ...(i.outbound.since ? { since: i.outbound.since } : {}),
        ...(i.outbound.last_error ? { lastError: i.outbound.last_error } : {}),
      },
    } : {}),
    traffic: { open: i.traffic.open, openedToday: i.traffic.opened_today, stepsPerSecond: i.traffic.steps_per_second },
    ...(i.created ? { created: { at: i.created.at, ...(i.created.by ? { by: i.created.by } : {}) } } : {}),
    // the log's first move made it: a move has a target before it
    ...(i.moved?.from ? { moved: moveOf(i.moved) } : {}),
    log,
    ...(p ? {
      pending: {
        ...(p.removed ? { removed: true } : p.to ? { to: moveWords(p.to) } : {}),
        ...(p.staged_by ? { stagedBy: p.staged_by } : {}),
        stagedAt: p.staged_at,
      },
    } : {}),
    schedules: schedulesOf(i.schedules),
  };
}

const admitOf = (a: WireAdmit): RoleAdmits['admits'][number] =>
  typeof a === 'string' ? { audience: a } : { ...(a.audience ? { audience: a.audience } : {}), ...(a.attrs ? { attrs: a.attrs } : {}) };

export function appDeploymentsOf(w: WireAppDeployments): DeploymentsView {
  const h = w.head;
  return {
    asOf: w.as_of,
    head: {
      name: h.name,
      environment: h.env ?? environmentName(),
      state: h.state,
      ...(h.live ? { live: { ingress: h.live.ingress, revision: rev(h.live.revision) } } : {}),
      revisions: h.revisions,
    },
    window: '24h',
    ingresses: w.ingresses.map(ingressOf),
    roles: w.roles.map((r) => ({ role: r.role, admits: r.admits.map(admitOf) })),
    ...(w.origin ? { origin: w.origin.replace(/\/+$/, '') } : {}),
  };
}

export async function appDeployments(name: string): Promise<DeploymentsView> {
  return appDeploymentsOf(await api<WireAppDeployments>(`/v1/admin/apps/${encodeURIComponent(name)}/view/deployments?window=24h&tz=${encodeURIComponent(zone())}`));
}
