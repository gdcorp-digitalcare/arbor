// The topology as a pure graph, first copied from the retired console's model
// (features/topology/graph.ts, gone 2026-11-11): nodes of kinds root, template, gateway,
// forest, supervisor and actor; edges that spawn, tap, front, bind or carry
// flow; peer groups; a live overlay with spend and messages a minute.
//
// What is copied as it was: the node, edge, group and graph shapes, the ids
// of the synthetic nodes, the caption helpers and attachFlows. What is left
// behind: buildGraph and the live overlay's reading of the old API's agent
// rows (nodeLive, liveState, stateSummary), which read src/infra; the kit's
// graph is built from a view instead (fromView.ts). What is added: the
// `binds` edge (a peer binding, `@root:<def>`, which the old manifest graph
// never drew) and a node's `actor` (the view's facts the kit's node box
// draws: its kind mark, lane, state and spend).
import type { ActorKind } from '../KindMark';
import type { StatusTone } from '../Status';
import type { Lane } from '../values/ActorName';
import type { ActorRetry } from '../data/views';

// ---- the manifest's modules as the captions read them ----

export interface TopoWiretap { source: string; descendants?: boolean; inbound?: string[]; outbound?: string[]; kinds?: string[]; events?: string[] }
export interface TopoWake {
  debounce?: string | number; debounceInitial?: string | number; debounceAfterTurns?: number; mergeMidTurn?: boolean; maxSteps?: number;
  on?: string[]; batch?: { count?: number; within?: string | number }; onNewMessage?: string; maxRedirects?: number; policy?: string;
}
/**
 * One direction of traffic between two nodes, or a node and the outside
 * (OUTSIDE_ID), over a window.
 */
export interface TopoFlow { from: string; to: string; count: number; perMinute: number; kinds: Record<string, number> }

// ---- the graph ----

/** `actor`: a session's child actor or an instanced root's row; `group`: siblings of one definition drawn as one (group.ts). */
export type NodeKind = 'root' | 'template' | 'gateway' | 'forest' | 'supervisor' | 'actor' | 'group';
/** `flow`: messages between two nodes nothing declared connects; `binds`: a peer binding (`@root:<def>`). */
export type EdgeKind = 'spawns' | 'taps' | 'fronts' | 'binds' | 'flow';
/** What an instance is doing, as the status chip reads it. */
export type LiveState = 'running' | 'parked' | 'retrying' | 'waiting' | 'closing' | 'closed';

export interface LiveInstance {
  id: string; name: string; state: LiveState; task?: string; parentId?: string;
}
export interface NodeLive {
  instances: LiveInstance[];
  /** instances that are not closed */
  active: number;
  /** counts by state, in a fixed order, zero counts left out */
  byState: [LiveState, number][];
  /** the most telling state among the instances; undefined with no instances */
  state?: LiveState;
  /** the task text of the only (or the newest active) instance */
  task?: string;
  /** the instances' own spend summed (micros); undefined when the overlay carries no spend */
  spentMicros?: number;
  /** the newest active (or only) instance's state in one line */
  summary?: string;
}

/** The view's facts about an actor that the kit's node box draws (the kit's addition). */
export interface NodeActor {
  kind: ActorKind;
  instanced: boolean;
  lane: Lane;
  tone: StatusTone;
  state: string;
  doing?: string;
  /** What the agent says it is doing (its own status line); the box's line under its state, over `doing`. */
  says?: string;
  /** A retry pending or spent: the box's state in place of its Status. */
  retry?: ActorRetry;
  needs?: 'held' | 'failed' | 'park';
  /** micro-dollars */
  own: number;
  /** micro-dollars */
  inclusive: number;
  steps: number;
  /** The definition it was spawned from: siblings of one definition group (group.ts). */
  definition?: string;
}

/** Siblings of one definition drawn as one node (group.ts): who they are and what they add up to. */
export interface NodeGroup {
  /** The group's key, what `?open=` names: its parent's key, then the definition (`desk>case`). */
  key: string;
  /** what the group is called: its members' definition, or the name they share (`stock` of `lookup`) */
  name: string;
  definition: string;
  kind: ActorKind;
  /** the members' node ids, in the view's order */
  members: string[];
  /** how many in each state, in the order they first appear (`[['closed', 8]]`) */
  states: [string, number][];
  /** micro-dollars, the members' inclusive summed */
  inclusive: number;
  steps: number;
}

