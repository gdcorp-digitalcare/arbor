// The API source for the environment's views. views/home, views/attention,
// views/apps and views/nodes are on the node (GET /v1/admin/views/home,
// …/attention, …/apps, …/nodes: operators' routes, read through the
// operator's door, infra/api.ts, with the token both consoles store); each
// is mapped here to the page's shape (wire.ts, envWire.ts → envViews.ts).
// views/nodes carries each node's stream backlog and follows too (its
// reflection's, absent where it has none): one read, no second request.
import { api } from '../../../infra/api';
import type {
  EnvAppsQuery, EnvAppsRow, EnvAppsView, EnvAttentionView, EnvBacklog, EnvHead, EnvHomeView, EnvNodeDetail, EnvNodeRead, EnvNodesRead, StoreReach,
} from '../envViews';
import type { WireEnvAttention, WireEnvHome } from './wire';
import type {
  WireEnvApps, WireEnvAppsRow, WireEnvHomeServed, WireEnvListHead, WireEnvNodes, WireEnvNodesRow, WireNodeBooks, WireNodeStore,
} from './envWire';
import { actorKind, attentionOf, environmentName, needInOf, rev, targetWords } from './words';

/** The operator's midnight: the zone this browser is in, so "today" is the operator's day. */
function zone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  } catch {
    return 'UTC';
  }
}

export function envHomeOf(w: WireEnvHome | WireEnvHomeServed): EnvHomeView {
  return {
    asOf: w.as_of,
    head: {
      // the node's name for the environment; the console's own host where it has none
      name: ('name' in w.head && w.head.name) || environmentName(),
      version: w.head.version,
      health: w.head.health,
      stores: w.head.stores.map((s) => ({ kind: s.kind, backend: s.backend, reachable: s.reachable })),
      ...(w.head.started_at ? { startedAt: w.head.started_at } : {}),
    },
    apps: w.apps.map((a) => ({
      name: a.name,
      state: a.state,
      live: a.live,
      needsMe: a.needs_me,
      needsMeSessions: a.needs_me_sessions,
      spentToday: a.spent_today_micros,
      ingress: a.ingress,
      revision: rev(a.revision),
    })),
    sessions: { live: w.sessions.live, openedToday: w.sessions.opened_today, ...(w.sessions.truncated ? { truncated: true } : {}) },
    needsMe: w.needs_me.map(needInOf),
    spendToday: { spent: w.spend_today.spent_micros, prior: w.spend_today.prior_micros, hourly: w.spend_today.hourly },
    turnsToday: { turns: w.turns_today.turns, failed: w.turns_today.failed },
    steps: { today: w.steps.today, perSecond: w.steps.per_second },
    nodes: w.nodes.map((n) => ({ id: n.id, state: n.state, version: n.version, sessions: n.sessions, seen: n.seen })),
    recent: w.recent.map((c) => ({
      app: c.app,
      kind: c.kind,
      ...(c.ingress ? { ingress: c.ingress } : {}),
      // a move to a label names no revision: the target in words (`label latest`)
      revision: c.revision ? rev(c.revision) : targetWords(c.target),
      ...(c.release ? { release: c.release } : {}),
      at: c.at,
      ...(c.by ? { by: c.by } : {}),
    })),
    isNew: w.new,
  };
}

export function envAttentionOf(w: WireEnvAttention): EnvAttentionView {
  return { asOf: w.as_of, items: w.items.map(attentionOf) };
}

export async function envHome(): Promise<EnvHomeView> {
  return envHomeOf(await api<WireEnvHomeServed>(`/v1/admin/views/home?tz=${encodeURIComponent(zone())}`));
}

export async function envAttention(): Promise<EnvAttentionView> {
  return envAttentionOf(await api<WireEnvAttention>('/v1/admin/views/attention'));
}

/** The head of the level's pages: the environment's name as the node gives it (the console's own host when it has none). */
export const envHeadOf = (h: WireEnvListHead): EnvHead => ({ name: h.name || environmentName(), health: h.health, version: h.version });

export function envAppsRowOf(a: WireEnvAppsRow): EnvAppsRow {
  const live = a.live;
  const last = a.last_deploy;
  return {
    name: a.name,
    state: a.state,
    ...(a.summary ? { summary: a.summary } : {}),
    ...(live ? { live: { ingress: live.ingress, revision: rev(live.revision), release: live.release, publishedAt: live.published_at, ...(live.published_by ? { publishedBy: live.published_by } : {}) } } : {}),
    ...(last ? { lastDeploy: { ingress: last.ingress, ...(last.revision ? { revision: rev(last.revision) } : {}), at: last.at, ...(last.by ? { by: last.by } : {}) } } : {}),
    ingresses: a.ingresses.map((g) => ({ name: g.name, kind: g.kind === 'a2a' ? 'a2a' : 'http', public: g.public, ...(g.revision ? { revision: rev(g.revision) } : {}) })),
    roots: a.roots.map((r) => ({ name: r.name, kind: actorKind(r.kind), ...(r.instanced ? { instanced: true } : {}) })),
    sessions: { live: a.sessions.live, openedToday: a.sessions.opened_today },
    stepsPerSecond: a.steps_per_second,
    spentToday: a.spent_today_micros,
    turnsToday: { turns: a.turns_today.turns, failed: a.turns_today.failed },
    needsMe: { ...a.needs_me },
    ...(a.items ? { items: { sessions: a.items.sessions.map(needInOf), outside: a.items.outside.map(attentionOf) } } : {}),
  };
}

export function envAppsOf(w: WireEnvApps): EnvAppsView {
  return { asOf: w.as_of, head: envHeadOf(w.head), apps: w.apps.map(envAppsRowOf) };
}

