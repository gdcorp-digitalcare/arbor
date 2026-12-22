// view/topology as a TopoGraph: what the session's Topology page draws.
//
//   nodes   an actor a node keyed and labelled by its key (its name, or
//           `stock (case-p8)` where the name repeats), a root or a child `actor` under its parent, its
//           view facts on `actor` for the box (kind mark, lane, state, spend)
//           and its spend and state on the live overlay; the ingress a
//           `gateway` node fronting the root the outside addresses
//   edges   a child's parent edge `spawns` (active while the child is live or
//           waiting); a subscription `taps` (the subscriber to the source, so
//           a subscribing root is an observer in the layout's right rail); a
//           peer binding `binds` (the binder to the root it names, and the
//           names it binds on the binder, the box's stub line); the
//           ingress `fronts` its root
//   flows   the view's flows laid on those edges (the outside's on the
//           ingress's), or on a `flow` edge of their own between two actors
//           nothing declared connects
import type { SessionTopologyView, TopologyActor } from '../data/topologyViews';
import { OUTSIDE_ID, attachFlows, gatewayId, type LiveState, type TopoEdge, type TopoFlow, type TopoGraph, type TopoNode } from './graph';

/** An actor's tone as the overlay's live state. */
const LIVE: Record<TopologyActor['tone'], LiveState> = { live: 'running', warn: 'waiting', bad: 'parked', ok: 'closed', neutral: 'closed' };

/** The view's topology as a graph, its live overlay applied. */
export function graphOf(view: SessionTopologyView): TopoGraph {
  const names = new Set(view.actors.map((a) => a.name));
  const subscribers = new Set(view.edges.filter((e) => e.kind === 'subscription').map((e) => e.from));
  const nodes: TopoNode[] = [];
  const edges: TopoEdge[] = [];

  for (const a of view.actors) {
    const parent = a.parent !== undefined && names.has(a.parent) ? a.parent : undefined;
    const entry = a.name === view.entry?.actor;
    // a pending retry is the overlay's own state (the actor is running, between attempts)
    const state: LiveState = a.retry && !a.retry.exhausted ? 'retrying' : LIVE[a.tone];
    const active = state === 'closed' ? 0 : 1;
    nodes.push({
      id: a.name,
      kind: parent ? 'actor' : 'root',
      label: a.name,
      root: !parent,
      entry,
      observer: !parent && !entry && subscribers.has(a.name),
      modules: [],
      notes: [],
      live: {
        instances: [{ id: a.name, name: a.name, state, ...(a.doing ? { task: a.doing } : {}), ...(parent ? { parentId: parent } : {}) }],
        active,
        byState: [[state, 1]],
        state,
        ...(a.doing ? { task: a.doing } : {}),
        spentMicros: a.inclusive,
        summary: a.state,
      },
      actor: {
        kind: a.kind, instanced: a.instanced, lane: a.lane, tone: a.tone, state: a.state,
        ...(a.doing ? { doing: a.doing } : {}),
        ...(a.says?.status ? { says: a.says.status } : {}),
        ...(a.retry ? { retry: a.retry } : {}),
        ...(a.needs ? { needs: a.needs } : {}),
        own: a.own, inclusive: a.inclusive, steps: a.steps,
        ...(a.definition ? { definition: a.definition } : {}),
      },
    });
    if (parent) {
      edges.push({
        id: `spawns:${parent}>${a.name}`, kind: 'spawns', from: parent, to: a.name, badges: [],
        active: a.tone === 'live' || a.tone === 'warn',
        detail: `${parent} spawned ${a.name}`,
      });
    }
  }

  for (const e of view.edges) {
    if (!names.has(e.from) || !names.has(e.to)) continue;
    if (e.kind === 'subscription') {
      edges.push({ id: `taps:${e.from}>${e.to}`, kind: 'taps', from: e.from, to: e.to, label: e.via, badges: [], detail: `${e.from} subscribes to ${e.to}'s ${e.via}` });
    } else {
      edges.push({ id: `binds:${e.from}>${e.to}`, kind: 'binds', from: e.from, to: e.to, label: e.via, badges: [], detail: `${e.from} binds ${e.to} as a peer (${e.via})` });
      const binder = nodes.find((n) => n.id === e.from);
      if (binder) binder.binds = [...(binder.binds ?? []), e.to];
    }
  }

  const entry = view.entry;
  if (entry && names.has(entry.actor)) {
    const id = gatewayId(0);
    nodes.push({ id, kind: 'gateway', label: `ingress ${entry.ingress}`, root: false, entry: false, observer: false, modules: [], notes: [], roles: [], gatewayKind: 'ingress' });
    edges.push({ id: `fronts:${id}>${entry.actor}`, kind: 'fronts', from: id, to: entry.actor, badges: [], detail: `the ${entry.ingress} ingress addresses ${entry.actor}: the outside's messages arrive here` });
  }

  const flows: TopoFlow[] = view.flows.map((f) => ({ from: f.from ?? OUTSIDE_ID, to: f.to ?? OUTSIDE_ID, count: f.count, perMinute: f.perMinute, kinds: f.kinds }));
  attachFlows(nodes, edges, flows);
  return { app: view.head.label ?? view.head.app, nodes, edges, groups: [], imports: [], live: true, asOf: view.asOf };
}

/**
 * The graph's shape: what the layout reads (the nodes, their kinds and
 * lines, the edges). The live overlay (spend, states, flows) is not in it, so
 * a tick that changes only those keeps the layout and the operator's pan.
 */
export function shapeOf(g: TopoGraph): string {
  const n = g.nodes.map((x) => `${x.id}:${x.kind}:${x.root ? 'r' : ''}${x.observer ? 'o' : ''}${x.entry ? 'e' : ''}:${x.live ? 'l' : ''}`).join(',');
  const e = g.edges.map((x) => x.id).join(',');
  return `${n}|${e}`;
}