export interface NoteBadge { key: string; scope: string }

export interface TopoNode {
  id: string;
  kind: NodeKind;
  /** the actor's name, or `ingress latest` for a gateway, `forest` for the synthetic node */
  label: string;
  /** a root booted at session start (true for root, supervisor) */
  root: boolean;
  entry: boolean;
  /** a non-entry root carrying a wiretap (a subscription) or the supervisor module: laid out in the right rail */
  observer: boolean;
  modules: string[];
  instructions?: string;
  /** a compact wake caption: `wake chat`, `wake voice`, `wake on user_message · batch 10/10s` */
  wake?: string;
  notes: NoteBadge[];
  /** roots only: the roles this root admits */
  admittedRoles?: string[];
  /** instanced roots only: the key kind, `per participant` | `per role` | `per label <k>` */
  instance?: string;
  /** gateway only */
  roles?: string[];
  gatewayKind?: string;
  /** supervisor only: the settings' mode (observe when unset) */
  supervisorMode?: string;
  live?: NodeLive;
  /** the second line in place of the kind and modules */
  subtitle?: string;
  /** rows of the hover card in place of the definition's */
  facts?: [string, string][];
  /** the view's actor, when the node is one (the kit's) */
  actor?: NodeActor;
  /** The roots it binds as peers, by label: the box's stub line (the binding's line is drawn on hover). */
  binds?: string[];
  /** a group's members and their sums (kind `group`) */
  group?: NodeGroup;
}

export interface TopoEdge {
  id: string;
  kind: EdgeKind;
  from: string;
  to: string;
  label?: string;
  /** small chips after the label: `$0.50`, `1-shot`, `⟳ 5m`, `default` */
  badges: string[];
  /** taps: the tap covers everything spawned under the source */
  descendants?: boolean;
  /** the full description, for the hover card */
  detail?: string;
  /** live: a spawns edge with an active child of this parent */
  active?: boolean;
  /** the messages between the two ends over the window, both ways, and their kinds */
  flow?: EdgeFlow;
}

/** The traffic an edge carries: messages, messages a minute, and each direction's kinds. */
export interface EdgeFlow { count: number; perMinute: number; kinds: { from: string; to: string; kind: string; count: number }[] }

/** A peer group: templates a parent spawns into the same `peers` group (a bracket, not an edge). */
export interface TopoGroup { id: string; label: string; parent: string; members: string[] }

export interface TopoGraph {
  app: string;
  nodes: TopoNode[];
  edges: TopoEdge[];
  groups: TopoGroup[];
  /** bundle-level host module imports, and whether the environment allows each */
  imports: { name: string; granted?: boolean }[];
  /** true when a live overlay was applied */
  live: boolean;
  /** When the view was read: the now a retry's time to its next attempt is counted from. */
  asOf?: string;
}

export const FOREST_ID = '*forest';
/** The outside (a participant, a client) as a flow's end: it rides the gateway that fronts the root. */
export const OUTSIDE_ID = '*outside';
export const gatewayId = (i: number) => `*gw${i}`;

// ---- helpers ----