export async function envApps(query: EnvAppsQuery = {}): Promise<EnvAppsView> {
  const q = new URLSearchParams({ tz: zone() });
  if (query.app) q.set('app', query.app);
  return envAppsOf(await api<WireEnvApps>(`/v1/admin/views/apps?${q.toString()}`));
}

/** A store as one node reaches it: it answers, or it is unreachable since its last change. */
const reachOf = (x: Pick<WireNodeStore, 'kind' | 'reachable' | 'since'>): StoreReach => ({ kind: x.kind, health: x.reachable ? 'ok' : 'unreachable', since: x.since });

export function envNodeOf(n: WireEnvNodesRow): EnvNodeRead {
  const v = n.version;
  return {
    id: n.id,
    state: n.state,
    version: { version: v.version, ...(v.commit ? { commit: v.commit } : {}), ...(v.built_at ? { builtAt: v.built_at } : {}), ...(v.provider ? { provider: v.provider } : {}) },
    hostname: n.hostname,
    startedAt: n.started_at,
    seen: n.seen,
    residents: { ...n.residents },
    sessions: n.sessions,
    placements: n.placements,
    stepsPerSecond: n.steps_per_second,
    // the reflection holds the latest numbers only: no series
    // the resident set now where the platform reads it (never a Mac node), its peak where getrusage gives it
    process: {
      cpu: n.process.cpu,
      ...(n.process.rss_bytes !== undefined ? { rss: n.process.rss_bytes } : {}),
      ...(n.process.max_rss_bytes !== undefined ? { maxRss: n.process.max_rss_bytes } : {}),
      heap: n.process.heap_bytes,
      goroutines: n.process.goroutines,
    },
    storage: n.storage.map((x) => ({ kind: x.kind, backend: x.backend, ...(x.bytes !== undefined ? { bytes: x.bytes } : {}) })),
    stores: n.stores.map(reachOf),
    warnings: n.warnings.map((w) => ({ code: w.code, reason: w.reason })),
    leasesLost: n.leases_lost_1h,
    // the breaker's key is `<endpoint>|<model>`: the model is what an operator recognises
    circuits: (n.circuits ?? []).map((c) => ({ key: c.key, model: c.key.slice(c.key.lastIndexOf('|') + 1), state: c.state, since: c.since })),
    ...(n.followers ? { followers: { ...n.followers } } : {}),
    ...(n.books ? { books: booksOf(n.books) } : {}),
  };
}

/** A node's books: the counters it says, the parts it does not left out (never a zero for a part absent). */
function booksOf(b: WireNodeBooks): NonNullable<EnvNodeDetail['books']> {
  const { held, bytes, evictions, oversized, budget } = b;
  const r = b.reference;
  return {
    held, bytes, evictions, oversized, budget,
    ...(b.restarts !== undefined ? { restarts: b.restarts } : {}),
    ...(b.rebuilds ? { rebuilds: { late: b.rebuilds.late, inconsistent: b.rebuilds.inconsistent } } : {}),
    ...(r ? { reference: { openWrite: r.open_write, olderHead: r.older_head, broken: r.broken, filtered: r.filtered, grades: r.grades, oversized: r.oversized } } : {}),
  };
}

/**
 * The stream backlog once for the fleet: the coordination store's, so every
 * node's sweep reads the same rows, taken from the reflection whose sweep is
 * newest. None when no reflection carries one (no node's last sweep found
 * any): absent stays absent, never a zero.
 */
export function backlogOf(nodes: readonly Pick<WireEnvNodesRow, 'id' | 'backlog'>[]): EnvBacklog | undefined {
  let newest: Pick<WireEnvNodesRow, 'id' | 'backlog'> | undefined;
  for (const r of nodes) {
    if (r.backlog && (!newest || Date.parse(r.backlog.swept_at) > Date.parse(newest.backlog!.swept_at))) newest = r;
  }
  const b = newest?.backlog;
  if (!newest || !b) return undefined;
  return {
    from: newest.id,
    sweptAt: b.swept_at,
    ...(b.older_than ? { olderThan: b.older_than } : {}),
    rows: b.rows,
    capped: !!b.capped,
    oldestAt: b.oldest_at,
    sessions: b.sessions.map((x) => ({ id: x.session_id, rows: x.rows, oldestAt: x.oldest_at })),
    sessionsLeftOut: b.sessions_left_out,
  };
}

/** views/nodes as the page reads it: each node's follows, and the fleet's one backlog. */
export function envNodesOf(w: WireEnvNodes): EnvNodesRead {
  const backlog = backlogOf(w.nodes);
  return {
    asOf: w.as_of,
    head: envHeadOf(w.head),
    nodes: w.nodes.map(envNodeOf),
    // no address: the view does not give one
    stores: w.stores.map((x) => ({ kind: x.kind, backend: x.backend, health: x.reachable ? 'ok' : 'unreachable', since: x.since, ...(x.bytes !== undefined ? { bytes: x.bytes } : {}) })),
    // no store or placer: the view does not say which
    placements: w.placements.map((p) => ({ name: p.name, sessions: p.sessions, apps: p.apps, nodes: p.nodes })),
    // every kind kept, a newer node's too: the page words the ones it knows and shows any other by its name and fields
    events: w.events.map((e) => ({ at: e.at, node: e.node, kind: e.kind, fields: e.fields })),
    ...(backlog ? { backlog } : {}),
  };
}

export async function envNodes(): Promise<EnvNodesRead> {
  return envNodesOf(await api<WireEnvNodes>('/v1/admin/views/nodes'));
}
