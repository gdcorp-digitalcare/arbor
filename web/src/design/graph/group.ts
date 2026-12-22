// Repeated siblings drawn as one (the owner's pick, 2026-11-21: cli's market-day session, 40 actors, was one
// unreadable band). Siblings a parent spawned from one definition, three or more of them at rest, become one
// `group` node (`case × 8`) carrying their states and sums; their own children group the same way under it
// (`stock × 8` under `case × 8`). A member that needs a look (running, waiting, failed, held, a retry) is never
// folded in: it stays its own box beside the group. A group the operator opened (`open`, by its key) draws its
// members again, framed (TopoGroup), and the layout wraps a tier that long into rows (layout.ts).
//
// Edges follow their ends: an edge to or from a member goes to the group, edges made the same by that merge into
// one (their flows summed), and an edge between two members of one group is dropped.
import type { EdgeFlow, NodeGroup, TopoEdge, TopoGraph, TopoGroup, TopoNode } from './graph';

/** The fewest siblings at rest that fold into a group. */
export const GROUP_AT = 3;

/** A node at rest: nothing on it asks for a look, so it may fold into its siblings' group. */
const atRest = (n: TopoNode) => !n.actor || (n.actor.tone !== 'live' && n.actor.tone !== 'warn' && n.actor.tone !== 'bad' && !n.actor.needs && !n.actor.retry);

/** The graph with repeated siblings folded into groups, but those whose key is in `open`. */
export function collapseRepeats(g: TopoGraph, open: ReadonlySet<string> = new Set()): TopoGraph {
  const byId = new Map(g.nodes.map((n) => [n.id, n]));
  const kidsOf = new Map<string, string[]>();
  for (const e of g.edges) if (e.kind === 'spawns') kidsOf.set(e.from, [...(kidsOf.get(e.from) ?? []), e.to]);
  // a node's name without its parent's (`stock (case-p8)` → `stock`, keysOf): what repeated siblings share
  const labelOf = (id: string) => { const l = byId.get(id)?.label ?? id; return l.includes(' (') ? l.slice(0, l.indexOf(' (')) : l; };
  const defOf = (id: string) => byId.get(id)?.actor?.definition ?? labelOf(id);

  const rep = new Map<string, string>(); // a folded member → its group's node id
  const added: TopoNode[] = [];
  const opened: TopoGroup[] = [];

  // `parent` is the node the kids hang from (a group's id when their parents folded); `base` the key their groups extend
  const visit = (parent: string, kids: string[], base: string) => {
    // by definition; where one name repeats under it GROUP_AT times or more (market-day's eight `stock` of `lookup`),
    // by that name: `stock × 8` and `shipping × 8`, not `lookup × 16`
    const named = new Map<string, number>();
    for (const k of kids) named.set(`${defOf(k)}:${labelOf(k)}`, (named.get(`${defOf(k)}:${labelOf(k)}`) ?? 0) + 1);
    const bucketOf = (k: string) => ((named.get(`${defOf(k)}:${labelOf(k)}`) ?? 0) >= GROUP_AT && labelOf(k) !== defOf(k) ? `${defOf(k)}:${labelOf(k)}` : defOf(k));
    const buckets = new Map<string, string[]>();
    for (const k of kids) buckets.set(bucketOf(k), [...(buckets.get(bucketOf(k)) ?? []), k]);
    for (const [bucket, ids] of buckets) {
      const key = `${base}>${bucket}`;
      const def = bucket.includes(':') ? bucket.slice(bucket.indexOf(':') + 1) : bucket;
      const quiet = ids.filter((id) => atRest(byId.get(id)!));
      if (quiet.length >= GROUP_AT && !open.has(key)) {
        const id = `group:${key}`;
        added.push(groupNode(id, key, def, quiet.map((m) => byId.get(m)!), defOf(quiet[0]!)));
        for (const m of quiet) rep.set(m, id);
        for (const k of ids) if (!quiet.includes(k)) visit(k, kidsOf.get(k) ?? [], k);
        visit(id, quiet.flatMap((m) => kidsOf.get(m) ?? []), key);
      } else {
        if (quiet.length >= GROUP_AT) opened.push({ id: key, label: `${def} × ${quiet.length}`, parent, members: quiet });
        for (const k of ids) visit(k, kidsOf.get(k) ?? [], k);
      }
    }
  };
  for (const n of g.nodes) if (n.root) visit(n.id, kidsOf.get(n.id) ?? [], n.id);
  // an opened group's members side by side, at its first member's place, so its frame holds only them
  const together = (es: TopoEdge[]): TopoEdge[] => {
    if (!opened.length) return es;
    const at = new Map<string, number>();
    es.forEach((e, i) => { if (e.kind === 'spawns') for (const o of opened) if (o.members.includes(e.to)) at.set(o.id, Math.min(at.get(o.id) ?? i, i)); });
    const rank = (e: TopoEdge, i: number) => {
      const o = e.kind === 'spawns' ? opened.find((x) => x.members.includes(e.to)) : undefined;
      return o ? at.get(o.id)! + o.members.indexOf(e.to) / (o.members.length + 1) : i;
    };
    return es.map((e, i) => ({ e, r: rank(e, i) })).sort((a, b) => a.r - b.r).map((x) => x.e);
  };
  if (rep.size === 0) return opened.length ? { ...g, edges: together(g.edges), groups: [...g.groups, ...opened] } : g;

  // a group sits where its first member was
  const nodes: TopoNode[] = [];
  const placedGroups = new Set<string>();
  for (const n of g.nodes) {
    const r = rep.get(n.id);
    if (!r) { nodes.push(n); continue; }
    if (placedGroups.has(r)) continue;
    placedGroups.add(r);
    nodes.push(added.find((x) => x.id === r)!);
  }

  const edges: TopoEdge[] = [];
  const merged = new Map<string, TopoEdge>();
  for (const e of g.edges) {
    const from = rep.get(e.from) ?? e.from;
    const to = rep.get(e.to) ?? e.to;
    if (from === e.from && to === e.to) { edges.push(e); continue; }
    if (from === to) continue; // between two members of one group
    const id = `${e.kind}:${from}>${to}`;
    // the flow's kinds name the group where they named a member
    const flow = e.flow ? { ...e.flow, kinds: e.flow.kinds.map((k) => ({ ...k, from: rep.get(k.from) ?? k.from, to: rep.get(k.to) ?? k.to })) } : undefined;
    const have = merged.get(id);
    if (have) {
      have.active = have.active || e.active;
      if (flow) have.flow = sumFlows(have.flow, flow);
      continue;
    }
    const m: TopoEdge = { ...e, id, from, to, ...(flow ? { flow: sumFlows(undefined, flow) } : {}) };
    if (e.kind === 'spawns') m.detail = `${byId.get(from)?.label ?? groupLabel(added, from)} spawned ${groupLabel(added, to) ?? byId.get(to)?.label}`;
    merged.set(id, m);
    edges.push(m);
  }
  // a binder's stub names the group it binds once
  for (const n of nodes) if (n.binds) n.binds = [...new Set(n.binds)];
  return { ...g, nodes, edges: together(edges), groups: [...g.groups, ...opened] };
}