/** Milliseconds of a Go duration string ("300ms", "1m30s") or a number of ms; NaN when unreadable. */
export function durationMs(v: unknown): number {
  if (typeof v === 'number') return v;
  if (typeof v !== 'string' || !v) return NaN;
  const unit: Record<string, number> = { ns: 1e-6, us: 1e-3, 'µs': 1e-3, ms: 1, s: 1000, m: 60_000, h: 3_600_000 };
  let total = 0;
  let rest = v.trim();
  if (rest === '0') return 0;
  const re = /^(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/;
  while (rest) {
    const m = re.exec(rest);
    if (!m) return NaN;
    total += Number(m[1]) * unit[m[2]!]!;
    rest = rest.slice(m[0].length);
  }
  return total;
}

/** "5m", "30s", "1h30m": a duration as the operator reads it. */
export function fmtDuration(v: unknown): string {
  const ms = durationMs(v);
  if (isNaN(ms)) return String(v ?? '');
  if (ms < 1000) return `${ms}ms`;
  const s = Math.round(ms / 1000);
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return s % 60 ? `${m}m${s % 60}s` : `${m}m`;
  const h = Math.floor(m / 60);
  return m % 60 ? `${h}h${m % 60}m` : `${h}h`;
}

/** At most n items, then `+k`. */
export const compactList = (xs: string[], n = 2) => (xs.length <= n ? xs.join(',') : `${xs.slice(0, n).join(',')}+${xs.length - n}`);

/** The wake module as a caption: a preset name when it matches one, else its distinctive fields. */
export function wakeCaption(w: TopoWake | undefined): string | undefined {
  if (!w) return undefined;
  if (w.policy) return `wake ${w.policy}`;
  const deb = durationMs(w.debounce);
  const init = durationMs(w.debounceInitial);
  const plain = !w.on?.length && !w.batch && !w.maxRedirects;
  if (plain && deb === 0 && init === 0 && w.debounceAfterTurns === 0 && w.onNewMessage === 'redirect') return 'wake voice';
  if (plain && deb === 300 && init === 0 && w.debounceAfterTurns === 1 && (!w.onNewMessage || w.onNewMessage === 'steer')) return 'wake chat';
  const parts: string[] = [];
  if (w.on?.length) parts.push(`on ${compactList(w.on)}`);
  if (w.batch) parts.push(`batch ${w.batch.count ?? '∞'}/${w.batch.within !== undefined ? fmtDuration(w.batch.within) : '∞'}`);
  if (w.onNewMessage && w.onNewMessage !== 'steer') parts.push(w.onNewMessage);
  if (!parts.length && !isNaN(deb)) parts.push(`debounce ${fmtDuration(w.debounce)}`);
  return parts.length ? `wake ${parts.join(' · ')}` : 'wake custom';
}

/** A tap's kinds, compactly: `in:user_message out:reply ev:park`; `defaults` when it names none. */
export function tapLabel(t: TopoWiretap): string {
  const outbound = t.outbound?.length ? t.outbound : t.kinds ?? [];
  const parts: string[] = [];
  if (t.inbound?.length) parts.push(`in:${compactList(t.inbound)}`);
  if (outbound.length) parts.push(`out:${compactList(outbound)}`);
  if (t.events?.length) parts.push(`ev:${compactList(t.events)}`);
  return parts.length ? parts.join(' ') : 'defaults';
}

/** Messages a minute as an edge reads it: `2.5/min`, `<0.1/min` for a trickle. */
export const fmtPerMinute = (n: number): string => (n > 0 && n < 0.1 ? '<0.1/min' : `${n >= 10 ? Math.round(n) : n.toFixed(1)}/min`);

/**
 * Lays the flows on the edges: the outside's on the gateway that fronts the
 * root, a pair's on the declared edge between them (either way), else on a
 * `flow` edge of their own, one per pair. Mutates `edges`.
 */
export function attachFlows(nodes: TopoNode[], edges: TopoEdge[], flows: TopoFlow[]) {
  const ids = new Set(nodes.map((n) => n.id));
  const add = (e: TopoEdge, f: TopoFlow) => {
    const fl = e.flow ?? (e.flow = { count: 0, perMinute: 0, kinds: [] });
    fl.count += f.count;
    fl.perMinute += f.perMinute;
    for (const [kind, count] of Object.entries(f.kinds)) fl.kinds.push({ from: f.from, to: f.to, kind, count });
  };
  for (const f of flows) {
    if (f.from === OUTSIDE_ID || f.to === OUTSIDE_ID) {
      const root = f.from === OUTSIDE_ID ? f.to : f.from;
      const e = edges.find((x) => x.kind === 'fronts' && x.to === root);
      if (e) add(e, f);
      continue;
    }
    if (!ids.has(f.from) || !ids.has(f.to)) continue;
    const joins = (x: TopoEdge) => (x.from === f.from && x.to === f.to) || (x.from === f.to && x.to === f.from);
    let e = edges.find((x) => x.kind !== 'fronts' && joins(x));
    if (!e) {
      e = { id: `flow:${[f.from, f.to].sort().join('|')}`, kind: 'flow', from: f.from, to: f.to, badges: [], detail: `messages between ${f.from} and ${f.to}` };
      edges.push(e);
    }
    add(e, f);
  }
}