function groupLabel(added: TopoNode[], id: string): string | undefined {
  const n = added.find((x) => x.id === id);
  return n ? n.label : undefined;
}

/** `name` is what the group is called (its definition, or the name its members share); `definition` theirs. */
function groupNode(id: string, key: string, name: string, members: TopoNode[], definition: string): TopoNode {
  const states = new Map<string, number>();
  for (const m of members) {
    const w = (m.actor?.state ?? 'unknown').toLowerCase();
    states.set(w, (states.get(w) ?? 0) + 1);
  }
  const group: NodeGroup = {
    key, name, definition, kind: members[0]?.actor?.kind ?? 'actor', members: members.map((m) => m.id),
    states: [...states], inclusive: members.reduce((t, m) => t + (m.actor?.inclusive ?? 0), 0), steps: members.reduce((t, m) => t + (m.actor?.steps ?? 0), 0),
  };
  const binds = [...new Set(members.flatMap((m) => m.binds ?? []))];
  return {
    id, kind: 'group', label: `${name} × ${members.length}`, root: false, entry: false, observer: false, modules: [], notes: [], group,
    ...(binds.length ? { binds } : {}),
  };
}

function sumFlows(a: EdgeFlow | undefined, b: EdgeFlow): EdgeFlow {
  return { count: (a?.count ?? 0) + b.count, perMinute: (a?.perMinute ?? 0) + b.perMinute, kinds: [...(a?.kinds ?? []), ...b.kinds] };
}
